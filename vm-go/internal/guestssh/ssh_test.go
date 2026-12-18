package guestssh

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"local.avm/vm/internal/localunix"
	"local.avm/vm/internal/profile"
)

func testAgent(t *testing.T, home, root, executable string) (ed25519.PrivateKey, string, func()) {
	t.Helper()
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	key, err := LoadKey(root)
	if err != nil {
		t.Fatal(err)
	}
	stop, err := Start(root, home, executable, "guest-user", key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	out := sshConfig(t, ConfigPath(root), Alias(root, home))
	for line := range strings.SplitSeq(out, "\n") {
		if address, ok := strings.CutPrefix(line, "identityagent "); ok {
			return key, strings.ReplaceAll(address, "%%", "%"), stop
		}
	}
	t.Fatal("没读到 IdentityAgent")
	return nil, "", nil
}

func sshConfig(t *testing.T, config, alias string) string {
	t.Helper()
	cmd := exec.Command("/usr/bin/ssh", "-T", "-G", "-F", config, alias)
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ssh -G: %v: %s", err, out)
	}
	return string(out)
}

func checkMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != want {
		t.Errorf("%s 权限为 %o，预期 %o", path, info.Mode().Perm(), want)
	}
}

func TestAgentProtocol(t *testing.T) {
	root := t.TempDir()
	key, err := LoadKey(root)
	if err != nil {
		t.Fatal(err)
	}
	identities := agent.NewKeyring()
	if err := identities.Add(agent.AddedKey{PrivateKey: key}); err != nil {
		t.Fatal(err)
	}
	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	go func() { _ = serveAgent(peer, identities, func() bool { return Enabled(root) }) }()
	client := agent.NewClient(struct{ io.ReadWriter }{conn})
	keys, err := client.List()
	if err != nil || len(keys) != 1 || keys[0].Type() != ssh.KeyAlgoED25519 {
		t.Fatalf("SSH 身份：%v，%v", keys, err)
	}
	message := []byte("AVM SSH agent")
	sig, err := client.Sign(keys[0], message)
	public, _ := ssh.NewPublicKey(key.Public())
	if err != nil || public.Verify(message, sig) != nil {
		t.Fatalf("签名失败：%v", err)
	}
	for _, kind := range []byte{1, 9, 17, 18, 19, 22, 23, 27, 255} {
		if _, err := conn.Write([]byte{0, 0, 0, 1, kind}); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, 5)
		if _, err := io.ReadFull(conn, got); err != nil || binary.BigEndian.Uint32(got) != 1 || got[4] != agentFailure {
			t.Fatalf("请求 %d 返回 %v，%v", kind, got, err)
		}
	}
	if err := profile.SaveSettings(root, map[string]bool{"hostControl": false}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Sign(keys[0], message); err == nil {
		t.Fatal("开关关闭后仍可签名")
	}
	if err := os.WriteFile(filepath.Join(root, profile.SettingsName), []byte(`{"hostControl":null}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Sign(keys[0], message); err == nil {
		t.Fatal("开关值无效时仍可签名")
	}
	if err := profile.SaveSettings(root, map[string]bool{"hostControl": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Sign(keys[0], message); err != nil {
		t.Fatalf("重新启用后签名失败：%v", err)
	}
}

func TestAgentSocketPermissionsAndLongPath(t *testing.T) {
	short, err := os.MkdirTemp("/tmp", "avm-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	for _, tc := range []struct {
		name string
		root string
	}{
		{"short", filepath.Join(short, ".avm-dev")},
		{"long", filepath.Join(short, strings.Repeat("长", 43))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, address, stop := testAgent(t, short, tc.root, "/fake/avm")
			path := filepath.Join(tc.root, "ssh", socketName)
			if len(address) >= 104 || (len(path) >= 104) == (address == path) {
				t.Fatalf("套接字地址 %q，实际路径 %q", address, path)
			}
			checkMode(t, path, 0600)
			checkMode(t, filepath.Dir(path), 0700)
			checkMode(t, filepath.Join(tc.root, "ssh", privateKeyName), 0600)
			conn, err := net.DialTimeout("unix", address, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			keys, err := agent.NewClient(conn).List()
			public, _ := ssh.NewPublicKey(key.Public())
			if err != nil || len(keys) != 1 || !bytes.Equal(keys[0].Marshal(), public.Marshal()) {
				t.Fatalf("套接字返回了错误的 SSH 身份：%v，%v", keys, err)
			}
			stop()
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("没有清理套接字：%v", err)
			}
		})
	}
}

func TestLoadKeyReusesLegacyOpenSSHKey(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "profile")
	dir := filepath.Join(root, "ssh")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, privateKeyName)
	cmd := exec.Command("/usr/bin/ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "avm", "-f", path)
	cmd.Env = append(os.Environ(), "HOME="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v: %s", err, out)
	}
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	public, err := os.ReadFile(path + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	key, err := LoadKey(root)
	if err != nil {
		t.Fatal(err)
	}
	if fields := strings.Fields(string(public)); string(PublicKey(key)) != strings.Join(fields[:2], " ")+"\n" {
		t.Fatal("未复用旧公钥")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(original, after) {
		t.Fatal("旧私钥被改写")
	}
}

func TestGeneratedConfigAndIncludeQuoting(t *testing.T) {
	home := t.TempDir()
	dev := filepath.Join(home, ".avm-dev")
	if Alias(filepath.Join(home, ".avm"), home) != "avm" || Alias(dev, home) != "avm-dev" {
		t.Fatal("默认别名不匹配版本")
	}
	root := filepath.Join(home, `AVM %h ' " # [*? \ ${AVM_TEST_MISSING}`)
	if Alias(root, home) == Alias(dev, home) || Alias(root, home) == Alias(root+"2", home) ||
		Alias(root, home) != Alias(root+"/", home) {
		t.Fatal("开发 profile 的别名不稳定或冲突")
	}
	executable := "/Applications/It's \"AVM\" %n $test/avm"
	if err := os.MkdirAll(filepath.Dir(ConfigPath(root)), 0700); err != nil {
		t.Fatal(err)
	}
	address, cleanup, err := localunix.Path(filepath.Join(root, "ssh", socketName), true)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	before, err := config(root, home, executable, "guest-user", address)
	if err != nil {
		t.Fatal(err)
	}
	proxy := strings.Split(string(before), "\n")[1]
	proxy = strings.ReplaceAll(strings.TrimPrefix(proxy, "    ProxyCommand "), "%%", "%")
	cmd := exec.Command("/bin/sh", "-c", "set -- "+proxy+`; printf '%s\n' "$@"`)
	cmd.Env = append(os.Environ(), "HOME="+home)
	out, err := cmd.Output()
	if err != nil || string(out) != strings.Join([]string{executable, "ssh-proxy", root, ""}, "\n") {
		t.Fatalf("ProxyCommand 参数：%q，%v", out, err)
	}
	if err := writeFile(ConfigPath(root), before, 0600); err != nil {
		t.Fatal(err)
	}
	if err := SetEnabled(home, root, true); err != nil {
		t.Fatal(err)
	}
	outConfig := sshConfig(t, filepath.Join(home, ".ssh", "config"), Alias(root, home))
	for _, option := range []string{
		"user guest-user", "identityagent " + address,
		"identityfile " + filepath.Join(filepath.Dir(address), publicKeyName),
		"identitiesonly yes", "stricthostkeychecking false", "userknownhostsfile /dev/null",
		"loglevel ERROR", "preferredauthentications publickey",
	} {
		if !strings.Contains(outConfig, option+"\n") {
			t.Errorf("OpenSSH 缺少配置 %q", option)
		}
	}
	if _, err := Include(root + "\nHost *"); err == nil {
		t.Fatal("路径可以插入额外的配置行")
	}
}

func TestIncludeRoundTrip(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "profile")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".ssh", "config")
	line, err := Include(root)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string, mode os.FileMode) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("配置为 %q，预期 %q：%v", data, want, err)
		}
		checkMode(t, path, mode)
	}
	set := func(on bool) {
		t.Helper()
		if err := SetEnabled(home, root, on); err != nil {
			t.Fatal(err)
		}
		if Enabled(root) != on || HasInclude(home, root) != on {
			t.Fatal("开关与 Include 不一致")
		}
	}
	set(false)
	if _, err := os.Lstat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("禁用时创建了 .ssh：%v", err)
	}
	set(true)
	check(line+"\n", 0600)
	checkMode(t, filepath.Dir(path), 0700)
	userConfig := "# 原有注释\r\nHost test\r\n  User alice\nMatch all\n  Include /tmp/example"
	if err := os.WriteFile(path, []byte(userConfig), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0640); err != nil {
		t.Fatal(err)
	}
	set(true)
	set(true)
	check(line+"\n"+userConfig, 0640)
	set(false)
	set(false)
	check(userConfig, 0640)
}

func TestOpenSSHAuthenticatesWithAVMAgent(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".avm")
	key, _, _ := testAgent(t, home, root, "/fake/avm")
	allowed, _ := ssh.NewPublicKey(key.Public())
	_, serverKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serverSigner, err := ssh.NewSignerFromKey(serverKey)
	if err != nil {
		t.Fatal(err)
	}
	server := &ssh.ServerConfig{
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if meta.User() != "guest-user" || !bytes.Equal(allowed.Marshal(), key.Marshal()) {
				return nil, errors.New("公钥或用户名不匹配")
			}
			return nil, nil
		},
	}
	server.AddHostKey(serverSigner)
	address, cleanup, err := localunix.Path(filepath.Join(home, "sshd.sock"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_ = listener.SetDeadline(time.Now().Add(10 * time.Second))
	connect := func() (string, error, error) {
		t.Helper()
		result := make(chan error, 1)
		go func() {
			raw, err := listener.Accept()
			if err != nil {
				result <- err
				return
			}
			defer raw.Close()
			_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
			conn, channels, requests, err := ssh.NewServerConn(raw, server)
			if err == nil {
				defer conn.Close()
				go ssh.DiscardRequests(requests)
				session := <-channels
				if session == nil {
					result <- errors.New("缺少 SSH 会话")
					return
				}
				channel, requests, err := session.Accept()
				if err != nil {
					result <- err
					return
				}
				defer channel.Close()
				request := <-requests
				if request == nil || request.Type != "exec" {
					result <- errors.New("缺少 SSH exec 请求")
					return
				}
				_ = request.Reply(true, nil)
				_, _ = io.WriteString(channel, "guest\n")
				_, err = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{7}))
			}
			result <- err
		}()
		cmd := exec.Command("/usr/bin/ssh", "-F", ConfigPath(root), "-T", "-o", "BatchMode=yes",
			"-o", "ProxyCommand=/usr/bin/nc -U "+ShellArgument(address), "avm", "fake-command")
		cmd.Env = append(os.Environ(), "HOME="+home, "SSH_AUTH_SOCK=")
		output, err := cmd.CombinedOutput()
		return string(output), err, <-result
	}
	out, err, serverErr := connect()
	var exit *exec.ExitError
	if serverErr != nil || out != "guest\n" || !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("SSH：%q %v；sshd：%v", out, err, serverErr)
	}
	if err := SetEnabled(home, root, false); err != nil {
		t.Fatal(err)
	}
	out, err, serverErr = connect()
	if err == nil || serverErr == nil || !strings.Contains(out, "Permission denied") {
		t.Fatalf("关掉开关后 SSH：%q %v；sshd：%v", out, err, serverErr)
	}
}

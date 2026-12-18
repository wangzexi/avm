package guestssh

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"local.avm/vm/internal/profile"
)

func TestSSHAuthenticationThroughAgent(t *testing.T) {
	root := t.TempDir()
	key, err := LoadKey(root)
	if err != nil {
		t.Fatal(err)
	}
	identities := agent.NewKeyring()
	if err := identities.Add(agent.AddedKey{PrivateKey: key}); err != nil {
		t.Fatal(err)
	}
	allowed, _ := ssh.NewPublicKey(key.Public())
	server := &ssh.ServerConfig{
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if meta.User() != "guest" || !bytes.Equal(allowed.Marshal(), key.Marshal()) {
				return nil, errors.New("公钥或用户名不匹配")
			}
			return nil, nil
		},
	}
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	server.AddHostKey(hostSigner)
	clientPipe, agentPipe := net.Pipe()
	defer clientPipe.Close()
	defer agentPipe.Close()
	_ = clientPipe.SetDeadline(time.Now().Add(5 * time.Second))
	go func() { _ = serveAgent(agentPipe, identities, func() bool { return Enabled(root) }) }()
	client := &ssh.ClientConfig{
		User: "guest", Auth: []ssh.AuthMethod{ssh.PublicKeysCallback(agent.NewClient(clientPipe).Signers)},
		HostKeyCallback: ssh.FixedHostKey(hostSigner.PublicKey()),
	}
	for _, on := range []bool{true, false} {
		if err := profile.SaveSettings(root, map[string]bool{"hostControl": on}); err != nil {
			t.Fatal(err)
		}
		// SSH 的两端会同时发送版本串，需要有缓冲区的双向连接。
		fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
		if err != nil {
			t.Fatal(err)
		}
		ends := make([]net.Conn, 0, 2)
		for _, fd := range fds {
			f := os.NewFile(uintptr(fd), "ssh-test")
			conn, err := net.FileConn(f)
			_ = f.Close()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			ends = append(ends, conn)
		}
		result := make(chan error, 1)
		go func() {
			conn, _, _, err := ssh.NewServerConn(ends[0], server)
			result <- err
			if err == nil {
				_ = conn.Close()
			}
		}()
		conn, _, _, authErr := ssh.NewClientConn(ends[1], "fake-sshd", client)
		if authErr == nil {
			_ = conn.Close()
		} else {
			_ = ends[1].Close()
		}
		serverErr := <-result
		if (authErr == nil) != on || on && serverErr != nil {
			t.Fatalf("开关 %t，SSH 客户端 %v，服务端 %v", on, authErr, serverErr)
		}
	}
}

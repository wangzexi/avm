package guestssh

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/profile"
)

func Enabled(root string) bool {
	settings := map[string]json.RawMessage{"hostControl": json.RawMessage("true")}
	return profile.LoadSettings(root, &settings) == nil && string(settings["hostControl"]) == "true"
}

func Alias(root, home string) string {
	switch filepath.Clean(root) {
	case filepath.Join(home, ".avm"):
		return "avm"
	case filepath.Join(home, ".avm-dev"):
		return "avm-dev"
	default:
		digest := sha256.Sum256([]byte(filepath.Clean(root)))
		return fmt.Sprintf("avm-dev-%x", digest[:8])
	}
}

func ConfigPath(root string) string { return filepath.Join(root, "ssh", "config") }

func config(root, home, executable, user, socket string) ([]byte, error) {
	if err := checkSSHText(root, executable, user, socket); err != nil {
		return nil, err
	}
	// OpenSSH 选 agent 身份时使用公钥文件，私钥不交给客户端。
	public := filepath.Join(filepath.Dir(socket), publicKeyName)
	// 命令经 OpenSSH 的 % 展开后由主电脑 shell 解析。
	proxy := ShellArgument(percent(executable)) + " ssh-proxy " + ShellArgument(percent(root))
	return fmt.Appendf(nil, `Host %s
    ProxyCommand %s
    User %s
    IdentityAgent %s
    IdentityFile %s
    IdentitiesOnly yes
    PreferredAuthentications publickey
    UserKnownHostsFile /dev/null
    GlobalKnownHostsFile none
    StrictHostKeyChecking no
    LogLevel ERROR
`, Alias(root, home), proxy, sshQuote(user), sshQuote(percent(socket)), sshQuote(percent(public))), nil
}

func checkSSHText(values ...string) error {
	for _, value := range values {
		if strings.ContainsFunc(value, unicode.IsControl) {
			return fmt.Errorf("SSH 配置值不能包含控制字符")
		}
	}
	return nil
}

func percent(value string) string { return strings.ReplaceAll(value, "%", "%%") }

func sshQuote(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}

func ShellArgument(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func Proxy(root string, stdin, stdout, stderr *os.File) (int, error) {
	return guest.Stream(root, guest.Request{Argv: []string{"/usr/bin/nc", "127.0.0.1", fmt.Sprint(guest.SSHPort)}},
		stdin, stdout, stderr)
}

func writeFile(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".avm-ssh-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

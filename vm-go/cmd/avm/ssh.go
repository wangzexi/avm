//go:build darwin && arm64

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"

	"local.avm/vm/internal/guest"
)

const authorizeSSHKey = `
umask 077
IFS= read -r key || exit 1
dir="$HOME/.ssh"
file="$dir/authorized_keys"
[ ! -L "$dir" ] && [ ! -L "$file" ] || exit 1
mkdir -p "$dir" && chmod 700 "$dir" || exit 1
if [ -e "$file" ]; then
	[ -f "$file" ] || exit 1
else
	: >"$file" || exit 1
fi
chmod 600 "$file" || exit 1
found=$(/usr/bin/awk -v key="$key" '
	! /^[[:space:]]*#/ {
		for (i = 1; i < NF; i++) {
			if ($i " " $(i+1) == key) { print "yes"; exit }
		}
	}' "$file") || exit 1
[ "$found" = yes ] || printf '\n%s\n' "$key" >>"$file"
`

type sshOptions []string

func guestSSHOptions(executable, root, user string) (sshOptions, error) {
	for _, value := range []string{executable, root, user} {
		if strings.ContainsFunc(value, unicode.IsControl) {
			return nil, errors.New("SSH 路径和用户名不能包含控制字符")
		}
	}
	if strings.Contains(root, "${") {
		return nil, errors.New("SSH 数据目录路径不能包含 ${")
	}
	// ProxyCommand is parsed by the shell after OpenSSH expands percent tokens.
	shellPath := func(path string) string {
		return "'" + strings.ReplaceAll(sshPercent(path), "'", `'\''`) + "'"
	}
	// A release has only the one profile and takes no -root.
	profileArgument := ""
	if variant != "distribution" {
		profileArgument = " -root " + shellPath(root)
	}
	dir := filepath.Join(root, "ssh")
	options := sshOptions{
		fmt.Sprintf("ProxyCommand %s%s exec -- /usr/bin/nc 127.0.0.1 %d", shellPath(executable), profileArgument, guest.SSHPort),
		"IdentityFile " + sshQuote(sshPercent(filepath.Join(dir, "id_ed25519"))),
		"IdentitiesOnly yes",
		// The command channel reaches only this Mac's own guest, and a guest that
		// is installed again has a new host key.
		"StrictHostKeyChecking no",
		"UserKnownHostsFile /dev/null",
		"GlobalKnownHostsFile none",
		"LogLevel ERROR",
	}
	if user != "" {
		options = append(options, "User "+sshQuote(user))
	}
	return options, nil
}

func sshPercent(value string) string { return strings.ReplaceAll(value, "%", "%%") }

func sshQuote(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}

func (options sshOptions) config() string {
	return "Host avm\n    " + strings.Join(options, "\n    ") + "\n"
}

func (options sshOptions) argv(args []string) []string {
	argv := []string{"-F", "/dev/null"}
	for _, option := range options {
		argv = append(argv, "-o", option)
	}
	if i := slices.Index(args, "--"); i >= 0 {
		argv = append(argv, args[:i]...)
		return append(append(argv, "avm"), args[i+1:]...)
	}
	return append(append(argv, args...), "avm")
}

func sshGuestUser(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "Guest.vm", "account.json"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var saved struct {
		User string `json:"user"`
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		return "", fmt.Errorf("读不到子电脑的用户名：%w", err)
	}
	return saved.User, nil
}

func prepareSSH(root string, keygen func(...string) error, authorize func(string) error) error {
	lock, err := os.OpenFile(filepath.Join(root, "ssh.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	dir := filepath.Join(root, "ssh")
	if info, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		// Publish both key files together so a failed generation can be retried.
		staging, err := os.MkdirTemp(root, ".ssh-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(staging)
		key := filepath.Join(staging, "id_ed25519")
		if err := keygen("-q", "-t", "ed25519", "-N", "", "-C", "avm", "-f", key); err != nil {
			return fmt.Errorf("生成 SSH 密钥失败：%w", err)
		}
		if err := os.Chmod(key, 0600); err != nil {
			return err
		}
		if err := os.Rename(staging, dir); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("SSH 密钥目录必须是私有目录")
	}
	key := filepath.Join(dir, "id_ed25519")
	info, err := os.Lstat(key)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return errors.New("SSH 私钥必须是权限为 0600 的文件")
	}
	data, err := os.ReadFile(key + ".pub")
	if err != nil {
		return err
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 || fields[0] != "ssh-ed25519" {
		return errors.New("SSH 公钥格式无效")
	}
	// A replacement guest can reuse the profile, so check its authorized_keys each time.
	return authorize(strings.Join(fields[:2], " "))
}

func sshCommand(root string, args []string) (int, error) {
	if args[0] == "ssh-config" && len(args) != 1 {
		return 2, errors.New("用法：avm ssh-config")
	}
	if !allowed(root, "hostControl") {
		return 1, errHostControlOff
	}
	executable, err := os.Executable()
	if err != nil {
		return 1, err
	}
	user, err := sshGuestUser(root)
	if err != nil {
		return 1, err
	}
	options, err := guestSSHOptions(executable, root, user)
	if err != nil {
		return 1, err
	}
	err = prepareSSH(root, func(args ...string) error {
		cmd := exec.Command("/usr/bin/ssh-keygen", args...)
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}, func(key string) error {
		status, err := guest.Stream(root, guest.Request{Argv: []string{"/bin/sh", "-c", authorizeSSHKey}},
			strings.NewReader(key+"\n"), io.Discard, os.Stderr)
		if err != nil {
			return fmt.Errorf("无法写入子电脑的 SSH 公钥，请确认子电脑已开机并登录：%w", err)
		}
		if status != 0 {
			return fmt.Errorf("子电脑没有保存 SSH 公钥（退出码 %d）", status)
		}
		return nil
	})
	if err != nil {
		return 1, err
	}
	if args[0] == "ssh-config" {
		if _, err := fmt.Print(options.config()); err != nil {
			return 1, err
		}
		return 0, nil
	}
	cmd := exec.Command("/usr/bin/ssh", options.argv(args[1:])...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				return 128 + int(status.Signal()), nil
			}
			return exit.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}

//go:build darwin && arm64

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"local.avm/vm/internal/guestssh"
)

var errHostControlOff = errors.New("avm: 「SSH」已经关掉。在「子电脑设置 → 互联互通」里打开。")

func sshCommand(root, home string, args []string) (int, error) {
	if args[0] == "ssh-config" {
		if len(args) != 1 {
			return 2, errors.New("用法：avm ssh-config")
		}
		line, err := guestssh.Include(root)
		if err != nil {
			return 1, err
		}
		if _, err := fmt.Println(line); err != nil {
			return 1, err
		}
		return 0, nil
	}
	argv, err := sshArguments(root, home, args)
	if err != nil {
		return 2, err
	}
	if !guestssh.Enabled(root) {
		return 1, errHostControlOff
	}
	stdin := os.Stdin
	if args[0] != "ssh" {
		if info, err := stdin.Stat(); err != nil || info.Mode()&os.ModeCharDevice != 0 {
			stdin = nil
		}
	}
	return runSSH("/usr/bin/ssh", argv, stdin)
}

func sshArguments(root, home string, args []string) ([]string, error) {
	argv := []string{"-F", guestssh.ConfigPath(root)}
	alias := guestssh.Alias(root, home)
	if args[0] == "ssh" {
		if i := slices.Index(args, "--"); i >= 0 {
			argv = append(argv, args[1:i]...)
			return append(append(argv, "--", alias), args[i+1:]...), nil
		}
		return append(append(argv, args[1:]...), alias), nil
	}
	command, err := guestArgv(args)
	if err != nil {
		return nil, err
	}
	// OpenSSH 拼接远端参数，再由子电脑的登录 shell 解析。
	for i, arg := range command {
		command[i] = guestssh.ShellArgument(arg)
	}
	return append(argv, "-T", "-o", "BatchMode=yes", "--", alias, strings.Join(command, " ")), nil
}

func runSSH(executable string, argv []string, stdin *os.File) (int, error) {
	cmd := exec.Command(executable, argv...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, os.Stdout, os.Stderr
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

func sshProxy(args []string) (int, error) {
	if len(args) != 2 || !filepath.IsAbs(args[1]) {
		return 2, errors.New("SSH ProxyCommand 缺少子电脑数据目录")
	}
	if !guestssh.Enabled(args[1]) {
		return 1, errHostControlOff
	}
	return guestssh.Proxy(args[1], os.Stdin, os.Stdout, os.Stderr)
}

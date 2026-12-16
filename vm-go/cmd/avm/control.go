//go:build darwin && arm64

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/profile"
)

const usage = `avm：在这台电脑上操作子电脑

用法
  avm vm "命令"            在子电脑里用 zsh 执行一行命令，支持管道和重定向
  avm vm 程序 参数...       在子电脑里直接运行一个程序，参数原样传递
  avm exec -- /路径 参数... 同上，但不经过 shell
  avm ssh [SSH 选项...] [-- 命令 参数...]  用系统 SSH 连接子电脑
  avm ssh-config           输出可粘贴到 SSH 配置里的 Host avm
  avm start                启动子电脑
  avm help                 显示全部命令（网络设置、互联互通、高级设置见后半部分）

例子
  avm vm "sw_vers"
  avm vm "ls ~/Desktop"
  avm vm open -a Safari https://example.com

注意
  子电脑要开着并且已经登录。和 ssh 一样：输出实时返回，管道和重定向的输入会传给命令，Ctrl-C 结束命令。
  需要「子电脑设置 → 互联互通」里的「本电脑 AI 可以操作子电脑」开着（默认开）。`

var errHostControlOff = errors.New("avm: 「本电脑 AI 可以操作子电脑」已经关掉。在「子电脑设置 → 互联互通」里打开。")

// allowed reads a switch of the settings window; it is on until the user turns
// it off.
func allowed(root, name string) bool {
	var saved map[string]json.RawMessage
	return profile.LoadSettings(root, &saved) != nil || string(saved[name]) != "false"
}

// guestArgv is what "avm vm" or "avm exec" runs in the guest.
func guestArgv(args []string) ([]string, error) {
	switch {
	case len(args) >= 2 && args[0] == "vm":
		if len(args) == 2 {
			return []string{"/bin/zsh", "-lc", args[1]}, nil
		}
		return append([]string{"/bin/zsh", "-lc", `exec "$@"`, "avm"}, args[1:]...), nil
	case len(args) >= 3 && args[0] == "exec" && args[1] == "--":
		return args[2:], nil
	}
	return nil, errors.New(usage)
}

// runInGuest returns the exit status of the command.
func runInGuest(root string, args []string) (int, error) {
	argv, err := guestArgv(args)
	if err != nil {
		return 2, err
	}
	if !allowed(root, "hostControl") {
		return 1, errHostControlOff
	}
	// As with ssh, what is piped or redirected in goes to the command. A
	// terminal is left alone, so that "avm vm" can be put in the background.
	var input io.Reader
	if info, err := os.Stdin.Stat(); err == nil && info.Mode()&os.ModeCharDevice == 0 {
		input = os.Stdin
	}
	status, err := guest.Stream(root, guest.Request{Argv: argv}, input, os.Stdout, os.Stderr)
	if err != nil {
		return 1, fmt.Errorf("avm: 连不上子电脑，它开着并且登录了吗？（%w）", err)
	}
	return status, nil
}

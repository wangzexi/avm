//go:build darwin && arm64

package main

import (
	"errors"
	"slices"
)

const usage = `avm：在主电脑上操作子电脑

用法
  avm vm "命令"            在子电脑里用 zsh 执行一行命令，支持管道和重定向
  avm vm 程序 参数...       在子电脑里直接运行一个程序，参数原样传递
  avm exec -- /路径 参数... 通过 SSH 执行程序，不分配终端
  avm ssh [SSH 选项...] [-- 命令 参数...]  用系统 SSH 连接子电脑
  avm ssh-config           输出可粘贴到主电脑 SSH 配置顶部的 Include 行
  avm screen help          查看和操作子电脑的屏幕
  avm start                启动子电脑
  avm help                 显示全部命令

例子
  avm vm "sw_vers"
  avm vm "ls ~/Desktop"
  avm vm open -a Safari https://example.com

使用命令行时，子电脑需要开机并登录。「子电脑设置 → 互联互通 → 主电脑控制子电脑」里的「SSH」需开启。`

func guestArgv(args []string) ([]string, error) {
	switch {
	case len(args) >= 2 && args[0] == "vm":
		if len(args) == 2 {
			return []string{"/bin/zsh", "-lc", args[1]}, nil
		}
		return append([]string{"/bin/zsh", "-lc", `exec "$@"`, "avm"}, args[1:]...), nil
	case len(args) >= 3 && args[0] == "exec" && args[1] == "--":
		return slices.Clone(args[2:]), nil
	}
	return nil, errors.New(usage)
}

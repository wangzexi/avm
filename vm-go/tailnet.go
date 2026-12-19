//go:build darwin && arm64

package main

import (
	"errors"
	"fmt"
	"os/exec"

	"local.avm/vm/internal/profile"
)

func (c cli) tailnet(args []string) error {
	if len(args) == 1 {
		switch args[0] {
		case "status":
			status, _ := profile.ReadTailnet(c.w.root, guestPID(c.w.root) != 0)
			return c.json(status)
		case "login-url":
			_, link := profile.ReadTailnet(c.w.root, guestPID(c.w.root) != 0)
			if link == "" {
				return errors.New("暂时没有登录链接，请先启用 Tailscale 并启动子电脑")
			}
			fmt.Fprintln(c.out, link)
			return nil
		case "logout":
			return profile.SetTailnet(c.w.root, "logout", false)
		case "on", "off":
			return profile.SetTailnet(c.w.root, "join", args[0] == "on")
		}
	}
	if len(args) == 2 && (args[0] == "exit" || args[0] == "web") && (args[1] == "on" || args[1] == "off") {
		return profile.SetTailnet(c.w.root, args[0], args[1] == "on")
	}
	return errors.New("用法：avm tailnet on|off|status|login-url|logout 或 avm tailnet exit|web on|off")
}

var openTailnetLogin = func(link string) error { return exec.Command("/usr/bin/open", link).Run() }

func (w *routingWindow) tailnetAction(op string, on bool) error {
	if op == "open-login" {
		_, link := profile.ReadTailnet(w.root, guestPID(w.root) != 0)
		if link == "" {
			return errors.New("登录链接暂时不可用")
		}
		return openTailnetLogin(link)
	}
	return profile.SetTailnet(w.root, op, on)
}

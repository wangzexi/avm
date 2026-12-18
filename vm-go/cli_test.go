//go:build darwin && arm64

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"local.avm/vm/internal/plan"
)

// testCLI runs commands against a fresh profile, with a gateway that accepts
// every configuration.
func testCLI(t *testing.T) (string, func(args ...string) (string, error)) {
	t.Helper()
	root := t.TempDir()
	gateway := filepath.Join(root, "gateway")
	if err := os.WriteFile(gateway, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return root, func(args ...string) (string, error) {
		var out bytes.Buffer
		err := runCLI(options{root: root, gateway: gateway}, args, &out)
		return out.String(), err
	}
}

func TestCommandLineRoutesAManualNode(t *testing.T) {
	root, run := testCLI(t)
	node := filepath.Join(root, "node.json")
	for name, address := range map[string]string{"first": "203.0.113.1", "second": "203.0.113.2"} {
		if err := os.WriteFile(node, []byte(`{"type":"socks","server":"`+address+`","server_port":1080,"password":"example"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := run("network", "node", "add", name, node); err != nil {
			t.Fatal(err)
		}
	}
	list, err := run("network", "node", "list")
	if err != nil || !strings.Contains(list, "first") || strings.Contains(list, "example") {
		t.Fatalf("list must name the nodes and keep secrets out: %q %v", list, err)
	}
	if _, err := run("network", "route", "set", "ai", "first,second"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("network", "route", "set", "other", "first", "second"); err != nil {
		t.Fatal(err)
	}
	saved, err := plan.Load(filepath.Join(root, "singbox.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := saved.Rules["claude"].Stages; len(got) != 1 || len(got[0]) != 2 {
		t.Fatalf("one hop with a choice: %v", got)
	}
	if got := saved.Rules["other"].Stages; len(got) != 2 {
		t.Fatalf("two hops in order: %v", got)
	}
	if _, err := run("network", "node", "remove", "first"); err == nil {
		t.Fatal("removed a node a route uses")
	}
	if _, err := run("network", "route", "off", "ai"); err != nil {
		t.Fatal(err)
	}
	listed, err := run("network", "route", "list")
	var rules []struct {
		Rule string     `json:"rule"`
		On   bool       `json:"on"`
		Hops [][]string `json:"hops"`
	}
	if err != nil || json.Unmarshal([]byte(listed), &rules) != nil || rules[0].Rule != "ai" || rules[0].On || len(rules[0].Hops) != 1 {
		t.Fatalf("route list: %s %v", listed, err)
	}
}

func TestCommandLineRefusesWithoutChanging(t *testing.T) {
	root, run := testCLI(t)
	for _, args := range [][]string{
		{"network", "route", "set", "other", "nobody"},
		{"network", "route", "set", "other"},
		{"network", "node", "add", "x", filepath.Join(root, "missing.json")},
		{"network", "sub", "remove", "unknown"},
		{"advanced", "clipboard", "maybe"},
		{"advanced", "hostControl", "off"},
		{"link", "clipboard", "off"},
		{"advanced", "delete"},
		{"network"},
		{"nonsense"},
	} {
		if _, err := run(args...); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "singbox.json")); !os.IsNotExist(err) {
		t.Fatal("a refused command wrote a configuration")
	}
}

func TestCommandLineDeleteRequiresConfirmationAndStoppedGuest(t *testing.T) {
	root, run := testCLI(t)
	bundle := filepath.Join(root, "Guest.vm")
	if err := os.Mkdir(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := run("advanced", "delete"); err == nil {
		t.Fatal("未确认时删除了子电脑")
	}
	lock, err := os.OpenFile(filepath.Join(root, "guest.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := run("advanced", "delete", "--yes"); err == nil {
		t.Fatal("持有磁盘锁时删除了子电脑")
	}
	if _, err := os.Stat(bundle); err != nil {
		t.Fatalf("拒绝删除后应保留子电脑：%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, deleteMarker)); !os.IsNotExist(err) {
		t.Fatalf("拒绝删除时不应登记标记：%v", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if out, err := run("advanced", "delete", "--yes"); err != nil || strings.TrimSpace(out) != "已删除" {
		t.Fatalf("确认删除已关机的子电脑：%q %v", out, err)
	}
	if _, err := os.Stat(bundle); !os.IsNotExist(err) {
		t.Fatalf("确认后应移除子电脑：%v", err)
	}
}

func TestCommandLineSwitches(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root, run := testCLI(t)
	if _, err := run("link", "hostControl", "on"); err == nil {
		t.Fatal("未确认便开启了 SSH 配置")
	}
	if _, err := os.Stat(filepath.Join(home, ".ssh")); !os.IsNotExist(err) {
		t.Fatalf("未确认便创建了 SSH 目录：%v", err)
	}
	checkPreferenceSwitches(t, root, func(name string, on bool) error {
		group := "advanced"
		if name == "hostControl" || name == "guestShell" || name == "guestScreen" {
			group = "link"
		}
		value := "off"
		if on {
			value = "on"
		}
		args := []string{group, name, value}
		if name == "hostControl" && on {
			args = append(args, "--yes")
		}
		out, err := run(args...)
		if err != nil {
			return err
		}
		want := "已生效"
		switch {
		case name == "audio" || name == "microphone":
			want = "下次启动子电脑生效"
		case name == "guestShell" && on:
			want = "已打开。子电脑里的程序现在能完全控制主电脑。"
		case name == "guestScreen" && on:
			want = "已打开。请在「互联互通」检查屏幕录制和辅助功能权限。"
		}
		if strings.TrimSpace(out) != want {
			t.Fatalf("%s %s 的提示：%s", name, value, strconv.Quote(out))
		}
		return nil
	})
	if _, err := run("advanced", "unknown", "on"); err == nil {
		t.Fatal("命令行接受了未知偏好")
	}
	if got := loadPreferences(root); got != testDefaultPreferences {
		t.Fatalf("拒绝未知偏好后保存的配置：%+v", got)
	}
	for _, on := range []bool{true, false} {
		value := "off"
		if on {
			value = "on"
		}
		if _, err := run("link", "guestControl", value); err != nil {
			t.Fatal(err)
		}
		if p := loadPreferences(root); p.GuestShell != on || p.GuestScreen != on {
			t.Fatalf("旧命令 %s 后的授权：%+v", value, p)
		}
	}
	if _, err := run("advanced", "clipboard", "off"); err != nil {
		t.Fatal(err)
	}
	if p := loadPreferences(root); p.Clipboard || !p.Audio || p.GuestShell || p.GuestScreen {
		t.Fatalf("only the clipboard changes: %+v", p)
	}
	status, err := run("status")
	if err != nil || !strings.Contains(status, `"clipboard": false`) || !strings.Contains(status, `"running": false`) {
		t.Fatalf("status: %s %v", status, err)
	}
}

func TestCommandLineTailnetSwitchesAndStatus(t *testing.T) {
	_, run := testCLI(t)
	for _, args := range [][]string{{"tailnet", "on"}, {"tailnet", "exit", "off"}} {
		if _, err := run(args...); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := run("status")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Tailnet struct {
			Enabled bool
			Exit    bool
			State   string
		}
	}
	if err := json.Unmarshal([]byte(raw), &s); err != nil || !s.Tailnet.Enabled || s.Tailnet.Exit || s.Tailnet.State != "waiting_vm" {
		t.Fatalf("status = %+v (%v)", s, err)
	}
	if _, err := run("tailnet", "login-url"); err == nil {
		t.Fatal("returned a login URL with no gateway running")
	}
	if _, err := run("tailnet", "logout"); err != nil {
		t.Fatal(err)
	}
	if raw, err := run("tailnet", "status"); err != nil || !strings.Contains(raw, `"state": "disabled"`) {
		t.Fatalf("tailnet status after logout = %s (%v)", raw, err)
	}
}

func TestCommandLineQueuesScreenSharingRepairWhileStopped(t *testing.T) {
	root, run := testCLI(t)
	repair := func() (string, error) { return run("advanced", "repair-screen-sharing") }
	if _, err := repair(); err == nil {
		t.Fatal("没有子电脑时不应登记修复")
	}
	bundle := filepath.Join(root, "Guest.vm")
	if err := os.Mkdir(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(bundle, grantMarker)
	lock, err := os.Open(filepath.Join(root, "guest.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := repair(); err == nil || !strings.Contains(err.Error(), "请先关闭子电脑") {
		t.Fatalf("磁盘锁未释放时的修复结果：%v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("磁盘锁未释放时不应改动标记：%v", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	for _, pending := range []string{"", grantRestarted, grantScreenRepair} {
		if err := os.WriteFile(marker, []byte(pending), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := repair(); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(marker); err != nil || string(got) != pending {
			t.Fatalf("现有待授权标记 %q 被覆盖成 %q：%v", pending, got, err)
		}
	}
	const unknown = "screen-repair\n"
	if err := os.WriteFile(marker, []byte(unknown), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := repair(); err == nil || !strings.Contains(err.Error(), "待授权标记内容无法识别") {
		t.Fatalf("未知待授权标记的登记结果：%v", err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != unknown {
		t.Fatalf("未知待授权标记被改写为 %q：%v", got, err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	type result struct {
		out string
		err error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			out, err := repair()
			results <- result{out, err}
		}()
	}
	for range 2 {
		got := <-results
		if got.err != nil || !strings.Contains(got.out, "下次启动") {
			t.Errorf("登记修复：%q %v", got.out, got.err)
		}
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != grantScreenRepair {
		t.Fatalf("待授权标记：%q %v", got, err)
	}
}

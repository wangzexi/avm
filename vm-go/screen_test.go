//go:build darwin && arm64

package main

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestScreenRequestsAreCheckedBeforeAnythingHappens(t *testing.T) {
	for _, good := range [][]string{{"shot"}, {"list"}, {"-d", "2", "shot"}, {"-d", "3", "click", "1", "2"}, {"click", "10", "20"}, {"drag", "1", "2", "3", "4"}, {"scroll", "-5"}, {"type", "你好"}, {"key", "cmd+shift+t"}} {
		if _, err := parseScreenAction(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	for _, bad := range [][]string{nil, {"-d", "0", "shot"}, {"-d", "x", "shot"}, {"-d", "2"}, {"click"}, {"click", "10"}, {"click", "a", "b"}, {"shot", "x"}, {"type"}, {"key", "hyper+a"}, {"key", "cmd+"}, {"erase", "1"}} {
		if _, err := parseScreenAction(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	k, err := parseKey("Cmd+Shift+T")
	if err != nil || k.code != 17 || k.flags != 1<<20|1<<17 {
		t.Errorf("cmd+shift+t is %+v %v", k, err)
	}
}

// Neither the screen nor the mouse is touched without the user's switch and the
// matching macOS permission.
func TestScreenNeedsTheSwitchAndThePermission(t *testing.T) {
	original := hostPermissions
	defer func() { hostPermissions = original }()
	hostPermissions = func() permissions { return permissions{} }
	root := t.TempDir()
	handler := hostControl(root, "token")
	ask := func(args ...string) (int, string, string) {
		request := httptest.NewRequest(http.MethodPost, "/screen", strings.NewReader(url.Values{"arg": args}.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Authorization", "Bearer token")
		reply := httptest.NewRecorder()
		handler.ServeHTTP(reply, request)
		return reply.Code, reply.Header().Get("X-Avm-Status"), reply.Body.String()
	}
	if code, _, _ := ask("shot"); code != http.StatusForbidden {
		t.Errorf("with the switch off: %d", code)
	}
	p := loadPreferences(root)
	p.GuestControl = true
	if err := savePreferences(root, p); err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{"shot": noScreenPermission, "click": noInputPermission} {
		request := []string{args}
		if args == "click" {
			request = append(request, "1", "1")
		}
		code, status, body := ask(request...)
		if code != http.StatusOK || status != "1" || !strings.Contains(body, want) {
			t.Errorf("%s without permission: %d %s %q", args, code, status, body)
		}
	}
}

func TestGuestHostScreenHelp(t *testing.T) {
	out, err := exec.Command("/bin/sh", "guest_avm.sh", "help").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "avm host screen shot") ||
		strings.Contains(string(out), "avm "+"screen") {
		t.Fatalf("子电脑帮助：%s %v", out, err)
	}
	if out, err := exec.Command("/bin/sh", "guest_avm.sh", "screen", "list").CombinedOutput(); err == nil ||
		!strings.Contains(string(out), "avm host screen") {
		t.Fatalf("旧命令：%s %v", out, err)
	}
}

func TestGuestHostScreenRoute(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if errors.Is(err, syscall.EPERM) {
		t.Skipf("待主电脑运行：%v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	home := t.TempDir()
	config := filepath.Join(home, ".config", "avm", "host")
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/screen" || r.Header.Get("Authorization") != "Bearer test" ||
			r.ParseForm() != nil || strings.Join(r.PostForm["arg"], " ") != "-d 2 shot" {
			http.Error(w, "子电脑画面请求格式错误", http.StatusBadRequest)
			return
		}
		w.Header().Set("X-Avm-Status", "0")
		_, _ = w.Write([]byte("画面字节"))
	})
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: handler}}
	server.Start()
	defer server.Close()
	if err := os.WriteFile(config, []byte(server.URL+"/exec\ntest\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) ([]byte, error) {
		cmd := exec.Command("/bin/sh", append([]string{"guest_avm.sh"}, args...)...)
		cmd.Env = append(os.Environ(), "HOME="+home)
		return cmd.CombinedOutput()
	}
	path := filepath.Join(home, "图 片.png")
	if out, err := run("host", "screen", "-d", "2", "shot", path); err != nil || strings.TrimSpace(string(out)) != path {
		t.Fatalf("avm host screen：%s %v", out, err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "画面字节" {
		t.Fatalf("截图文件：%q %v", data, err)
	}
}

// Runs where the screen may be captured and the mouse moved, when AVM_TEST_SCREEN
// is set. It puts the pointer back.
func TestEveryScreenCanBeCapturedAndPointedAt(t *testing.T) {
	if os.Getenv("AVM_TEST_SCREEN") == "" {
		t.Skip("set AVM_TEST_SCREEN")
	}
	original := hostPermissions
	defer func() { hostPermissions = original }()
	hostPermissions = func() permissions { return permissions{true, true} }
	t.Logf("\n%s", listScreens())
	for i, s := range screens() {
		data, err := screenshot(t.Context(), i+1)
		if err != nil {
			t.Fatal(err)
		}
		size, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || size.Width != s.width || size.Height != s.height {
			t.Fatalf("screen %d is %d×%d, picture %d×%d %v", i+1, s.width, s.height, size.Width, size.Height, err)
		}
		if err := operate(screenAction{display: i + 1, verb: "move", numbers: []int{100, 100}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		out, err := exec.Command("/usr/bin/osascript", "-l", "JavaScript", "-e",
			`ObjC.import("CoreGraphics"); const p = $.CGEventGetLocation($.CGEventCreate(null)); Math.round(p.x) + "," + Math.round(p.y)`).Output()
		if want := fmt.Sprintf("%d,%d", s.x+100, s.y+100); err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("screen %d: pointer at %s, want %s %v", i+1, out, want, err)
		}
	}
}

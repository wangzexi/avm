//go:build darwin && arm64

package main

import (
	"bytes"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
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

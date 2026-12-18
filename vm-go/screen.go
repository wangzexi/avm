//go:build darwin && arm64

package main

/*
#cgo LDFLAGS: -framework ApplicationServices -framework CoreGraphics
#include <ApplicationServices/ApplicationServices.h>
#include <unistd.h>

static int avmScreenAllowed(void) { return CGPreflightScreenCaptureAccess(); }
static int avmInputAllowed(void) { return AXIsProcessTrusted(); }

// Asking also puts avm in the list in System Settings, ready to be switched on.
static void avmAskScreen(void) { CGRequestScreenCaptureAccess(); }
static void avmAskInput(void) {
	const void *keys[] = {kAXTrustedCheckOptionPrompt};
	const void *values[] = {kCFBooleanTrue};
	CFDictionaryRef options = CFDictionaryCreate(NULL, keys, values, 1, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	AXIsProcessTrustedWithOptions(options);
	CFRelease(options);
}

// The main display is first. Returns how many there are, at most max.
static int avmDisplays(CGRect *bounds, int max) {
	CGDirectDisplayID ids[16];
	uint32_t count = 0;
	if (CGGetActiveDisplayList(16, ids, &count) != kCGErrorSuccess) return 0;
	for (int i = 0; i < (int)count && i < max; i++) bounds[i] = CGDisplayBounds(ids[i]);
	return (int)count < max ? (int)count : max;
}

static void avmPost(CGEventRef event) {
	if (!event) return;
	CGEventPost(kCGHIDEventTap, event);
	CFRelease(event);
	usleep(15000);
}

static void avmMouse(CGEventType type, double x, double y, CGMouseButton button, int clicks) {
	CGEventRef event = CGEventCreateMouseEvent(NULL, type, CGPointMake(x, y), button);
	if (event) CGEventSetIntegerValueField(event, kCGMouseEventClickState, clicks);
	avmPost(event);
}

static void avmClick(double x, double y, int right, int clicks) {
	CGEventType down = right ? kCGEventRightMouseDown : kCGEventLeftMouseDown;
	CGEventType up = right ? kCGEventRightMouseUp : kCGEventLeftMouseUp;
	CGMouseButton button = right ? kCGMouseButtonRight : kCGMouseButtonLeft;
	avmMouse(kCGEventMouseMoved, x, y, button, 0);
	for (int i = 1; i <= clicks; i++) {
		avmMouse(down, x, y, button, i);
		avmMouse(up, x, y, button, i);
	}
}

static void avmMove(double x, double y) { avmMouse(kCGEventMouseMoved, x, y, kCGMouseButtonLeft, 0); }

static void avmDrag(double x1, double y1, double x2, double y2) {
	avmMove(x1, y1);
	avmMouse(kCGEventLeftMouseDown, x1, y1, kCGMouseButtonLeft, 1);
	for (int i = 1; i <= 20; i++)
		avmMouse(kCGEventLeftMouseDragged, x1 + (x2 - x1) * i / 20, y1 + (y2 - y1) * i / 20, kCGMouseButtonLeft, 1);
	avmMouse(kCGEventLeftMouseUp, x2, y2, kCGMouseButtonLeft, 1);
}

static void avmScroll(int lines) {
	avmPost(CGEventCreateScrollWheelEvent(NULL, kCGScrollEventUnitLine, 1, lines));
}

static void avmText(const UniChar *text, int length) {
	for (int down = 1; down >= 0; down--) {
		CGEventRef event = CGEventCreateKeyboardEvent(NULL, 0, down);
		if (event) {
			CGEventSetFlags(event, 0);
			CGEventKeyboardSetUnicodeString(event, length, text);
		}
		avmPost(event);
	}
}

static void avmKey(int code, uint64_t flags) {
	for (int down = 1; down >= 0; down--) {
		CGEventRef event = CGEventCreateKeyboardEvent(NULL, code, down);
		if (event) CGEventSetFlags(event, flags);
		avmPost(event);
	}
}
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"
)

// permissions are the two macOS grants without which the guest can only run
// commands on this Mac.
type permissions struct {
	Screen bool `json:"screen"`
	Input  bool `json:"input"`
}

func ownPermissions() permissions {
	return permissions{Screen: C.avmScreenAllowed() != 0, Input: C.avmInputAllowed() != 0}
}

// hostPermissions asks a new process, because macOS keeps telling a running one
// what was true when it started. Tests replace it.
var hostPermissions = func() permissions {
	var p permissions
	executable, err := os.Executable()
	if err != nil {
		return p
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, executable, "-permissions").Output()
	if err != nil || json.Unmarshal(out, &p) != nil {
		return permissions{}
	}
	return p
}

// requestPermission has macOS offer one of the grants and opens its page in
// System Settings. Only the user can switch it on.
func requestPermission(name string) error {
	var pane string
	switch name {
	case "screen":
		C.avmAskScreen()
		pane = "Privacy_ScreenCapture"
	case "input":
		C.avmAskInput()
		pane = "Privacy_Accessibility"
	default:
		return errors.New("设置请求无效")
	}
	return exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?"+pane).Run()
}

// screenAction is one thing the guest asks to do with the screen.
type screenAction struct {
	// display is which screen is meant, counting from 1, the main one.
	display int
	verb    string
	numbers []int
	text    string
	key     keyPress
}

type keyPress struct {
	code  int
	flags uint64
}

var errScreenUsage = errors.New("avm: 用法不对，运行 avm help 查看")

// parseScreenAction checks a request completely before anything is done.
func parseScreenAction(args []string) (screenAction, error) {
	display := 1
	if len(args) > 1 && args[0] == "-d" {
		n, err := strconv.Atoi(args[1])
		if err != nil || n < 1 || n > 16 {
			return screenAction{}, errScreenUsage
		}
		display, args = n, args[2:]
	}
	if len(args) == 0 {
		return screenAction{}, errScreenUsage
	}
	a := screenAction{display: display, verb: args[0]}
	rest := args[1:]
	count := map[string]int{"list": 0, "shot": 0, "click": 2, "double": 2, "right": 2, "move": 2, "drag": 4, "scroll": 1}
	if want, ok := count[a.verb]; ok {
		if len(rest) != want {
			return a, errScreenUsage
		}
		for _, s := range rest {
			n, err := strconv.Atoi(s)
			if err != nil || n < -100000 || n > 100000 {
				return a, errScreenUsage
			}
			a.numbers = append(a.numbers, n)
		}
		return a, nil
	}
	if len(rest) != 1 || rest[0] == "" {
		return a, errScreenUsage
	}
	switch a.verb {
	case "type":
		a.text = rest[0]
		return a, nil
	case "key":
		var err error
		a.key, err = parseKey(rest[0])
		return a, err
	}
	return a, errScreenUsage
}

var keyCodes = map[string]int{
	"a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8, "v": 9, "b": 11,
	"q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17, "1": 18, "2": 19, "3": 20, "4": 21,
	"6": 22, "5": 23, "=": 24, "9": 25, "7": 26, "-": 27, "8": 28, "0": 29, "]": 30, "o": 31,
	"u": 32, "[": 33, "i": 34, "p": 35, "return": 36, "enter": 36, "l": 37, "j": 38, "'": 39,
	"k": 40, ";": 41, "\\": 42, ",": 43, "/": 44, "n": 45, "m": 46, ".": 47, "tab": 48,
	"space": 49, "`": 50, "delete": 51, "backspace": 51, "escape": 53, "esc": 53,
	"home": 115, "pageup": 116, "forwarddelete": 117, "end": 119, "pagedown": 121,
	"left": 123, "right": 124, "down": 125, "up": 126,
	"f1": 122, "f2": 120, "f3": 99, "f4": 118, "f5": 96, "f6": 97, "f7": 98, "f8": 100,
	"f9": 101, "f10": 109, "f11": 103, "f12": 111,
}

var modifiers = map[string]uint64{
	"cmd": 1 << 20, "command": 1 << 20, "shift": 1 << 17,
	"alt": 1 << 19, "option": 1 << 19, "ctrl": 1 << 18, "control": 1 << 18,
}

// parseKey reads a name such as "return" or "cmd+shift+t".
func parseKey(name string) (keyPress, error) {
	parts := strings.Split(strings.ToLower(name), "+")
	var k keyPress
	for _, m := range parts[:len(parts)-1] {
		flag, ok := modifiers[m]
		if !ok {
			return k, fmt.Errorf("avm: 不认识的修饰键 %q", m)
		}
		k.flags |= flag
	}
	code, ok := keyCodes[parts[len(parts)-1]]
	if !ok {
		return k, fmt.Errorf("avm: 不认识的按键 %q", parts[len(parts)-1])
	}
	k.code = code
	return k, nil
}

const (
	noScreenPermission = "avm: 主电脑还没允许 avm 录制屏幕。请让用户在「子电脑设置 → 互联互通」里开启「屏幕录制」。"
	noInputPermission  = "avm: 主电脑还没允许 avm 控制鼠标和键盘。请让用户在「子电脑设置 → 互联互通」里开启「辅助功能」。"
)

// screen is one display, in the coordinates that clicking takes. The main one
// starts at 0,0 and the others lie around it.
type screen struct{ x, y, width, height int }

func screens() []screen {
	var bounds [16]C.CGRect
	list := make([]screen, C.avmDisplays(&bounds[0], 16))
	for i := range list {
		b := bounds[i]
		list[i] = screen{int(b.origin.x), int(b.origin.y), int(b.size.width), int(b.size.height)}
	}
	return list
}

func pickScreen(number int) (screen, error) {
	list := screens()
	if number > len(list) {
		return screen{}, fmt.Errorf("avm: 没有第 %d 块屏幕，现在有 %d 块（avm host screen list 查看）", number, len(list))
	}
	return list[number-1], nil
}

func listScreens() []byte {
	var out strings.Builder
	for i, s := range screens() {
		main := ""
		if i == 0 {
			main = "  主屏幕"
		}
		fmt.Fprintf(&out, "%d  %d×%d%s\n", i+1, s.width, s.height, main)
	}
	return []byte(out.String())
}

// screenshot is one display as a PNG, scaled so that one pixel of the picture
// is one unit of the coordinates that clicking on that display takes.
func screenshot(ctx context.Context, number int) ([]byte, error) {
	if !hostPermissions().Screen {
		return nil, errors.New(noScreenPermission)
	}
	s, err := pickScreen(number)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "avm-shot")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "screen.png")
	// A rectangle names the display exactly; screencapture numbers them itself.
	rectangle := fmt.Sprintf("-R%d,%d,%d,%d", s.x, s.y, s.width, s.height)
	if out, err := exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", "-C", "-t", "png", rectangle, file).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("avm: 截图失败：%s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.CommandContext(ctx, "/usr/bin/sips", "-z", strconv.Itoa(s.height), strconv.Itoa(s.width), file).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("avm: 缩放截图失败：%s", strings.TrimSpace(string(out)))
	}
	return os.ReadFile(file)
}

func operate(a screenAction) error {
	if !hostPermissions().Input {
		return errors.New(noInputPermission)
	}
	s, err := pickScreen(a.display)
	if err != nil {
		return err
	}
	// Coordinates come in pairs, measured from the display's top left corner.
	n := func(i int) C.double { return C.double(a.numbers[i] + []int{s.x, s.y}[i%2]) }
	switch a.verb {
	case "click":
		C.avmClick(n(0), n(1), 0, 1)
	case "double":
		C.avmClick(n(0), n(1), 0, 2)
	case "right":
		C.avmClick(n(0), n(1), 1, 1)
	case "move":
		C.avmMove(n(0), n(1))
	case "drag":
		C.avmDrag(n(0), n(1), n(2), n(3))
	case "scroll":
		C.avmScroll(C.int(a.numbers[0]))
	case "key":
		C.avmKey(C.int(a.key.code), C.uint64_t(a.key.flags))
	case "type":
		for i, line := range strings.Split(a.text, "\n") {
			if i > 0 {
				C.avmKey(C.int(keyCodes["return"]), 0)
			}
			for _, r := range line {
				units := utf16.Encode([]rune{r})
				C.avmText((*C.UniChar)(unsafe.Pointer(&units[0])), C.int(len(units)))
			}
		}
	}
	return nil
}

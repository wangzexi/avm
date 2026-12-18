package guestscreen

import (
	"errors"
	"fmt"
	"image"
	"strconv"
	"strings"
)

type Kind uint8

const (
	KeyDown Kind = iota + 1
	KeyUp
	FlagsChanged
	MouseMove
	LeftDown
	LeftUp
	RightDown
	RightUp
	MouseDrag
	Scroll
)

type Event struct {
	Kind  Kind
	Point image.Point
	Count int
	Code  uint16
	Flags uint64
}

type Action struct {
	Verb   string
	Events []Event
}

type modifier struct {
	code uint16
	mask uint64
}

// 同时带上左侧设备标记，虚拟键盘才能识别实际按下的修饰键。
var modifiers = map[string]modifier{
	"cmd": {55, 1<<20 | 0x08}, "shift": {56, 1<<17 | 0x02},
	"alt": {58, 1<<19 | 0x20}, "option": {58, 1<<19 | 0x20},
	"ctrl": {59, 1<<18 | 0x01}, "control": {59, 1<<18 | 0x01},
}

var characterKeys = []struct {
	plain, shifted byte
	code           uint16
}{
	{'a', 'A', 0}, {'b', 'B', 11}, {'c', 'C', 8}, {'d', 'D', 2}, {'e', 'E', 14},
	{'f', 'F', 3}, {'g', 'G', 5}, {'h', 'H', 4}, {'i', 'I', 34}, {'j', 'J', 38},
	{'k', 'K', 40}, {'l', 'L', 37}, {'m', 'M', 46}, {'n', 'N', 45}, {'o', 'O', 31},
	{'p', 'P', 35}, {'q', 'Q', 12}, {'r', 'R', 15}, {'s', 'S', 1}, {'t', 'T', 17},
	{'u', 'U', 32}, {'v', 'V', 9}, {'w', 'W', 13}, {'x', 'X', 7}, {'y', 'Y', 16}, {'z', 'Z', 6},
	{'1', '!', 18}, {'2', '@', 19}, {'3', '#', 20}, {'4', '$', 21}, {'5', '%', 23},
	{'6', '^', 22}, {'7', '&', 26}, {'8', '*', 28}, {'9', '(', 25}, {'0', ')', 29},
	{'-', '_', 27}, {'=', '+', 24}, {'[', '{', 33}, {']', '}', 30}, {'\\', '|', 42},
	{';', ':', 41}, {'\'', '"', 39}, {',', '<', 43}, {'.', '>', 47}, {'/', '?', 44}, {0x60, '~', 50},
	{' ', 0, 49}, {'\t', 0, 48}, {'\n', 0, 36}, {'\r', 0, 36},
}

var namedKeys = map[string]uint16{
	"return": 36, "enter": 36, "tab": 48, "space": 49, "delete": 51, "backspace": 51,
	"esc": 53, "escape": 53, "forwarddelete": 117, "home": 115, "end": 119, "pageup": 116, "pagedown": 121,
	"left": 123, "right": 124, "down": 125, "up": 126,
	"arrowleft": 123, "arrowright": 124, "arrowdown": 125, "arrowup": 126, "plus": 24,
	"f1": 122, "f2": 120, "f3": 99, "f4": 118, "f5": 96, "f6": 97, "f7": 98, "f8": 100,
	"f9": 101, "f10": 109, "f11": 103, "f12": 111, "f13": 105, "f14": 107, "f15": 113,
	"f16": 106, "f17": 64, "f18": 79, "f19": 80, "f20": 90,
}

func characterKey(r rune) (code uint16, shift, ok bool) {
	for _, key := range characterKeys {
		if r == rune(key.plain) {
			return key.code, false, true
		}
		if key.shifted != 0 && r == rune(key.shifted) {
			return key.code, true, true
		}
	}
	return 0, false, false
}

func appendKey(events []Event, code uint16, held []modifier) []Event {
	var flags uint64
	for _, mod := range held {
		flags |= mod.mask
		events = append(events, Event{Kind: FlagsChanged, Code: mod.code, Flags: flags})
	}
	events = append(events, Event{Kind: KeyDown, Code: code, Flags: flags}, Event{Kind: KeyUp, Code: code, Flags: flags})
	for i := len(held) - 1; i >= 0; i-- {
		flags &^= held[i].mask
		events = append(events, Event{Kind: FlagsChanged, Code: held[i].code, Flags: flags})
	}
	return events
}

func keyEvents(combo string) ([]Event, error) {
	parts := strings.Split(strings.ToLower(combo), "+")
	name := parts[len(parts)-1]
	var held []modifier
	var flags uint64
	for _, part := range parts[:len(parts)-1] {
		mod, ok := modifiers[part]
		if !ok || flags&mod.mask != 0 {
			return nil, fmt.Errorf("无效或重复的修饰键 %q", part)
		}
		flags |= mod.mask
		held = append(held, mod)
	}
	code, ok := namedKeys[name]
	shift := name == "plus"
	if !ok && len(name) == 1 {
		code, shift, ok = characterKey(rune(name[0]))
	}
	if !ok {
		return nil, fmt.Errorf("不支持按键 %q", name)
	}
	if mod := modifiers["shift"]; shift && flags&mod.mask == 0 {
		held = append(held, mod)
	}
	return appendKey(nil, code, held), nil
}

func typeEvents(value string) ([]Event, error) {
	if len(value) > 4096 {
		return nil, errors.New("一次最多输入 4096 个 ASCII 字符")
	}
	var events []Event
	for _, r := range value {
		code, shift, ok := characterKey(r)
		if !ok {
			return nil, fmt.Errorf("不支持输入字符 %q（仅支持美式键盘的 ASCII 字符）", r)
		}
		var held []modifier
		if shift {
			held = []modifier{modifiers["shift"]}
		}
		events = appendKey(events, code, held)
	}
	return events, nil
}

func Parse(args []string) (Action, error) {
	if len(args) == 0 {
		return Action{}, errors.New("请指定屏幕命令，运行 avm screen help 查看用法")
	}
	verb := args[0]
	syntax, count := "", 0
	switch verb {
	case "list", "shot":
	case "click", "double", "right", "move":
		syntax, count = " X Y", 2
	case "drag":
		syntax, count = " X1 Y1 X2 Y2", 4
	case "scroll":
		syntax, count = " N", 1
	case "type":
		syntax, count = ` "文字"`, 1
	case "key":
		syntax, count = " 组合", 1
	default:
		return Action{}, fmt.Errorf("未知屏幕命令 %q，运行 avm screen help 查看用法", verb)
	}
	if len(args) != count+1 {
		return Action{}, fmt.Errorf("用法：avm screen %s%s", verb, syntax)
	}
	a := Action{Verb: verb}
	switch verb {
	case "list", "shot":
		return a, nil
	case "key":
		events, err := keyEvents(args[1])
		a.Events = events
		return a, err
	case "type":
		events, err := typeEvents(args[1])
		a.Events = events
		return a, err
	case "scroll":
		n, err := strconv.ParseInt(args[1], 10, 32)
		if err != nil {
			return Action{}, errors.New("滚动量必须是 32 位整数，正数向上")
		}
		a.Events = []Event{{Kind: Scroll, Count: int(n)}}
		return a, nil
	}
	var nums [4]int
	for i, arg := range args[1:] {
		n, err := strconv.ParseInt(arg, 10, 32)
		if err != nil || n < 0 {
			return Action{}, fmt.Errorf("屏幕坐标必须是非负整数，收到 %q", arg)
		}
		nums[i] = int(n)
	}
	start, end := image.Pt(nums[0], nums[1]), image.Pt(nums[2], nums[3])
	a.Events = []Event{{Kind: MouseMove, Point: start}}
	switch verb {
	case "click":
		a.Events = append(a.Events, Event{Kind: LeftDown, Point: start, Count: 1}, Event{Kind: LeftUp, Point: start, Count: 1})
	case "right":
		a.Events = append(a.Events, Event{Kind: RightDown, Point: start, Count: 1}, Event{Kind: RightUp, Point: start, Count: 1})
	case "double":
		for n := 1; n <= 2; n++ {
			a.Events = append(a.Events, Event{Kind: LeftDown, Point: start, Count: n}, Event{Kind: LeftUp, Point: start, Count: n})
		}
	case "drag":
		a.Events = append(a.Events, Event{Kind: LeftDown, Point: start, Count: 1})
		delta := end.Sub(start)
		for step := 1; step <= 12; step++ {
			a.Events = append(a.Events, Event{Kind: MouseDrag, Point: start.Add(delta.Mul(step).Div(12)), Count: 1})
		}
		a.Events = append(a.Events, Event{Kind: LeftUp, Point: end, Count: 1})
	}
	return a, nil
}

package guestscreen

import (
	"image"
	"slices"
	"strings"
	"testing"
)

func TestScreenTypeUSASCII(t *testing.T) {
	a, err := Parse([]string{"type", "aA!zZ_+? `~\t\n"})
	if err != nil {
		t.Fatal(err)
	}
	var codes []uint16
	var shifted []bool
	for _, event := range a.Events {
		if event.Kind == KeyDown {
			codes = append(codes, event.Code)
			shifted = append(shifted, event.Flags != 0)
		}
	}
	if want := []uint16{0, 0, 18, 6, 6, 27, 24, 44, 49, 50, 50, 48, 36}; !slices.Equal(codes, want) {
		t.Errorf("键码 %v，期望 %v", codes, want)
	}
	if want := []bool{false, true, true, false, true, true, true, true, false, false, true, false, false}; !slices.Equal(shifted, want) {
		t.Errorf("Shift %v，期望 %v", shifted, want)
	}
	for _, ch := range []string{"中", "🙂", "\x00", "\x7f"} {
		a, err := Parse([]string{"type", "abc" + ch})
		if err == nil || !strings.Contains(err.Error(), "不支持输入字符") || len(a.Events) != 0 {
			t.Errorf("不支持字符 %q：%v %v", ch, a.Events, err)
		}
	}
}

func TestScreenKeyModifiersReleaseInReverse(t *testing.T) {
	shift, cmd := modifiers["shift"], modifiers["cmd"]
	a, err := Parse([]string{"key", "SHIFT+Cmd+t"})
	want := []Event{
		{Kind: FlagsChanged, Code: shift.code, Flags: shift.mask},
		{Kind: FlagsChanged, Code: cmd.code, Flags: shift.mask | cmd.mask},
		{Kind: KeyDown, Code: 17, Flags: shift.mask | cmd.mask},
		{Kind: KeyUp, Code: 17, Flags: shift.mask | cmd.mask},
		{Kind: FlagsChanged, Code: cmd.code, Flags: shift.mask},
		{Kind: FlagsChanged, Code: shift.code},
	}
	if err != nil || !slices.Equal(a.Events, want) {
		t.Errorf("组合键：%v %v，期望 %v", a.Events, err, want)
	}
	for name, code := range map[string]uint16{"return": 36, "esc": 53, "tab": 48, "arrowleft": 123, "f12": 111} {
		a, err := Parse([]string{"key", name})
		if err != nil || len(a.Events) != 2 || a.Events[0].Code != code {
			t.Errorf("%s：%v %v", name, a.Events, err)
		}
	}
	for _, name := range []string{"cmd++t", "hyper+t", "cmd+ctrl+control+t", "cmd+", "F99"} {
		if _, err := Parse([]string{"key", name}); err == nil {
			t.Errorf("接受了无效组合键 %q", name)
		}
	}
}

func TestScreenPointerSequences(t *testing.T) {
	a, err := Parse([]string{"double", "10", "20"})
	want := []Kind{MouseMove, LeftDown, LeftUp, LeftDown, LeftUp}
	if err != nil || len(a.Events) != len(want) {
		t.Fatalf("双击：%v %v", a.Events, err)
	}
	for i, event := range a.Events {
		if event.Kind != want[i] || event.Count != (i+1)/2 || event.Point != image.Pt(10, 20) {
			t.Errorf("双击事件 %d：%v", i, event)
		}
	}
	a, err = Parse([]string{"drag", "80", "20", "20", "80"})
	if err != nil || len(a.Events) < 4 {
		t.Fatalf("拖动：%v %v", a.Events, err)
	}
	for _, event := range a.Events[2 : len(a.Events)-1] {
		if event.Kind != MouseDrag || event.Point.X < 20 || event.Point.X > 80 {
			t.Errorf("拖动事件：%v", event)
		}
	}
	last := a.Events[len(a.Events)-1]
	if last.Kind != LeftUp || last.Point != image.Pt(20, 80) || a.Events[1].Kind != LeftDown {
		t.Errorf("拖动收尾：%v", a.Events)
	}
}

//go:build darwin && arm64

package main

import (
	"strings"
	"testing"
)

func TestClipboardDecision(t *testing.T) {
	for _, x := range []struct {
		ph, pg, h, g string
		want         clipboardDecision
	}{
		{"a", "a", "b", "a", clipboardToGuest},
		{"a", "a", "a", "b", clipboardToHost},
		{"a", "a", "b", "c", clipboardWait},
		{"a", "a", "a", "a", clipboardWait},
	} {
		if got := decideClipboard([]byte(x.ph), []byte(x.pg), []byte(x.h), []byte(x.g)); got != x.want {
			t.Errorf("%+v: got %v", x, got)
		}
	}
}

// Uses the ruler pasteboard so the user's clipboard is left alone.
func TestPasteboardKeepsChineseWithoutALocale(t *testing.T) {
	t.Setenv("LANG", "")
	t.Setenv("LC_ALL", "C")
	const text = "中文语音测试 🎙"
	copy := pasteboard("/usr/bin/pbcopy", "-pboard", "ruler")
	copy.Stdin = strings.NewReader(text)
	if err := copy.Run(); err != nil {
		t.Skip("no pasteboard in this session:", err)
	}
	got, err := pasteboard("/usr/bin/pbpaste", "-pboard", "ruler").Output()
	if err != nil || string(got) != text {
		t.Fatalf("got %q, %v", got, err)
	}
}

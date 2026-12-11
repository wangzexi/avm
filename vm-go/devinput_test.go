//go:build darwin && arm64

package main

import (
	"reflect"
	"testing"
)

func TestDevFieldsKeepsScreenshotPathWhole(t *testing.T) {
	for line, want := range map[string][]string{
		"shot /Users/a/Library/Application Support/x.png": {"shot", "/Users/a/Library/Application Support/x.png"},
		"click 10 20": {"click", "10", "20"},
	} {
		if got := devFields(line); !reflect.DeepEqual(got, want) {
			t.Errorf("devFields(%q) = %q, want %q", line, got, want)
		}
	}
}

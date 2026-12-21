//go:build darwin && arm64

package main

import "testing"

func TestUpdateMessageSaysWhenARestartIsNeeded(t *testing.T) {
	for _, c := range []struct{ installed, pending, want string }{
		{"0.4.4", "", "已更新到 0.4.4，重新打开应用后生效"},
		{"", "0.4.4", "0.4.4 已安装，重新打开应用后生效"},
		{"", "", "已经是最新版本"},
	} {
		if got := updateMessage(c.installed, c.pending); got != c.want {
			t.Errorf("updateMessage(%q, %q) = %q, want %q", c.installed, c.pending, got, c.want)
		}
	}
}

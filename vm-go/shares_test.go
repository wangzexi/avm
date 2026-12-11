//go:build darwin && arm64

package main

import (
	"testing"

	"local.avm/vm/internal/share"
)

func TestSharingChoicesArePersisted(t *testing.T) {
	root, extra, home := t.TempDir(), t.TempDir(), "/Users/someone"
	if err := addShare(root, home, extra); err != nil {
		t.Fatal(err)
	}
	if err := toggleShare(root, home, home+"/Desktop"); err != nil {
		t.Fatal(err)
	}
	if toggleShare(root, home, "/etc") == nil {
		t.Error("toggled a folder that is not listed")
	}
	saved, err := share.Load(root, home)
	if err != nil || len(saved) != 4 || saved[0].On || !saved[3].On || saved[3].Path != extra {
		t.Fatalf("saved %v, %v", saved, err)
	}
	listed, err := listShares(root, home)
	if err != nil || listed[0].Label != "桌面" || listed[0].On {
		t.Fatalf("listed %v, %v", listed, err)
	}
}

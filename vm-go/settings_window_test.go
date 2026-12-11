//go:build darwin && arm64

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func fakeGuest(t *testing.T) (root string) {
	t.Helper()
	root = t.TempDir()
	bundle := filepath.Join(root, "Guest.vm")
	if err := os.Mkdir(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	settings := `{"mac":"02:00:00:00:00:01","cpus":4,"memory":4294967296,"hardware":"aGFyZHdhcmU="}`
	if err := os.WriteFile(filepath.Join(bundle, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestSettingsPagesChangeTheProfile(t *testing.T) {
	root := fakeGuest(t)
	w := &routingWindow{root: root, home: "/Users/someone"}
	if got := loadPreferences(root); !got.Clipboard || !got.Audio || !got.Microphone {
		t.Fatalf("defaults %+v", got)
	}
	if err := w.changeSettings(`{"op":"pref","name":"clipboard","on":false}`); err != nil {
		t.Fatal(err)
	}
	if err := w.changeSettings(`{"op":"pref","name":"microphone","on":false}`); err != nil {
		t.Fatal(err)
	}
	if err := w.changeSettings(`{"op":"resources","cpus":2,"memory":4}`); err != nil {
		t.Fatal(err)
	}
	if w.changeSettings(`{"op":"resources","cpus":2,"memory":100000}`) == nil {
		t.Error("gave the guest more memory than the Mac has")
	}
	state, err := readSettingsState(root, w.home)
	if err != nil || state.Clipboard || !state.Audio || state.Microphone || state.CPUs != 2 || state.Memory != 4 || !state.Guest {
		t.Fatalf("state %+v, %v", state, err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "Guest.vm", "settings.json"))
	var kept settings
	if json.Unmarshal(data, &kept) != nil || kept.MAC != "02:00:00:00:00:01" || string(kept.Hardware) != "hardware" {
		t.Fatalf("settings lost: %s", data)
	}
}

func TestRecommendationLeavesRoomForTheMac(t *testing.T) {
	for _, c := range []struct{ cores, memory, cpus, size int }{
		{8, 8, 4, 4}, {8, 16, 4, 8}, {10, 24, 6, 10}, {12, 64, 8, 16},
	} {
		if cpus, size := recommend(c.cores, c.memory); cpus != c.cpus || size != c.size {
			t.Errorf("%d cores %d GiB: got %d and %d", c.cores, c.memory, cpus, size)
		}
	}
}

func TestGuestIsDeletedOnlyWhenAsked(t *testing.T) {
	root := fakeGuest(t)
	bundle := filepath.Join(root, "Guest.vm")
	if err := removeDeletedGuest(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bundle); err != nil {
		t.Fatal("deleted without being asked:", err)
	}
	if (&routingWindow{root: root}).deleteGuest() == nil {
		t.Error("deleted from a window no VM opened")
	}
	for _, name := range []string{deleteMarker, "singbox.json"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeDeletedGuest(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bundle); !os.IsNotExist(err) {
		t.Error("guest still there:", err)
	}
	if _, err := os.Stat(filepath.Join(root, "singbox.json")); err != nil {
		t.Error("network settings removed:", err)
	}
}

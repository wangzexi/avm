//go:build darwin && arm64

package main

import (
	"os"
	"os/user"
	"path/filepath"
	"testing"
)

func TestNewGuestsUseTheHostUserName(t *testing.T) {
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	root := fakeGuest(t)
	if state, err := readSettingsState(root, "/Users/someone"); err != nil || state.Account != nil {
		t.Fatalf("an account nobody made: %+v %v", state.Account, err)
	}
	if err := saveAccount(root + "/Guest.vm"); err != nil {
		t.Fatal(err)
	}
	state, err := readSettingsState(root, "/Users/someone")
	if err != nil || state.Account == nil || *state.Account != (account{current.Username, "1111"}) {
		t.Fatalf("got %+v %v", state.Account, err)
	}
}

func TestSetupRunsOnlyForANewGuestAndRetriesAfterFailure(t *testing.T) {
	bundle := t.TempDir()
	if err := finishSetup(bundle); err != nil {
		t.Fatalf("a guest that needs nothing: %v", err)
	}
	marker := filepath.Join(bundle, setupMarker)
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// There is no disk here to set up.
	if finishSetup(bundle) == nil {
		t.Fatal("set up nothing")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("would not try again")
	}
}

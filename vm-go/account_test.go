//go:build darwin && arm64

package main

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewGuestsUseTheHostUserName(t *testing.T) {
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	root := fakeGuest(t)
	bundle := filepath.Join(root, "Guest.vm")
	if who := loadAccount(bundle); who != nil {
		t.Fatalf("an account nobody made: %+v", who)
	}
	if err := saveAccount(bundle); err != nil {
		t.Fatal(err)
	}
	if who := loadAccount(bundle); who == nil || *who != (account{current.Username}) {
		t.Fatalf("got %+v", who)
	}
}

func TestSetupRunsOnlyForANewGuestAndRetriesAfterFailure(t *testing.T) {
	bundle := t.TempDir()
	if err := finishSetup(bundle); err != nil {
		t.Fatalf("a guest that needs nothing: %v", err)
	}
	marker := filepath.Join(bundle, setupMarker)
	if err := os.WriteFile(marker, []byte("fake-password"), 0600); err != nil {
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

func TestPasswordValidation(t *testing.T) {
	for _, password := range []string{"1111", "八九十甲", " a b ", strings.Repeat("x", 2000)} {
		if err := checkPassword(password); err != nil {
			t.Error(err)
		}
	}
	for _, password := range []string{"", "111", "八九十", "fake\npassword"} {
		if err := checkPassword(password); err == nil {
			t.Error("accepted invalid password")
		}
	}
}

func TestReadPassword(t *testing.T) {
	const password = " fake password "
	for _, suffix := range []string{"", "\nignored", "\r\n"} {
		got, err := readPassword(strings.NewReader(password + suffix))
		if err != nil || got != password {
			t.Fatalf("password changed: %v", err)
		}
	}
	for _, input := range []string{"", "111\n"} {
		if _, err := readPassword(strings.NewReader(input)); err == nil {
			t.Error("accepted invalid input")
		}
	}
}

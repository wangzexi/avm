//go:build darwin && arm64

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
)

// A new guest's account has the host user's name, so that paths match, and a
// password nobody has to invent. Whoever can reach the guest is already logged
// in to the host, so the password only satisfies macOS.
const guestPassword = "1111"

const accountName = "account.json"

type account struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

func newAccount() (account, error) {
	current, err := user.Current()
	if err != nil {
		return account{}, err
	}
	return account{current.Username, guestPassword}, nil
}

// saveAccount records the account a guest was made with, for the settings
// window to show.
func saveAccount(bundle string) error {
	a, err := newAccount()
	if err != nil {
		return err
	}
	data, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return replaceFile(filepath.Join(bundle, accountName), data)
}

// setupMarker is in a guest that was installed but has no account yet.
const setupMarker = "setup-pending"

// finishSetup gives a newly installed guest its account, before it first
// boots. A failure leaves the marker so the next start tries again.
func finishSetup(bundle string) error {
	marker := filepath.Join(bundle, setupMarker)
	if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	who, err := newAccount()
	if err != nil {
		return err
	}
	fmt.Println("avm-vm-go: setting up the account")
	if err := prepareGuestDisk(filepath.Join(bundle, "disk.img"), who); err != nil {
		return fmt.Errorf("setting up the new guest: %w", err)
	}
	if err := saveAccount(bundle); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(bundle, grantMarker), nil, 0600); err != nil {
		return err
	}
	return os.Remove(marker)
}

// loadAccount returns nil for a guest AVM did not make an account for.
func loadAccount(bundle string) *account {
	data, err := os.ReadFile(filepath.Join(bundle, accountName))
	var a account
	if err != nil || json.Unmarshal(data, &a) != nil || a.User == "" {
		return nil
	}
	return &a
}

//go:build darwin && arm64

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"local.avm/vm/internal/guestssh"
)

// A new guest's account has the host user's name, so that paths match, and the
// password the user chose. It is kept only until the guest has its account:
// whoever knows it can sign in over Tailscale.
const accountName = "account.json"

type account struct {
	User string `json:"user"`
}

func newAccount() (account, error) {
	current, err := user.Current()
	if err != nil {
		return account{}, err
	}
	return account{current.Username}, nil
}

// checkPassword is macOS's own rule for a password. A blank one is left out:
// Remote Login and Screen Sharing refuse it.
func checkPassword(password string) error {
	if utf8.RuneCountInString(password) < 4 {
		return errors.New("密码至少 4 位（macOS 的要求）")
	}
	if strings.ContainsAny(password, "\r\n") {
		return errors.New("密码里不能有换行")
	}
	return nil
}

// readPassword takes a password given on standard input, so that it is never in
// a command line other programs can see.
func readPassword(input io.Reader) (string, error) {
	line, err := bufio.NewReader(input).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	password := strings.TrimRight(line, "\r\n")
	return password, checkPassword(password)
}

// saveAccount records the account a guest was made with.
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

// setupMarker is in a guest that was installed but has no account yet. It holds
// the password the account will get.
const setupMarker = "setup-pending"

// finishSetup gives a newly installed guest its account, before it first
// boots. A failure leaves the marker so the next start tries again.
func finishSetup(bundle string) error {
	marker := filepath.Join(bundle, setupMarker)
	password, err := os.ReadFile(marker)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := checkPassword(string(password)); err != nil {
		return fmt.Errorf("这台子电脑没有设好密码，请删掉后重新安装: %w", err)
	}
	who, err := newAccount()
	if err != nil {
		return err
	}
	fmt.Println("avm-vm-go: setting up the account")
	key, err := guestssh.LoadKey(filepath.Dir(bundle))
	if err != nil {
		return err
	}
	publicKey := guestssh.PublicKey(key)
	if err := prepareGuestDisk(filepath.Join(bundle, "disk.img"), who, string(password), publicKey); err != nil {
		return fmt.Errorf("设置新子电脑失败：%w", err)
	}
	if err := saveAccount(bundle); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(bundle, grantMarker), nil, 0600); err != nil {
		return err
	}
	if err := recordSSHAuthorization(bundle, publicKey); err != nil {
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

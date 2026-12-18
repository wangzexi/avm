//go:build darwin && arm64

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"time"

	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/guestssh"
)

const sshAuthorization = "ssh-authorized"

func recordSSHAuthorization(bundle string, publicKey []byte) error {
	return replaceFile(filepath.Join(bundle, sshAuthorization), publicKey)
}

func startGuestSSH(root, bundle string) (func(), error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	who := loadAccount(bundle)
	if who == nil {
		// 早期子电脑和开发模板的用户名原本就由系统 ssh 缺省选择。
		current, err := user.Current()
		if err != nil {
			return nil, err
		}
		who = &account{current.Username}
	}
	key, err := guestssh.LoadKey(root)
	if err != nil {
		return nil, err
	}
	stop, err := guestssh.Start(root, home, filepath.Join(filepath.Dir(executable), "avm"), who.User, key)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	go authorizeExistingGuest(ctx, root, bundle, guestssh.PublicKey(key))
	return func() { cancel(); stop() }, nil
}

func authorizeExistingGuest(ctx context.Context, root, bundle string, publicKey []byte) {
	saved, err := os.ReadFile(filepath.Join(bundle, sshAuthorization))
	if err == nil && bytes.Equal(saved, publicKey) {
		return
	}
	// 旧子电脑要等用户登录后才有命令通道。记录成功后不再改授权文件。
	retry := time.NewTicker(3 * time.Second)
	defer retry.Stop()
	for ctx.Err() == nil {
		err := guest.Pipe(root, 2*time.Second, bytes.NewReader(publicKey), io.Discard, "/bin/sh", "-c", authorizeSSHKey)
		if err == nil {
			if ctx.Err() == nil {
				if err := recordSSHAuthorization(bundle, publicKey); err != nil {
					fmt.Fprintln(os.Stderr, "记录子电脑 SSH 授权:", err)
				}
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-retry.C:
		}
	}
}

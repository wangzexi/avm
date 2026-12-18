package guestssh

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/crypto/ssh"
)

const (
	privateKeyName = "id_ed25519"
	publicKeyName  = privateKeyName + ".pub"
)

func lockSSH(root string) (*os.File, error) {
	lock, err := os.OpenFile(filepath.Join(root, "ssh.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		_ = lock.Close()
		return nil, err
	}
	return lock, nil
}

func LoadKey(root string) (ed25519.PrivateKey, error) {
	lock, err := lockSSH(root)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	dir := filepath.Join(root, "ssh")
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("SSH 数据目录必须是私有目录")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, privateKeyName)
	info, err = os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		block, err := ssh.MarshalPrivateKey(key, "avm")
		if err != nil {
			return nil, err
		}
		if err := writeFile(path, pem.EncodeToMemory(block), 0600); err != nil {
			return nil, err
		}
		return key, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.New("SSH 私钥必须是权限为 0600 的文件")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	raw, err := ssh.ParseRawPrivateKey(data)
	if err != nil {
		return nil, err
	}
	key, ok := raw.(*ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("AVM SSH 私钥必须为 ed25519")
	}
	return *key, nil
}

func PublicKey(key ed25519.PrivateKey) []byte {
	public, _ := ssh.NewPublicKey(key.Public())
	return ssh.MarshalAuthorizedKey(public)
}

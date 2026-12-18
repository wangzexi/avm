package guestssh

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"local.avm/vm/internal/profile"
)

const includeMarker = " # AVM 自动管理"

func Include(root string) (string, error) {
	path := ConfigPath(root)
	if err := checkSSHText(path); err != nil {
		return "", err
	}
	// Include 展开变量后按 glob 查找。方括号让 OpenSSH 保留字面量 ${。
	path = strings.NewReplacer(`\`, `\\`, "[", `\[`, "*", `\*`, "?", `\?`, "${", "[$]{", "%", "%%").Replace(path)
	return "Include " + sshQuote(path) + includeMarker, nil
}

func HasInclude(home, root string) bool {
	include, err := Include(root)
	if err != nil {
		return false
	}
	path := filepath.Join(home, ".ssh", "config")
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	_, found := withoutInclude(data, include)
	return found
}

func SetEnabled(home, root string, on bool) error {
	lock, err := lockSSH(root)
	if err != nil {
		return err
	}
	defer lock.Close()
	save := func() error { return profile.SaveSettings(root, map[string]bool{"hostControl": on}) }
	if !on {
		// 即使 SSH 配置写入失败，也先撤销签名和新连接。
		if err := save(); err != nil {
			return err
		}
		_, err := updateInclude(home, root, false)
		return err
	}
	changed, err := updateInclude(home, root, true)
	if err != nil {
		return err
	}
	if err := save(); err != nil {
		if changed {
			_, rollback := updateInclude(home, root, false)
			return errors.Join(err, rollback)
		}
		return err
	}
	return nil
}

func updateInclude(home, root string, on bool) (bool, error) {
	include, err := Include(root)
	if err != nil {
		return false, err
	}
	dir := filepath.Join(home, ".ssh")
	if on {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return false, err
		}
	}
	lock, err := os.Open(dir)
	if errors.Is(err, os.ErrNotExist) && !on {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer lock.Close()
	// 各 profile 共用一份配置，锁目录以免原子替换配置文件后丢失锁。
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return false, err
	}
	path := filepath.Join(dir, "config")
	var original []byte
	mode := os.FileMode(0600)
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if !on {
			return false, nil
		}
	case err != nil:
		return false, err
	default:
		if info.Mode()&os.ModeSymlink != 0 {
			path, err = filepath.EvalSymlinks(path)
			if err != nil {
				return false, err
			}
			info, err = os.Stat(path)
			if err != nil {
				return false, err
			}
		}
		if !info.Mode().IsRegular() {
			return false, errors.New("主电脑的 SSH 配置必须是普通文件")
		}
		mode = info.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
		original, err = os.ReadFile(path)
		if err != nil {
			return false, err
		}
	}
	data, found := withoutInclude(original, include)
	if on {
		data = append([]byte(include+"\n"), data...)
	} else if !found {
		return false, nil
	}
	if bytes.Equal(original, data) {
		return false, nil
	}
	return true, writeFile(path, data, mode)
}

func withoutInclude(data []byte, include string) ([]byte, bool) {
	var output []byte
	found := false
	for line := range bytes.SplitAfterSeq(data, []byte{'\n'}) {
		text := bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})
		if string(text) == include {
			found = true
		} else {
			output = append(output, line...)
		}
	}
	return output, found
}

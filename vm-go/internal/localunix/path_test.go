package localunix

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShortUnixPathResolvesToProfile(t *testing.T) {
	profile := filepath.Join(t.TempDir(), strings.Repeat("子", 45))
	if err := os.Mkdir(profile, 0700); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(profile, "agent.sock")
	address, cleanup, err := Path(want, false)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(address) >= 104 {
		t.Fatalf("套接字地址超过 sun_path：%s", address)
	}
	dir := filepath.Dir(filepath.Dir(address))
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("短路径目录权限不正确：%v，%v", info, err)
	}
	if err := os.WriteFile(address, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(want); err != nil || string(data) != "test" {
		t.Fatalf("短入口没有指向 profile：%q，%v", data, err)
	}
	cleanup()
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("短入口没有清理：%v", err)
	}
}

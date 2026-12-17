//go:build darwin && arm64

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	vz "github.com/Code-Hex/vz/v4"

	"local.avm/vm/internal/profile"
)

func TestGuestDeletionFollowsShutdownOutcome(t *testing.T) {
	for _, tt := range []struct {
		name   string
		queue  bool
		force  bool
		delete bool
	}{
		{name: "旧标记后正常退出"},
		{name: "确认后正常退出", queue: true, delete: true},
		{name: "确认后强制退出", queue: true, force: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := fakeGuest(t)
			kept := map[string]string{
				"singbox.json":       `{"route":{"final":"avm-block"}}`,
				profile.SettingsName: `{"folders":[{"path":"/Users/example/Desktop","on":true}]}`,
			}
			for name, body := range kept {
				if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			marker := filepath.Join(root, deleteMarker)
			if err := os.WriteFile(marker, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := cancelGuestDeletion(root); err != nil {
				t.Fatal(err)
			}
			if tt.queue {
				if err := queueGuestDeletion(root); err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(marker); err != nil || len(got) != 0 {
					t.Fatalf("本轮待删标记：%q %v", got, err)
				}
			}
			bundle := filepath.Join(root, "Guest.vm")
			if _, err := os.Stat(bundle); err != nil {
				t.Fatalf("完成关机前应保留子电脑：%v", err)
			}
			ctx, quit := context.WithCancel(t.Context())
			quit()
			vm := &fakeShutdownVM{accepts: true}
			vm.state.Store(int32(vz.VirtualMachineStateRunning))
			wait := func(time.Duration) bool {
				if tt.force {
					return false
				}
				vm.state.Store(int32(vz.VirtualMachineStateStopped))
				return true
			}
			outcome := waitForGuestExit(ctx, nil, vm, nil, wait, func() {}, func(bool) {}, io.Discard)
			if outcome.clean != !tt.force || (vm.forced.Load() == 1) != tt.force || !guestStopped(vm) {
				t.Fatalf("关机结果 %+v，强制关机 %d 次，状态 %s", outcome, vm.forced.Load(), vm.State())
			}
			if err := finishGuestDeletion(root, outcome); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("退出后应清除待删标记：%v", err)
			}
			_, err := os.Stat(bundle)
			if (tt.delete && !errors.Is(err, os.ErrNotExist)) || (!tt.delete && err != nil) {
				t.Errorf("Guest.vm 查询结果：%v，期望删除：%t", err, tt.delete)
			}
			for name, want := range kept {
				if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
					t.Errorf("退出后保存的 %s：%q %v", name, got, err)
				}
			}
		})
	}
}

//go:build darwin && arm64

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWindowProcessesStopsAndReapsGateway(t *testing.T) {
	var processes windowProcesses
	defer processes.stop()
	pidFile := filepath.Join(t.TempDir(), "pid")
	finished := make(chan error, 1)
	go func() {
		_, err := processes.run(5*time.Second, "/bin/sh", "-c", `echo $$ > "$1"; exec /bin/sleep 60`, "test", pidFile)
		finished <- err
	}()
	var pid int
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline) && pid == 0; {
		data, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		if pid == 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if pid == 0 {
		t.Fatal("试测进程没有启动")
	}
	processes.stop()
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatalf("试测进程退出结果：%v", err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("试测进程仍存在：%v", err)
	}
	if _, err := processes.run(time.Second, "/bin/true"); !errors.Is(err, context.Canceled) {
		t.Fatalf("设置窗口退出后仍接受试测：%v", err)
	}
}

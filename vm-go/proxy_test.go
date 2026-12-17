//go:build darwin && arm64

package main

import (
	"bytes"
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

func TestSaveProxyIfPreservesActiveConfigOnFailure(t *testing.T) {
	original := []byte("{\"route\":{ \"final\":\"avm-block\" }}\n")
	winner := []byte("{\"route\":{\"final\":\"winner\"}}\n")
	candidate := []byte("{\"route\":{\"final\":\"candidate\"}}\n")
	for _, scenario := range []string{"stale-hash", "failed-check", "canceled-check"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			active := filepath.Join(root, "singbox.json")
			if err := os.WriteFile(active, original, 0600); err != nil {
				t.Fatal(err)
			}
			expected, err := savedHash(active)
			if err != nil {
				t.Fatal(err)
			}
			gateway := filepath.Join(root, "gateway")
			writeChecker := func(script string) {
				t.Helper()
				if err := os.WriteFile(gateway, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			want := original
			switch scenario {
			case "stale-hash":
				if err := saveProxyIf("/usr/bin/true", active, winner, &expected); err != nil {
					t.Fatal(err)
				}
				want = winner
				marker := filepath.Join(root, "checked")
				t.Setenv("AVM_TEST_CHECK_MARKER", marker)
				writeChecker(`echo "$1" > "$AVM_TEST_CHECK_MARKER"`)
				if err := saveProxyIf(gateway, active, candidate, &expected); err == nil || !strings.Contains(err.Error(), "配置已被其他操作修改") {
					t.Fatalf("使用旧哈希的保存结果：%v", err)
				}
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatalf("哈希冲突时仍尝试校验：%v", err)
				}
			case "failed-check":
				writeChecker(`[ "$1" = check ] && [ -s "$2" ] || exit 2
echo 'invalid candidate' >&2
exit 1`)
				if err := saveProxyIf(gateway, active, candidate, &expected); err == nil || !strings.Contains(err.Error(), "检查失败：invalid candidate") {
					t.Fatalf("校验失败时的保存结果：%v", err)
				}
			case "canceled-check":
				pidFile := filepath.Join(root, "check.pid")
				t.Setenv("AVM_TEST_CHECK_PID", pidFile)
				// 让校验命令保持同一个 PID，便于断言关闭窗口后已回收该进程。
				writeChecker(`[ "$1" = check ] && [ -s "$2" ] || exit 2
echo $$ > "$AVM_TEST_CHECK_PID"
exec /bin/sleep 60`)
				var processes windowProcesses
				var saveErr error
				finished := make(chan struct{})
				go func() {
					defer close(finished)
					saveErr = processes.saveProxyIf(gateway, active, candidate, &expected)
				}()
				defer func() {
					processes.stop()
					<-finished
				}()
				var pid int
				for deadline := time.Now().Add(5 * time.Second); pid == 0 && time.Now().Before(deadline); {
					data, _ := os.ReadFile(pidFile)
					pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
					if pid == 0 {
						time.Sleep(10 * time.Millisecond)
					}
				}
				if pid == 0 {
					t.Fatal("校验进程没有启动")
				}
				if err := saveProxyIf("/usr/bin/true", active, winner, &expected); err == nil || !strings.Contains(err.Error(), "代理正在被另一项操作修改") {
					t.Errorf("校验期间的并发写入结果：%v", err)
				}
				processes.stop()
				<-finished
				if !errors.Is(saveErr, context.Canceled) {
					t.Fatalf("取消校验时的保存结果：%v", saveErr)
				}
				if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
					t.Fatalf("校验进程仍存在：%v", err)
				}
			}
			if data, err := os.ReadFile(active); err != nil || !bytes.Equal(data, want) {
				t.Errorf("保存失败后原配置发生变化，读到 %q，错误 %v", data, err)
			}
			if files, err := filepath.Glob(filepath.Join(root, ".gateway-*.json")); err != nil || len(files) != 0 {
				t.Errorf("保存失败后仍有候选文件 %v，错误 %v", files, err)
			}
		})
	}
}

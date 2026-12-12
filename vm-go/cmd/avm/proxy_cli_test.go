//go:build darwin && arm64

package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/profile"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestApplyDoesNotChangeConfigWithoutGuest(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()
	old := []byte(`{"outbounds":[]}`)
	candidate := []byte(`{"outbounds":[{"type":"block","tag":"x"}]}`)
	if err := os.WriteFile(filepath.Join(root, "singbox.json"), old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "candidate.json"), candidate, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "avm-gateway"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	err := proxyCommand(root, bin, []string{"apply", filepath.Join(root, "candidate.json")})
	if err == nil || !strings.Contains(err.Error(), "Agent") {
		t.Fatalf("expected guest failure: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "singbox.json"))
	if err != nil || string(got) != string(old) {
		t.Fatalf("configuration changed: %v", err)
	}
}
func TestRollbackPreservesConcurrentChanges(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "singbox.json")
	candidate := []byte("candidate")
	old := []byte("old")
	if err := os.WriteFile(p, []byte("another change"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rollbackProxy(root, old, true, profile.Hash(candidate)); err == nil {
		t.Fatal("overwrote concurrent change")
	}
	got, _ := os.ReadFile(p)
	if string(got) != "another change" {
		t.Fatal("concurrent config lost")
	}
	if err := os.WriteFile(p, candidate, 0600); err != nil {
		t.Fatal(err)
	}
	if err := rollbackProxy(root, old, true, profile.Hash(candidate)); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(p)
	if string(got) != "old" {
		t.Fatal("old config not restored")
	}
}
func TestParseExitTrace(t *testing.T) {
	if ip, loc, err := parseExitTrace([]byte("ip=192.0.2.1\nloc=BE\n")); err != nil || ip != "192.0.2.1" || loc != "BE" {
		t.Fatalf("%s %s %v", ip, loc, err)
	}
	if _, _, err := parseExitTrace([]byte("ip=bad\nloc=BE")); err == nil {
		t.Fatal("invalid IP accepted")
	}
}

func TestApplyVerifiesGuestAndRollsBackOnFailure(t *testing.T) {
	for _, succeed := range []bool{true, false} {
		t.Run(fmt.Sprint(succeed), func(t *testing.T) {
			root, err := os.MkdirTemp(".", ".proxy-test-")
			if err != nil {
				t.Fatal(err)
			}
			root, err = filepath.Abs(root)
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(root)
			bin := filepath.Join(root, "bin")
			if err = os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(bin, "avm-gateway"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
				t.Fatal(err)
			}
			active := filepath.Join(root, "singbox.json")
			old := []byte(`{"outbounds":[]}`)
			candidate := []byte(`{"outbounds":[{"type":"block","tag":"test"}]}`)
			if err = os.WriteFile(active, old, 0600); err != nil {
				t.Fatal(err)
			}
			cand := filepath.Join(root, "candidate.json")
			if err = os.WriteFile(cand, candidate, 0600); err != nil {
				t.Fatal(err)
			}
			sock, err := net.Listen("unix", filepath.Join(root, "exec.sock"))
			if err != nil {
				t.Fatal(err)
			}
			defer sock.Close()
			done, stopped := make(chan struct{}), make(chan struct{})
			// 等写状态的协程退出，否则它会在清理目录时又写进文件。
			defer func() { close(done); <-stopped }()
			update := func() {
				b, e := os.ReadFile(active)
				if e != nil {
					return
				}
				s := profile.Status{State: "loaded", AppliedHash: profile.Hash(b), Updated: time.Now().Unix(), Instance: "test", Revision: 1}
				data, _ := json.Marshal(s)
				// 原地重写会让被测代码偶尔读到半个文件。
				next := filepath.Join(root, "gateway-status.next")
				if os.WriteFile(next, data, 0600) == nil {
					_ = os.Rename(next, filepath.Join(root, "gateway-status.json"))
				}
			}
			update()
			go func() {
				defer close(stopped)
				tick := time.NewTicker(10 * time.Millisecond)
				defer tick.Stop()
				for {
					select {
					case <-done:
						return
					case <-tick.C:
						update()
					}
				}
			}()
			go func() {
				for {
					c, e := sock.Accept()
					if e != nil {
						return
					}
					go func() {
						defer c.Close()
						line, e := bufio.NewReader(c).ReadBytes('\n')
						if e != nil {
							return
						}
						var request guest.Request
						if json.Unmarshal(bytes.TrimSpace(line), &request) != nil || len(request.Argv) == 0 {
							return
						}
						status, output := 0, ""
						if request.Argv[0] == "/usr/bin/curl" {
							if succeed {
								output = "ip=192.0.2.1\nloc=BE\n"
							} else {
								status = 28
							}
						}
						frame := binary.BigEndian.AppendUint32([]byte{'o'}, uint32(len(output)))
						frame = append(append(frame, output...), 'x', 0, 0, 0, 4, 0, 0, 0, byte(status))
						_, _ = c.Write(frame)
					}()
				}
			}()
			err = proxyCommand(root, bin, []string{"apply", cand})
			if succeed && err != nil {
				t.Fatal(err)
			}
			if !succeed && (err == nil || !strings.Contains(err.Error(), "已恢复并确认")) {
				t.Fatalf("expected confirmed rollback: %v", err)
			}
			got, e := os.ReadFile(active)
			if e != nil {
				t.Fatal(e)
			}
			want := old
			if succeed {
				want = candidate
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("unexpected resulting config %q", got)
			}
		})
	}
}

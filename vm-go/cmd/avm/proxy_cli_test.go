//go:build darwin && arm64

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/profile"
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
	if err == nil || err.Error() != "子电脑 Agent 不可用，未更改配置" {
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
			old := []byte(`{"outbounds":[]}`)
			candidate := []byte(`{"outbounds":[{"type":"block","tag":"test"}]}`)
			root, err := applyWithFakeGateway(t, old, candidate, succeed, true)
			if succeed && err != nil {
				t.Fatal(err)
			}
			if !succeed && (err == nil || !strings.Contains(err.Error(), "已恢复并确认")) {
				t.Fatalf("expected confirmed rollback: %v", err)
			}
			got, e := os.ReadFile(filepath.Join(root, "singbox.json"))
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

func TestFirstApplyFailureRestoresBlockedState(t *testing.T) {
	for _, tc := range []struct {
		name, message, state string
		confirmed            bool
	}{
		{"confirmed", "已恢复并确认", "blocked", true},
		{"unconfirmed", "网关恢复未确认：网关没有确认阻断状态", "loaded", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := []byte(`{"outbounds":[{"type":"block","tag":"test"}]}`)
			root, err := applyWithFakeGateway(t, nil, candidate, false, tc.confirmed)
			if err == nil || !strings.Contains(err.Error(), "无法探测子电脑的出口地址") ||
				!strings.Contains(err.Error(), tc.message) {
				t.Fatalf("first apply: %v", err)
			}
			if _, err := os.Stat(filepath.Join(root, "singbox.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("candidate still present: %v", err)
			}
			status, err := profile.ReadStatus(root)
			if err != nil || status.State != tc.state {
				t.Fatalf("gateway status = %+v, error = %v", status, err)
			}
		})
	}
}

func applyWithFakeGateway(t *testing.T, old, candidate []byte, probeSucceeds, confirmBlocked bool) (string, error) {
	t.Helper()
	root, err := os.MkdirTemp(".", ".proxy-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	active := filepath.Join(root, "singbox.json")
	if old != nil {
		if err := os.WriteFile(active, old, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cand := filepath.Join(root, "candidate.json")
	if err := os.WriteFile(cand, candidate, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "avm-gateway"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	sock, err := net.Listen("unix", filepath.Join(root, "exec.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sock.Close() })

	status := profile.Status{State: "blocked", Instance: "test", Revision: 1}
	update := func() error {
		data, err := os.ReadFile(active)
		switch {
		case err == nil:
			status.State, status.AppliedHash = "loaded", profile.Hash(data)
		case !errors.Is(err, os.ErrNotExist):
			return err
		case confirmBlocked:
			status.State, status.AppliedHash = "blocked", ""
		}
		status.Updated = time.Now().Unix()
		body, err := json.Marshal(status)
		if err != nil {
			return err
		}
		// 原子写入，避免命令读到半份状态。
		next := filepath.Join(root, "gateway-status.next")
		if err := os.WriteFile(next, body, 0600); err != nil {
			return err
		}
		return os.Rename(next, filepath.Join(root, "gateway-status.json"))
	}
	if err := update(); err != nil {
		t.Fatal(err)
	}
	done, stopped := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(done); <-stopped })
	go func() {
		defer close(stopped)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if err := update(); err != nil {
					t.Error(err)
					return
				}
			}
		}
	}()
	go func() {
		for {
			conn, err := sock.Accept()
			if err != nil {
				return
			}
			func() {
				defer conn.Close()
				var request guest.Request
				if err := json.NewDecoder(conn).Decode(&request); err != nil || len(request.Argv) == 0 {
					return
				}
				status, output := byte(0), ""
				if request.Argv[0] == "/usr/bin/curl" {
					if probeSucceeds {
						output = "ip=192.0.2.1\nloc=BE\n"
					} else {
						status = 28
					}
				}
				frame := binary.BigEndian.AppendUint32([]byte{'o'}, uint32(len(output)))
				frame = append(append(frame, output...), 'x', 0, 0, 0, 4, 0, 0, 0, status)
				_, _ = conn.Write(frame)
			}()
		}
	}()
	return root, proxyCommand(root, root, []string{"apply", cand})
}

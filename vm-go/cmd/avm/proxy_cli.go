//go:build darwin && arm64

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/profile"
	"local.avm/vm/internal/proxylock"
)

func writeProxyFile(root string, data []byte) error {
	f, err := os.CreateTemp(root, ".proxy-cli-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(root, "singbox.json"))
}
func guestExec(root string, args ...string) (guest.Reply, error) {
	return guest.Exec(root, 18*time.Second, args...)
}
func awaitApplied(root, hash string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		s, err := profile.ReadStatus(root)
		if err == nil && s.State == "loaded" && s.AppliedHash == hash {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("网关没有确认应用该配置")
}
func rollbackProxy(root string, original []byte, existed bool, candidateHash string) error {
	path := filepath.Join(root, "singbox.json")
	now, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("无法核对当前配置: %w", err)
	}
	if profile.Hash(now) != candidateHash {
		return errors.New("配置被其他操作修改，未覆盖其内容")
	}
	if existed {
		return writeProxyFile(root, original)
	}
	return os.Remove(path)
}

func parseExitTrace(data []byte) (string, string, error) {
	var ip, loc string
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "ip":
			ip = v
		case "loc":
			loc = v
		}
	}
	address, err := netip.ParseAddr(ip)
	if err != nil || len(loc) != 2 || loc[0] < 'A' || loc[0] > 'Z' || loc[1] < 'A' || loc[1] > 'Z' {
		return "", "", errors.New("出口探测结果无效")
	}
	return address.String(), loc, nil
}

func awaitRollback(root string, original []byte, existed bool) error {
	if !existed {
		var err error
		original, err = os.ReadFile(filepath.Join(root, "gateway.json"))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if os.IsNotExist(err) {
			deadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(deadline) {
				s, e := profile.ReadStatus(root)
				if e == nil && s.State == "blocked" {
					return nil
				}
				time.Sleep(250 * time.Millisecond)
			}
			return errors.New("网关没有确认阻断状态")
		}
	}
	return awaitApplied(root, profile.Hash(original), 20*time.Second)
}

func proxyCommand(root, binaries string, args []string) error {
	if len(args) == 1 && args[0] == "status" {
		s, err := profile.ReadStatus(root)
		if err != nil {
			return err
		}
		data, err := profile.ReadConfig(filepath.Join(root, "singbox.json"))
		matches := err == nil && profile.Hash(data) == s.AppliedHash && s.AppliedHash != ""
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"gateway_state": s.State, "saved_config_applied": matches, "reason": s.Reason, "updated": s.Updated})
	}
	if len(args) != 2 || (args[0] != "check" && args[0] != "apply") {
		return errors.New("用法: avm network proxy status | check <config.json> | apply <config.json>")
	}
	data, err := os.ReadFile(args[1])
	if err != nil {
		return err
	}
	if len(data) > 1<<20 {
		return errors.New("配置超过 1 MiB")
	}
	tmp, err := os.CreateTemp(root, ".proxy-candidate-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err = exec.CommandContext(ctx, filepath.Join(binaries, "avm-gateway"), "check", tmp.Name()).Run(); err != nil {
		return errors.New("代理配置校验失败")
	}
	if args[0] == "check" {
		fmt.Println("配置可加载；实际连通性尚未验证")
		return nil
	}
	lock, err := proxylock.Acquire(root)
	if err != nil {
		return err
	}
	defer lock.Close()
	reply, err := guestExec(root, "/usr/bin/true")
	if err != nil || reply.Status != 0 {
		return errors.New("来宾 Agent 不可用，未更改配置")
	}
	if _, err = profile.ReadStatus(root); err != nil {
		return errors.New("网关状态不可用，未更改配置")
	}
	path := filepath.Join(root, "singbox.json")
	original, readErr := os.ReadFile(path)
	existed := readErr == nil
	if readErr != nil && !os.IsNotExist(readErr) {
		return readErr
	}
	changed := !existed || !bytes.Equal(original, data)
	if changed {
		if err = writeProxyFile(root, data); err != nil {
			return err
		}
	}
	hash := profile.Hash(data)
	err = awaitApplied(root, hash, 20*time.Second)
	var applied profile.Status
	if err == nil {
		applied, err = profile.ReadStatus(root)
	}
	var ip, loc string
	if err == nil {
		var trace guest.Reply
		trace, err = guestExec(root, "/usr/bin/curl", "-fsS", "--max-time", "12", "https://www.cloudflare.com/cdn-cgi/trace")
		if err == nil && trace.Status != 0 {
			err = errors.New("来宾出口探测失败")
		}
		if err == nil {
			ip, loc, err = parseExitTrace(trace.Output)
		}
		if err == nil {
			current, readErr := os.ReadFile(path)
			s, statusErr := profile.ReadStatus(root)
			if readErr != nil || statusErr != nil || profile.Hash(current) != hash || s.AppliedHash != hash || s.State != "loaded" || s.Instance != applied.Instance || s.Revision != applied.Revision {
				err = errors.New("验证期间配置已变化")
			}
		}
	}
	if err != nil {
		if !changed {
			return fmt.Errorf("配置未变，验证失败：%v", err)
		}
		rollbackErr := rollbackProxy(root, original, existed, hash)
		if rollbackErr != nil {
			return fmt.Errorf("应用失败：%v；自动恢复失败：%v", err, rollbackErr)
		}
		if rollbackErr = awaitRollback(root, original, existed); rollbackErr != nil {
			return fmt.Errorf("应用失败：%v；已恢复配置文件，但网关恢复未确认：%v", err, rollbackErr)
		}
		return fmt.Errorf("应用失败：%v；已恢复并确认原有配置", err)
	}
	fmt.Printf("配置已生效，来宾出口 %s，地区 %s\n", ip, loc)
	return nil
}

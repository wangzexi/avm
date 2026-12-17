//go:build darwin && arm64

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	vz "github.com/Code-Hex/vz/v4"
)

const (
	grantMarker       = "grant-pending"
	grantRestarted    = "restarted"
	grantScreenRepair = "screen-repair"
	tccRecord         = "Library/Application Support/com.apple.TCC/TCC.db"
	tccAllowed        = 2
	tccNoObject       = "UNUSED"
)

// 共享目录是挂在子电脑受保护目录上的网络卷。
var grantedServices = []string{
	"kTCCServiceSystemPolicyNetworkVolumes",
	"kTCCServiceSystemPolicyDesktopFolder",
	"kTCCServiceSystemPolicyDocumentsFolder",
	"kTCCServiceSystemPolicyDownloadsFolder",
}

var errNoPermissionRecord = errors.New("子电脑的 TCC.db 尚不存在")

var errUnknownPendingGrant = errors.New("待授权标记内容无法识别")

func readPendingGrant(marker string) (string, error) {
	state, err := os.ReadFile(marker)
	if err != nil {
		return "", err
	}
	switch pending := string(state); pending {
	case "", grantRestarted, grantScreenRepair:
		return pending, nil
	default:
		return "", errUnknownPendingGrant
	}
}

func queueScreenSharingRepair(root string) error {
	// 共享锁阻止启动读走标记，也让 avm stop 仍能识别子电脑已关机。
	lock, err := os.OpenFile(filepath.Join(root, "guest.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errors.New("请先关闭子电脑，再登记屏幕共享授权修复")
		}
		return fmt.Errorf("获取子电脑磁盘锁：%w", err)
	}
	bundle := filepath.Join(root, "Guest.vm")
	info, err := os.Lstat(bundle)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("还没有子电脑")
	case err != nil:
		return err
	case !info.IsDir():
		return errors.New("子电脑目录无效")
	}
	marker := filepath.Join(bundle, grantMarker)
	// 首次配置的标记已包含屏幕共享授权，也负责首次登录后的自动重启。
	_, err = readPendingGrant(marker)
	if err == nil {
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// 并发登记也只会发布完整的修复标记。
	file, err := os.CreateTemp(bundle, ".grant-pending-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(grantScreenRepair)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), marker)
}

func markGrantRestarted(bundle string) error {
	return os.WriteFile(filepath.Join(bundle, grantMarker), []byte(grantRestarted), 0600)
}

func applyPendingGrant(bundle string, grant func(bundle string, screenOnly bool) error, log io.Writer) bool {
	marker := filepath.Join(bundle, grantMarker)
	pending, err := readPendingGrant(marker)
	switch {
	case errors.Is(err, errUnknownPendingGrant):
		fmt.Fprintln(log, "avm-vm-go:", err)
		return false
	case errors.Is(err, os.ErrNotExist):
		return false
	case err != nil:
		fmt.Fprintf(log, "avm-vm-go: 读取待授权标记失败：%v\n", err)
		return false
	}
	screenOnly := pending == grantScreenRepair
	err = grant(bundle, screenOnly)
	if err != nil {
		// 首次登录前权限库可能还没有生成，只在首次配置时自动重启一次。
		if errors.Is(err, errNoPermissionRecord) && pending == "" {
			fmt.Fprintf(log, "avm-vm-go: 首次登录后将重试子电脑授权写入：%v\n", err)
			return true
		}
		fmt.Fprintf(log, "avm-vm-go: 离线写入子电脑授权失败：%v\n", err)
	} else if screenOnly {
		fmt.Fprintln(log, "avm-vm-go: 屏幕共享授权已离线写入并核对")
	}
	if err := os.Remove(marker); err != nil {
		fmt.Fprintf(log, "avm-vm-go: 清除待授权标记失败：%v\n", err)
	}
	return false
}

func grantAccess(bundle string, screenOnly bool) error {
	var user string
	var accountErr error
	if !screenOnly {
		if who := loadAccount(bundle); who != nil {
			user = who.User
		} else {
			accountErr = errors.New("写入共享目录授权需要子电脑的账号记录")
		}
	}
	disk := filepath.Join(bundle, "disk.img")
	var err error
	// 上一轮进程退出后，系统可能还没有释放磁盘。
	for attempt := 0; attempt < 20; attempt++ {
		mounted := false
		err = withWritableDataVolume(disk, func(volume string) error {
			mounted = true
			return writeGrants(volume, user)
		})
		if mounted || err == nil {
			break
		}
		if attempt < 19 {
			time.Sleep(500 * time.Millisecond)
		}
	}
	return errors.Join(accountErr, err)
}

// 命令行启用屏幕共享时没有授权弹窗。录屏用于传送画面，PostEvent 用于模拟键鼠输入。
var screenSharingGrants = []tccEntry{
	{"kTCCServiceScreenCapture", "com.apple.screensharing.agent", 0},
	{"kTCCServiceScreenCapture", "com.apple.screensharing.daemon", 0},
	{"kTCCServicePostEvent", "com.apple.screensharing.agent", 0},
	{"kTCCServicePostEvent", "com.apple.screensharing.daemon", 0},
}

func writeGrants(volume, user string) error {
	volume, err := filepath.EvalSymlinks(volume)
	if err != nil {
		return err
	}
	screenErr := writeScreenSharingGrants(filepath.Join(volume, tccRecord))
	if user == "" {
		return screenErr
	}
	// 共享目录的 Agent 以路径识别，终端以 bundle ID 识别。
	agent := "/Users/" + user + "/Library/Application Support/avm/avm-agent"
	var shares []tccEntry
	for _, service := range grantedServices {
		shares = append(shares, tccEntry{service, agent, 1}, tccEntry{service, "com.apple.Terminal", 0})
	}
	shareErr := writeTCC(filepath.Join(volume, "Users", user, tccRecord), shares)
	if shareErr != nil {
		shareErr = fmt.Errorf("共享目录授权：%w", shareErr)
	}
	return errors.Join(screenErr, shareErr)
}

type tccEntry struct {
	service, client string
	clientType      int
}

func sqlQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func (e tccEntry) sqlIdentity() string {
	return fmt.Sprintf("%s, %s, %d, %s", sqlQuote(e.service), sqlQuote(e.client), e.clientType, sqlQuote(tccNoObject))
}

func writeScreenSharingGrants(record string) error {
	if err := writeTCC(record, screenSharingGrants); err != nil {
		return fmt.Errorf("屏幕共享授权：%w", err)
	}
	details, err := readScreenSharingGrants(record)
	if err != nil {
		return fmt.Errorf("复查屏幕共享授权：%w", err)
	}
	if details != "" {
		return fmt.Errorf("复查屏幕共享授权仍有缺失或未允许：%s", details)
	}
	return nil
}

func writeTCC(record string, entries []tccEntry) error {
	if err := checkTCCPath(record); err != nil {
		return err
	}
	var rows []string
	for _, e := range entries {
		rows = append(rows, fmt.Sprintf("(%s, %d, 4, 1, 0)", e.sqlIdentity(), tccAllowed))
	}
	sql := "INSERT OR REPLACE INTO access (service, client, client_type, indirect_object_identifier, auth_value, auth_reason, auth_version, flags) VALUES " + strings.Join(rows, ", ") + ";"
	if out, err := exec.Command("/usr/bin/sqlite3", "-batch", "-bail", "-init", "/dev/null", record, sql).CombinedOutput(); err != nil {
		return fmt.Errorf("写入 TCC.db：%w：%s", err, bytes.TrimSpace(out))
	}
	return nil
}

func checkTCCPath(record string) error {
	real, err := filepath.EvalSymlinks(record)
	if errors.Is(err, os.ErrNotExist) {
		return errNoPermissionRecord
	} else if err != nil {
		return err
	}
	// 挂载后磁盘内的符号链接可能指向主电脑文件。
	if real != record {
		return errors.New("TCC.db 路径含有符号链接")
	}
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		info, err := os.Lstat(record + suffix)
		switch {
		case err == nil && !info.Mode().IsRegular():
			return fmt.Errorf("TCC.db%s 不是普通文件", suffix)
		case err != nil && !errors.Is(err, os.ErrNotExist):
			return err
		}
	}
	return nil
}

func readScreenSharingGrants(record string) (string, error) {
	if err := checkTCCPath(record); err != nil {
		return "", err
	}
	args := screenSharingCheckArgs(record)
	out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("读取 TCC.db：%w：%s", err, bytes.TrimSpace(out))
	}
	return strings.TrimSpace(string(out)), nil
}

func screenSharingCheckArgs(record string) []string {
	var rows []string
	for _, e := range screenSharingGrants {
		rows = append(rows, "("+e.sqlIdentity()+")")
	}
	query := fmt.Sprintf(`WITH required(service, client, client_type, indirect_object_identifier) AS (VALUES %s)
SELECT required.service || ' / ' || required.client ||
       CASE WHEN access.service IS NULL THEN ' 缺失' ELSE ' 未允许' END
FROM required LEFT JOIN access USING (service, client, client_type, indirect_object_identifier)
WHERE access.auth_value IS NULL OR access.auth_value != %d;`, strings.Join(rows, ", "), tccAllowed)
	return []string{"/usr/bin/sqlite3", "-batch", "-bail", "-init", "/dev/null", "-readonly", "-list", "-cmd", ".timeout 2000", record, query}
}

type offlineScreenSharingCheck struct {
	details string
	err     error
}

func checkScreenSharingBeforeBoot(bundle string) (result offlineScreenSharingCheck) {
	result.err = withReadOnlyDataVolume(filepath.Join(bundle, "disk.img"), func(volume string) error {
		volume, err := filepath.EvalSymlinks(volume)
		if err != nil {
			return err
		}
		result.details, err = readScreenSharingGrants(filepath.Join(volume, tccRecord))
		return err
	})
	return result
}

const screenSharingRepairHint = "关机后运行 avm advanced repair-screen-sharing，再启动子电脑。"

func (result offlineScreenSharingCheck) report(log io.Writer) {
	switch {
	case result.err != nil:
		fmt.Fprintf(log, "avm-vm-go: 开机前无法核对屏幕共享授权：%v\n", result.err)
	case result.details != "":
		fmt.Fprintf(log, "avm-vm-go: 开机前磁盘记录显示屏幕共享缺少授权，经远程连上会黑屏或无法操作键鼠：%s。%s\n", strings.ReplaceAll(result.details, "\n", "；"), screenSharingRepairHint)
	default:
		fmt.Fprintln(log, "avm-vm-go: 开机前磁盘中的四条屏幕共享授权齐全")
	}
}

func checkScreenSharingAfterLogin(ctx context.Context, run func([]string, time.Duration) (int, []byte, error), offline offlineScreenSharingCheck, log io.Writer) {
	wait, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	for wait.Err() == nil {
		status, out, err := run([]string{"/usr/bin/sw_vers", "-productVersion"}, 5*time.Second)
		if wait.Err() != nil {
			break
		}
		if err == nil {
			version := strings.TrimSpace(string(out))
			if status != 0 || version == "" {
				fmt.Fprintf(log, "avm-vm-go: 无法读取子电脑 macOS 版本（退出码 %d）：%s\n", status, version)
				version = "未知"
			}
			status, out, err = run(screenSharingCheckArgs("/"+tccRecord), 5*time.Second)
			if ctx.Err() != nil {
				return
			}
			switch details := strings.TrimSpace(string(out)); {
			case err != nil:
				fmt.Fprintf(log, "avm-vm-go: macOS %s 屏幕共享授权自检无法完成：%v\n", version, err)
				offline.report(log)
			case status != 0:
				fmt.Fprintf(log, "avm-vm-go: macOS %s 屏幕共享授权自检无法读取系统 TCC.db（退出码 %d）：%s\n", version, status, details)
				offline.report(log)
			case details != "":
				fmt.Fprintf(log, "avm-vm-go: macOS %s 屏幕共享缺少授权，经远程连上会黑屏或无法操作键鼠：%s。%s\n", version, strings.ReplaceAll(details, "\n", "；"), screenSharingRepairHint)
			default:
				fmt.Fprintf(log, "avm-vm-go: macOS %s 屏幕共享授权自检通过\n", version)
			}
			return
		}
		select {
		case <-wait.Done():
		case <-time.After(3 * time.Second):
		}
	}
	if ctx.Err() == nil {
		fmt.Fprintln(log, "avm-vm-go: 屏幕共享授权自检无法完成：10 分钟内子电脑 Agent 未就绪")
		offline.report(log)
	}
}

func restartAfterFirstLogin(vm *vz.VirtualMachine, done <-chan struct{}, restart func()) {
	for {
		select {
		case <-done:
			return
		case <-time.After(3 * time.Second):
		}
		if status, _, err := guestRun(vm, []string{"/usr/bin/true"}, 10*time.Second); err == nil && status == 0 {
			break
		}
	}
	// 首次登录还需要时间写完设置。
	select {
	case <-done:
		return
	case <-time.After(20 * time.Second):
	}
	fmt.Println("avm-vm-go: restarting once to finish setting up")
	restart()
}

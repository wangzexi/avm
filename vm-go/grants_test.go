//go:build darwin && arm64

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const accessTable = `CREATE TABLE access (service TEXT NOT NULL, client TEXT NOT NULL, client_type INTEGER NOT NULL,
 auth_value INTEGER NOT NULL, auth_reason INTEGER NOT NULL, auth_version INTEGER NOT NULL, flags INTEGER,
 indirect_object_identifier TEXT NOT NULL DEFAULT 'UNUSED', PRIMARY KEY (service, client, client_type, indirect_object_identifier));`

func testTCC(t *testing.T, record, sql string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(record), 0755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/usr/bin/sqlite3", "-init", "/dev/null", record, sql).CombinedOutput()
	if err != nil {
		t.Fatalf("sqlite3: %v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestNewGuestIsAllowedToReadSharedFolders(t *testing.T) {
	volume := t.TempDir()
	if err := writeGrants(volume, "someone"); !errors.Is(err, errNoPermissionRecord) {
		t.Fatalf("before the first login: %v", err)
	}
	dir := filepath.Join(volume, "Users/someone/Library/Application Support/com.apple.TCC")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "TCC.db")
	// The agent was refused earlier, as when nobody answered the question.
	refused := accessTable + `INSERT INTO access VALUES ('kTCCServiceSystemPolicyNetworkVolumes',
		'/Users/someone/Library/Application Support/avm/avm-agent', 1, 0, 13, 1, 0, 'UNUSED');`
	if out, err := exec.Command("/usr/bin/sqlite3", record, refused).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	system := filepath.Join(volume, "Library/Application Support/com.apple.TCC")
	if err := os.MkdirAll(system, 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/sqlite3", filepath.Join(system, "TCC.db"), accessTable).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	if err := writeGrants(volume, "someone"); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/usr/bin/sqlite3", record, "SELECT count(*), sum(auth_value = 2), count(DISTINCT service), count(DISTINCT client) FROM access").Output()
	// Every service for both programs, the earlier refusal overwritten.
	if err != nil || strings.TrimSpace(string(out)) != "8|8|4|2" {
		t.Fatalf("granted:\n%s", out)
	}
}

func TestScreenSharingGrantCheckMatchesOfflineWrite(t *testing.T) {
	volume := t.TempDir()
	record := filepath.Join(volume, tccRecord)
	testTCC(t, record, accessTable+`INSERT INTO access VALUES
		('kTCCServiceScreenCapture', 'com.apple.screensharing.agent', 0, 0, 4, 1, 0, 'UNUSED'),
		('kTCCServiceScreenCapture', 'com.apple.screensharing.agent', 0, 2, 4, 1, 0, 'another-object'),
		('kTCCServicePostEvent', 'com.apple.screensharing.daemon', 1, 2, 4, 1, 0, 'UNUSED');`)
	check := func() string {
		t.Helper()
		var log bytes.Buffer
		checkScreenSharingAfterLogin(context.Background(), func(args []string, _ time.Duration) (int, []byte, error) {
			if args[0] == "/usr/bin/sw_vers" {
				return 0, []byte("26.6\n"), nil
			}
			if args[len(args)-2] != "/"+tccRecord {
				t.Fatalf("自检没有查询子电脑的系统库：%v", args)
			}
			args[len(args)-2] = record
			out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				return exit.ExitCode(), out, nil
			}
			return 0, out, err
		}, offlineScreenSharingCheck{err: errors.New("磁盘未挂载")}, &log)
		return log.String()
	}
	log := check()
	for _, want := range []string{
		"macOS 26.6 屏幕共享缺少授权，经远程连上会黑屏",
		"kTCCServiceScreenCapture / com.apple.screensharing.agent 未允许",
		"kTCCServiceScreenCapture / com.apple.screensharing.daemon 缺失",
		"kTCCServicePostEvent / com.apple.screensharing.agent 缺失",
		"kTCCServicePostEvent / com.apple.screensharing.daemon 缺失",
		"avm advanced repair-screen-sharing",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("自检日志缺少 %q：%s", want, log)
		}
	}
	if err := writeGrants(volume, ""); err != nil {
		t.Fatal(err)
	}
	if log := check(); !strings.Contains(log, "macOS 26.6 屏幕共享授权自检通过") {
		t.Fatalf("重写后自检：%s", log)
	}
	got := testTCC(t, record, `SELECT service, client, client_type, auth_value FROM access
		WHERE client_type = 0 AND indirect_object_identifier = 'UNUSED' ORDER BY service, client;`)
	want := `kTCCServicePostEvent|com.apple.screensharing.agent|0|2
kTCCServicePostEvent|com.apple.screensharing.daemon|0|2
kTCCServiceScreenCapture|com.apple.screensharing.agent|0|2
kTCCServiceScreenCapture|com.apple.screensharing.daemon|0|2`
	if got != want {
		t.Fatalf("系统库中的授权：\n%s", got)
	}
	testTCC(t, record, "ALTER TABLE access RENAME TO new_schema;")
	if log := check(); !strings.Contains(log, "macOS 26.6 屏幕共享授权自检无法读取系统 TCC.db") ||
		!strings.Contains(log, "no such table") || strings.Contains(log, "屏幕共享缺少授权") {
		t.Fatalf("无法查询时的自检日志：%s", log)
	}
}

func TestScreenSharingCheckReportsOfflineEvidenceWhenAgentReadIsDenied(t *testing.T) {
	volume, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(volume, tccRecord)
	testTCC(t, record, accessTable)
	details, err := readScreenSharingGrants(record)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	checkScreenSharingAfterLogin(context.Background(), func(args []string, _ time.Duration) (int, []byte, error) {
		if args[0] == "/usr/bin/sw_vers" {
			return 0, []byte("26.6\n"), nil
		}
		return 1, []byte("authorization denied"), nil
	}, offlineScreenSharingCheck{details: details}, &log)
	for _, want := range []string{
		"macOS 26.6 屏幕共享授权自检无法读取系统 TCC.db",
		"authorization denied",
		"开机前磁盘记录显示屏幕共享缺少授权",
		"kTCCServicePostEvent / com.apple.screensharing.daemon 缺失",
		"avm advanced repair-screen-sharing",
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("自检日志缺少 %q：%s", want, &log)
		}
	}
	if strings.Contains(log.String(), "自检通过") {
		t.Fatalf("在线读取被拒绝：%s", &log)
	}
}

func TestShareGrantFailureDoesNotSkipScreenSharing(t *testing.T) {
	volume := t.TempDir()
	system := filepath.Join(volume, tccRecord)
	testTCC(t, system, accessTable)
	testTCC(t, filepath.Join(volume, "Users", "someone", tccRecord), "CREATE TABLE changed_schema (data TEXT);")
	err := writeGrants(volume, "someone")
	if err == nil || !strings.Contains(err.Error(), "共享目录授权") || !strings.Contains(err.Error(), "no such table") {
		t.Fatalf("共享目录库写入错误：%v", err)
	}
	if got := testTCC(t, system, "SELECT count(*) FROM access WHERE auth_value = 2;"); got != "4" {
		t.Fatalf("系统库的授权数量：%s", got)
	}
}

func TestGrantNeverFollowsALinkOffTheGuestDisk(t *testing.T) {
	volume, elsewhere := t.TempDir(), filepath.Join(t.TempDir(), "host.db")
	dir := filepath.Join(volume, "Users/someone/Library/Application Support/com.apple.TCC")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/sqlite3", elsewhere, accessTable).CombinedOutput(); err != nil {
		t.Fatalf("%s", out)
	}
	if err := os.Symlink(elsewhere, filepath.Join(dir, "TCC.db")); err != nil {
		t.Fatal(err)
	}
	if writeGrants(volume, "someone") == nil {
		t.Error("wrote through a link")
	}
	if out, _ := exec.Command("/usr/bin/sqlite3", elsewhere, "SELECT count(*) FROM access").Output(); strings.TrimSpace(string(out)) != "0" {
		t.Errorf("a file outside the guest was changed: %s rows", out)
	}
}

func TestGrantRestartsOnlyOnce(t *testing.T) {
	bundle := t.TempDir()
	marker := filepath.Join(bundle, grantMarker)
	var log bytes.Buffer
	never := func(string, bool) error { return errNoPermissionRecord }
	if applyPendingGrant(bundle, never, &log) {
		t.Error("restarted a guest that needs nothing")
	}
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if !applyPendingGrant(bundle, never, &log) {
		t.Fatal("a new guest is not restarted")
	}
	if err := markGrantRestarted(bundle); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "restarted" {
		t.Fatalf("重启后的待授权标记：%q %v", got, err)
	}
	if applyPendingGrant(bundle, never, &log) {
		t.Error("would restart forever")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("would try again on every start")
	}
}

func TestScreenRepairReportsSQLiteWriteFailureWithoutRestart(t *testing.T) {
	bundle := t.TempDir()
	marker := filepath.Join(bundle, grantMarker)
	if err := os.WriteFile(marker, []byte(grantScreenRepair), 0600); err != nil {
		t.Fatal(err)
	}
	testTCC(t, filepath.Join(bundle, tccRecord), "CREATE TABLE changed_schema (data TEXT);")
	var log bytes.Buffer
	called := false
	grant := func(dir string, screenOnly bool) error {
		called = true
		if dir != bundle || !screenOnly {
			t.Fatalf("修复调用：%s, %v", dir, screenOnly)
		}
		return writeGrants(dir, "")
	}
	if applyPendingGrant(bundle, grant, &log) || !called {
		t.Fatal("屏幕共享修复应只在启动前尝试一次")
	}
	for _, want := range []string{"写入 TCC.db", "no such table", "屏幕共享授权"} {
		if !strings.Contains(log.String(), want) {
			t.Fatalf("离线写入失败日志：%s", &log)
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("待授权标记应被消费：%v", err)
	}
	if err := os.WriteFile(marker, []byte(grantScreenRepair), 0600); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	if applyPendingGrant(bundle, func(string, bool) error {
		return fmt.Errorf("屏幕共享授权：%w", errNoPermissionRecord)
	}, &log) || !strings.Contains(log.String(), errNoPermissionRecord.Error()) {
		t.Fatalf("系统库不存在时应记录错误并继续启动：%s", &log)
	}
}

func TestUnknownPendingGrantIsPreserved(t *testing.T) {
	bundle := t.TempDir()
	marker := filepath.Join(bundle, grantMarker)
	const unknown = "screen-repair\n"
	if err := os.WriteFile(marker, []byte(unknown), 0600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	if applyPendingGrant(bundle, func(string, bool) error {
		t.Fatal("未知标记不应触发授权")
		return nil
	}, &log) || !strings.Contains(log.String(), "待授权标记内容无法识别") {
		t.Fatalf("未知待授权标记的启动处理：%s", &log)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != unknown {
		t.Fatalf("未知待授权标记被改写为 %q：%v", got, err)
	}
}

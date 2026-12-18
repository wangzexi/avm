//go:build darwin && arm64

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"local.avm/vm/internal/guestssh"
	"local.avm/vm/internal/profile"
)

func fakeGuest(t *testing.T) (root string) {
	t.Helper()
	root = t.TempDir()
	bundle := filepath.Join(root, "Guest.vm")
	if err := os.Mkdir(bundle, 0700); err != nil {
		t.Fatal(err)
	}
	settings := `{"mac":"02:00:00:00:00:01","cpus":4,"memory":4294967296,"hardware":"aGFyZHdhcmU="}`
	if err := os.WriteFile(filepath.Join(bundle, "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestSettingsPagesChangeTheProfile(t *testing.T) {
	root := fakeGuest(t)
	w := &routingWindow{root: root, home: t.TempDir()}
	checkPreferenceSwitches(t, root, func(name string, on bool) error {
		_, err := w.changeSettings(`{"op":"pref","name":` + strconv.Quote(name) + `,"on":` + strconv.FormatBool(on) + `,"confirmed":true}`)
		return err
	})
	if _, err := w.changeSettings(`{"op":"pref","name":"unknown","on":true}`); err == nil || err.Error() != "设置请求无效" {
		t.Fatalf("未知偏好的设置结果：%v", err)
	}
	if got := loadPreferences(root); got != testDefaultPreferences {
		t.Fatalf("拒绝未知偏好后保存的配置：%+v", got)
	}
	if _, err := w.changeSettings(`{"op":"pref","name":"clipboard","on":false}`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.changeSettings(`{"op":"pref","name":"microphone","on":false}`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.changeSettings(`{"op":"resources","cpus":2,"memory":4}`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.changeSettings(`{"op":"resources","cpus":2,"memory":100000}`); err == nil {
		t.Error("gave the guest more memory than the Mac has")
	}
	state, err := readSettingsState(root, w.home)
	if err != nil || !state.SSHInclude || state.Clipboard || !state.Audio || state.Microphone || state.CPUs != 2 || state.Memory != 4 || !state.Guest {
		t.Fatalf("state %+v, %v", state, err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "Guest.vm", "settings.json"))
	var kept settings
	if json.Unmarshal(data, &kept) != nil || kept.MAC != "02:00:00:00:00:01" || string(kept.Hardware) != "hardware" {
		t.Fatalf("settings lost: %s", data)
	}
}

func TestSettingsRequireSSHIncludeConfirmation(t *testing.T) {
	w := routingWindow{root: fakeGuest(t), home: t.TempDir()}
	config := filepath.Join(w.home, ".ssh", "config")
	for _, initiallyOn := range []bool{true, false} {
		if err := profile.SaveSettings(w.root, map[string]bool{"hostControl": initiallyOn}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.changeSettings(`{"op":"pref","name":"hostControl","on":true}`); err == nil {
			t.Fatal("未确认便开启了 SSH 配置")
		}
		state, err := readSettingsState(w.root, w.home)
		if err != nil || state.HostControl != initiallyOn || state.SSHInclude {
			t.Fatalf("未确认时的 SSH 状态：%+v，%v", state, err)
		}
	}
	if _, err := os.Stat(filepath.Join(w.home, ".ssh")); !os.IsNotExist(err) {
		t.Fatalf("未确认便创建了 SSH 目录：%v", err)
	}
	if err := os.Mkdir(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	const original = "Host example.invalid\n  User example\n"
	if err := os.WriteFile(config, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	include, err := guestssh.Include(w.root)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		request string
		on      bool
		content string
	}{
		{`{"op":"pref","name":"hostControl","on":true,"confirmed":true}`, true, include + "\n" + original},
		{`{"op":"pref","name":"hostControl","on":false}`, false, original},
	} {
		if _, err := w.changeSettings(step.request); err != nil {
			t.Fatal(err)
		}
		state, err := readSettingsState(w.root, w.home)
		if err != nil || state.HostControl != step.on || state.SSHInclude != step.on {
			t.Fatalf("确认后的 SSH 状态：%+v，%v", state, err)
		}
		if got, err := os.ReadFile(config); err != nil || string(got) != step.content {
			t.Fatalf("SSH 配置：%q，%v", got, err)
		}
	}
}

func TestTailnetSettingsReplyListsRemoteServices(t *testing.T) {
	w := routingWindow{root: t.TempDir()}
	var reply map[string]any
	listen(func(payload map[string]any) { reply = payload })
	t.Cleanup(func() { listen(nil) })
	const settingsAction = 29
	for _, tc := range []struct{ request, state string }{
		{`{"op":"get-tailnet"}`, "disabled"},
		{`{"op":"tailnet","name":"join","on":true}`, "waiting_vm"},
	} {
		if err := w.handle(settingsAction, tc.request); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		type service struct {
			Name string `json:"name"`
			Port int    `json:"port"`
		}
		var page struct {
			Action  int `json:"action"`
			Tailnet struct {
				State          string    `json:"state"`
				RemoteServices []service `json:"remoteServices"`
			} `json:"tailnet"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			t.Fatal(err)
		}
		want := []service{{"远程登录（SSH）", 22}, {"屏幕共享", 5900}}
		if page.Action != settingsAction || page.Tailnet.State != tc.state || !slices.Equal(page.Tailnet.RemoteServices, want) {
			t.Fatalf("%s 的设置页消息：%s", tc.request, data)
		}
	}
}

var testDefaultPreferences = preferences{Clipboard: true, Audio: true, Microphone: true, HostControl: true}

func checkPreferenceSwitches(t *testing.T, root string, change func(string, bool) error) {
	t.Helper()
	want := testDefaultPreferences
	if got := loadPreferences(root); got != want {
		t.Fatalf("偏好默认值：得到 %+v，期望 %+v", got, want)
	}
	for _, pref := range []struct {
		name string
		want *bool
	}{
		{"clipboard", &want.Clipboard}, {"audio", &want.Audio}, {"microphone", &want.Microphone},
		{"hostControl", &want.HostControl}, {"guestShell", &want.GuestShell}, {"guestScreen", &want.GuestScreen},
	} {
		for _, on := range []bool{!*pref.want, *pref.want} {
			if err := change(pref.name, on); err != nil {
				t.Fatalf("写入 %s=%t：%v", pref.name, on, err)
			}
			*pref.want = on
			if got := loadPreferences(root); got != want {
				t.Fatalf("写入 %s=%t：得到 %+v，期望 %+v", pref.name, on, got, want)
			}
		}
	}
}

func TestHostScreenPreferenceIsIndependent(t *testing.T) {
	root := fakeGuest(t)
	w := &routingWindow{root: root, home: t.TempDir()}
	if err := profile.SaveSettings(root, preferences{GuestShell: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.changeSettings(`{"op":"pref","name":"hostScreen","on":true}`); err == nil || loadPreferences(root).HostScreen {
		t.Fatal("未确认就打开了屏幕开关")
	}
	for _, on := range []bool{true, false} {
		request := `{"op":"pref","name":"hostScreen","on":` + strconv.FormatBool(on) + `,"confirmed":` + strconv.FormatBool(on) + `}`
		if _, err := w.changeSettings(request); err != nil {
			t.Fatal(err)
		}
		got := loadPreferences(root)
		if got.HostControl || got.HostScreen != on || !got.GuestShell || got.GuestScreen {
			t.Fatalf("修改屏幕开关后的三个开关：%+v", got)
		}
		state, err := readSettingsState(root, w.home)
		if err != nil || state.HostScreen != on {
			t.Fatalf("设置页的屏幕开关：%t %v", state.HostScreen, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "config.json"), []byte(`{"hostScreen":true,"guestControl":42}`), 0600); err != nil {
		t.Fatal(err)
	}
	if loadPreferences(root).HostScreen {
		t.Fatal("无效配置启用了屏幕开关")
	}
}

func TestGuestControlSettingsConfirmAndGatePermissionRequests(t *testing.T) {
	w := &routingWindow{root: t.TempDir(), home: t.TempDir()}
	originalQuery, originalRequest := hostPermissions, requestPermission
	t.Cleanup(func() { hostPermissions, requestPermission = originalQuery, originalRequest })
	var queries int
	hostPermissions = func() permissions { queries++; return permissions{Screen: true} }
	var prompts []string
	requestPermission = func(name string) error { prompts = append(prompts, name); return nil }
	change := func(op, name string, on, confirmed bool) error {
		return w.applySettings(settingsRequest{Op: op, Name: name, On: on, Confirmed: confirmed})
	}
	for _, name := range []string{"guestShell", "guestScreen"} {
		if err := change("pref", name, true, false); err == nil {
			t.Fatalf("%s 未经确认即开启", name)
		}
	}
	if err := change("pref", "guestShell", true, true); err != nil {
		t.Fatal(err)
	}
	state, err := readSettingsState(w.root, w.home)
	if err != nil || !state.GuestShell || state.GuestScreen || state.Permissions != nil || queries != 0 {
		t.Fatalf("只开启运行命令时的设置：%+v，查询 %d 次，%v", state, queries, err)
	}
	for _, name := range []string{"screen", "input"} {
		if err := change("permission", name, false, false); err == nil {
			t.Fatalf("屏幕开关关闭时允许请求 %s", name)
		}
	}
	if len(prompts) != 0 {
		t.Fatalf("运行命令触发了系统授权：%v", prompts)
	}
	if err := change("pref", "guestScreen", true, true); err != nil {
		t.Fatal(err)
	}
	if err := change("pref", "guestShell", false, false); err != nil {
		t.Fatal(err)
	}
	state, err = readSettingsState(w.root, w.home)
	if err != nil || state.GuestShell || !state.GuestScreen || state.Permissions == nil ||
		*state.Permissions != (permissions{Screen: true}) || queries != 1 {
		t.Fatalf("只开启屏幕时的设置：%+v，查询 %d 次，%v", state, queries, err)
	}
	for _, name := range []string{"screen", "input"} {
		if err := change("permission", name, false, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := change("pref", "guestScreen", false, false); err != nil {
		t.Fatal(err)
	}
	if err := change("permission", "screen", false, false); err == nil || !slices.Equal(prompts, []string{"screen", "input"}) {
		t.Fatalf("屏幕权限请求：%v，%v", prompts, err)
	}
}

func TestControlGuidesUseTheProfileAliasAndSeparateDirections(t *testing.T) {
	w := &routingWindow{root: t.TempDir(), home: t.TempDir()}
	alias := guestssh.Alias(w.root, w.home)
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"hostControl", []string{"SSH", "ssh " + alias, "scp " + alias + ":~/example.txt ."}},
		{"hostScreen", []string{"您在主电脑", "avm screen list", "avm screen shot", "avm screen click 100 200", `avm screen type "hello"`, "avm screen key return", "最近一次 shot 的像素"}},
		{"guestShell", []string{"您在子电脑", `avm host "sw_vers"`}},
		{"guestScreen", []string{"您在子电脑", "avm host screen list", "avm host screen shot", "avm host screen click", "avm host screen type", "avm host screen key", "最近一次 shot 的像素"}},
	} {
		guide, err := w.controlGuide(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range tc.want {
			if !strings.Contains(guide, text) {
				t.Errorf("%s 的说明缺少 %q：%s", tc.name, text, guide)
			}
		}
		if tc.name == "guestShell" && strings.Contains(guide, "avm host screen") {
			t.Errorf("运行命令的说明包含屏幕命令：%s", guide)
		}
	}
	if _, err := w.controlGuide("unknown"); err == nil {
		t.Fatal("接受了未知的复制说明")
	}
}

func TestRecommendationLeavesRoomForTheMac(t *testing.T) {
	for _, c := range []struct{ cores, memory, cpus, size int }{
		{2, 6, 2, 4}, {3, 10, 3, 6}, {8, 8, 4, 4}, {8, 11, 4, 7},
		{8, 12, 4, 8}, {8, 16, 4, 8}, {10, 24, 4, 8}, {12, 64, 4, 8},
	} {
		if cpus, size := recommend(c.cores, c.memory); cpus != c.cpus || size != c.size {
			t.Errorf("%d cores %d GiB: got %d and %d", c.cores, c.memory, cpus, size)
		}
	}
}

func TestGuestIsDeletedOnlyWhenAsked(t *testing.T) {
	root := fakeGuest(t)
	bundle := filepath.Join(root, "Guest.vm")
	if err := removeDeletedGuest(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bundle); err != nil {
		t.Fatal("deleted without being asked:", err)
	}
	if (&routingWindow{root: root}).deleteGuest() == nil {
		t.Error("deleted from a window no VM opened")
	}
	for _, name := range []string{deleteMarker, "singbox.json"} {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := removeDeletedGuest(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bundle); !os.IsNotExist(err) {
		t.Error("guest still there:", err)
	}
	if _, err := os.Stat(filepath.Join(root, "singbox.json")); err != nil {
		t.Error("network settings removed:", err)
	}
}

func TestSettingsShowAndOpenOnlyTheirOwnFolders(t *testing.T) {
	original := revealFolder
	defer func() { revealFolder = original }()
	var opened []string
	revealFolder = func(path string) error { opened = append(opened, path); return nil }
	w := &routingWindow{root: "/h/.avm", home: "/h"}
	for _, request := range []string{`{"op":"reveal","name":"data"}`, `{"op":"reveal","name":"images"}`} {
		if _, err := w.changeSettings(request); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.changeSettings(`{"op":"reveal","name":"/etc","path":"/etc"}`); err == nil {
		t.Error("a path from the page was accepted")
	}
	if want := []string{"/h/.avm", "/h/Downloads"}; !slices.Equal(opened, want) {
		t.Errorf("opened %q", opened)
	}
	if got := tilde(w.home, w.root); got != "~/.avm" {
		t.Errorf("shown as %q", got)
	}
}

func TestDiskTargetSavesForNextBoot(t *testing.T) {
	root := fakeGuest(t)
	bundle := filepath.Join(root, "Guest.vm")
	image := filepath.Join(bundle, "disk.img")
	if err := os.WriteFile(image, []byte("synthetic image"), 0600); err != nil {
		t.Fatal(err)
	}
	w := &routingWindow{root: root, home: root}
	if _, err := w.changeSettings(`{"op":"disk","disk":8}`); err == nil {
		t.Fatal("accepted less than 8 GiB of growth")
	}
	if _, err := w.changeSettings(`{"op":"disk","disk":9}`); err != nil {
		t.Fatal(err)
	}
	if err := setResources(bundle, 2, 4); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := runCLI(options{root: root}, []string{"advanced", "disk", "10"}, &out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(bundle, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved settings
	if err := json.Unmarshal(data, &saved); err != nil || saved.DiskTargetGiB != 10 || saved.CPUs != 2 || saved.Memory != 4*gib {
		t.Fatalf("settings = %s, %v", data, err)
	}
	if data, err := os.ReadFile(image); err != nil || string(data) != "synthetic image" {
		t.Fatalf("settings changed disk image: %q, %v", data, err)
	}

	// Until the next start the growth can be withdrawn.
	if err := os.Truncate(image, 2*gib); err != nil {
		t.Fatal(err)
	}
	for _, request := range []string{`{"op":"disk","disk":20}`, `{"op":"disk","disk":2}`} {
		if _, err := w.changeSettings(request); err != nil {
			t.Fatal(err)
		}
	}
	saved = settings{}
	if data, err = os.ReadFile(filepath.Join(bundle, "settings.json")); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &saved); err != nil || saved.DiskTargetGiB != 0 {
		t.Fatalf("withdrawn growth: %s, %v", data, err)
	}
}

func TestDiskGrowthFailureLeavesOriginalAndReportsReason(t *testing.T) {
	bundle := filepath.Join(fakeGuest(t), "Guest.vm")
	image := filepath.Join(bundle, "disk.img")
	const contents = "invalid GPT"
	if err := os.WriteFile(image, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	applyDiskTarget(bundle, 9)
	data, err := os.ReadFile(image)
	if err != nil || string(data) != contents {
		t.Fatalf("original disk: %q, %v", data, err)
	}
	message, err := os.ReadFile(filepath.Join(bundle, diskGrowErrorFile))
	if err != nil || !strings.Contains(string(message), "GPT") {
		t.Fatalf("disk growth failure: %q, %v", message, err)
	}
}

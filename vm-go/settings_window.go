//go:build darwin && arm64

package main

/*
#include "desktop.h"
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"local.avm/vm/internal/diskgrow"
	"local.avm/vm/internal/guest"
	"local.avm/vm/internal/guestssh"
	"local.avm/vm/internal/profile"
	"local.avm/vm/internal/share"
	"local.avm/vm/internal/update"
)

// settingsState is what the pages outside networking show. Sizes are in GiB.
// bootedWith is what the running guest was started with, so that the pages can
// mark the settings that are still waiting for a restart.
type bootedWith struct {
	CPUs       int  `json:"cpus"`
	Memory     int  `json:"memory"`
	Audio      bool `json:"audio"`
	Microphone bool `json:"microphone"`
}

const bootedFile = "booted.json"

type settingsState struct {
	Booted        *bootedWith  `json:"booted,omitempty"`
	Folders       []menuFolder `json:"folders"`
	Clipboard     bool         `json:"clipboard"`
	Audio         bool         `json:"audio"`
	Microphone    bool         `json:"microphone"`
	HostControl   bool         `json:"hostControl"`
	SSHInclude    bool         `json:"sshInclude"`
	HostScreen    bool         `json:"hostScreen"`
	GuestShell    bool         `json:"guestShell"`
	GuestScreen   bool         `json:"guestScreen"`
	Permissions   *permissions `json:"permissions"`
	CPUs          int          `json:"cpus"`
	Memory        int          `json:"memory"`
	Disk          int          `json:"disk"`
	DiskTarget    int          `json:"diskTarget"`
	MinDisk       int          `json:"minDisk"`
	MaxDisk       int          `json:"maxDisk"`
	DiskGrowError string       `json:"diskGrowError"`
	MinCPUs       int          `json:"minCpus"`
	MaxCPUs       int          `json:"maxCpus"`
	MinMemory     int          `json:"minMemory"`
	MaxMemory     int          `json:"maxMemory"`
	Version       string       `json:"version"`
	// Updatable is false for a build that was not published as a release.
	Updatable bool `json:"updatable"`
	// Pending is a newer version already installed that starts with the next launch.
	Pending string `json:"pending"`
	// Guest is false for a profile with nothing installed.
	Guest bool `json:"guest"`
	// DataDir holds the guest and the settings, ImageDir the macOS installer.
	DataDir  string `json:"dataDir"`
	ImageDir string `json:"imageDir"`
}

// revealFolder shows a folder in Finder. Tests replace it.
var revealFolder = func(path string) error { return exec.Command("/usr/bin/open", path).Run() }

// tilde writes a path the way people know it.
func tilde(home, path string) string {
	if rest, ok := strings.CutPrefix(path, home+"/"); ok {
		return "~/" + rest
	}
	return path
}

func readSettingsState(root, home string) (settingsState, error) {
	p := loadPreferences(root)
	state := settingsState{
		DataDir: tilde(home, root), ImageDir: tilde(home, filepath.Join(home, "Downloads")),
		Clipboard: p.Clipboard, Audio: p.Audio, Microphone: p.Microphone,
		HostControl: guestssh.Enabled(root), SSHInclude: guestssh.HasInclude(home, root), HostScreen: p.HostScreen,
		GuestShell: p.GuestShell, GuestScreen: p.GuestScreen,
		Version: update.Version(), MinCPUs: smallestGuestCPUs, MinMemory: smallestGuestMemory,
	}
	if p.GuestScreen {
		granted := hostPermissions()
		state.Permissions = &granted
	}
	cores, memory, err := hostSize()
	if err != nil {
		return state, err
	}
	_, state.Updatable = update.Release()
	state.Pending = pendingVersion()
	state.MaxCPUs, state.MaxMemory = cores, largestGuestMemory(memory)
	if state.Folders, err = listShares(root, home); err != nil {
		return state, err
	}
	bundle := filepath.Join(root, "Guest.vm")
	data, err := os.ReadFile(filepath.Join(bundle, "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	} else if err != nil {
		return state, err
	}
	var s settings
	if err := json.Unmarshal(data, &s); err != nil {
		return state, err
	}
	state.Guest, state.CPUs, state.Memory = true, int(s.CPUs), int(s.Memory/gib)
	var booted bootedWith
	if data, err := os.ReadFile(filepath.Join(bundle, bootedFile)); err == nil && json.Unmarshal(data, &booted) == nil {
		state.Booted = &booted
	}
	if disk, err := os.Stat(filepath.Join(bundle, "disk.img")); err == nil {
		state.Disk = int(disk.Size() / gib)
		state.MinDisk, state.MaxDisk = diskgrow.MinimumTarget(disk.Size()), diskgrow.MaxGiB
		state.DiskTarget = state.Disk
		if s.DiskTargetGiB > state.Disk {
			state.DiskTarget = s.DiskTargetGiB
			if message, err := os.ReadFile(filepath.Join(bundle, diskGrowErrorFile)); err == nil {
				state.DiskGrowError = string(message)
			}
		}
	}
	return state, nil
}

type settingsRequest struct {
	Op        string `json:"op"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	On        bool   `json:"on"`
	Confirmed bool   `json:"confirmed"`
	CPUs      int    `json:"cpus"`
	Memory    int    `json:"memory"`
	Disk      int    `json:"disk"`
}

const (
	remoteLoginName   = "SSH"
	screenSharingName = "远程桌面"
)

type remoteService struct {
	Name string `json:"name"`
	Port int    `json:"port"`
}

func (w *routingWindow) changeSettings(input string) (string, error) {
	var request settingsRequest
	if len(input) > 8<<10 || json.Unmarshal([]byte(input), &request) != nil {
		return "", errors.New("设置请求无效")
	}
	return request.Op, w.applySettings(request)
}

func (w *routingWindow) applySettings(request settingsRequest) error {
	switch request.Op {
	case "get", "get-tailnet":
		return nil
	case "tailnet":
		return w.tailnetAction(request.Name, request.On)
	case "share":
		return toggleShare(w.root, w.home, request.Path)
	case "pref":
		if request.On && !request.Confirmed {
			switch request.Name {
			case "hostControl":
				return errors.New("请先确认添加 SSH 配置")
			case "hostScreen", "guestScreen":
				return errors.New("请先确认开启「查看和操作屏幕」")
			case "guestShell":
				return errors.New("请先确认开启「运行命令」")
			}
		}
		return setPreference(w.root, w.home, request.Name, request.On)
	case "reveal":
		// The page names one of the two; it never supplies a path.
		switch request.Name {
		case "data":
			return revealFolder(w.root)
		case "images":
			return revealFolder(filepath.Join(w.home, "Downloads"))
		}
	case "permission":
		if !loadPreferences(w.root).GuestScreen {
			return errors.New("请先开启「子电脑控制主电脑」中的「查看和操作屏幕」")
		}
		return requestPermission(request.Name)
	case "copy":
		text, err := w.controlGuide(request.Name)
		if err != nil {
			return err
		}
		return copyText(text)
	case "resources":
		return setResources(filepath.Join(w.root, "Guest.vm"), request.CPUs, request.Memory)
	case "disk":
		return setDiskTarget(filepath.Join(w.root, "Guest.vm"), request.Disk)
	case "delete":
		return w.deleteGuest()
	case "update":
		go w.updateNow()
		return nil
	}
	return errors.New("设置请求无效")
}

// 持有磁盘的进程负责关机并收尾。
func (w *routingWindow) deleteGuest() error {
	if !w.attached {
		return errors.New("请从运行中的子电脑打开设置")
	}
	if err := queueGuestDeletion(w.root); err != nil {
		return err
	}
	return syscall.Kill(os.Getppid(), syscall.SIGTERM)
}

// settingsAction handles what the settings window asks beyond networking and
// sends the pages the resulting state.
func (w *routingWindow) settingsAction(action int, input string) error {
	var err error
	if action == C.avmActionAddShare {
		err = addShare(w.root, w.home, input)
	} else {
		var op string
		op, err = w.changeSettings(input)
		if op == "tailnet" || op == "get-tailnet" {
			state, _ := profile.ReadTailnet(w.root, guestPID(w.root) != 0)
			tailnet := struct {
				profile.TailnetStatus
				RemoteServices []remoteService `json:"remoteServices"`
			}{state, []remoteService{{remoteLoginName, guest.SSHPort}, {screenSharingName, guest.ScreenSharingPort}}}
			reply := map[string]any{"action": C.avmActionSettings, "tailnet": tailnet}
			if err != nil {
				reply["message"] = err.Error()
			}
			send(reply)
			return nil
		}
	}
	state, readErr := readSettingsState(w.root, w.home)
	if readErr != nil {
		return errors.Join(err, readErr)
	}
	message := ""
	if err != nil {
		message = err.Error()
	}
	send(map[string]any{"action": C.avmActionSettings, "settings": state, "message": message})
	return nil
}

func listShares(root, home string) ([]menuFolder, error) {
	folders, err := share.Load(root, home)
	if err != nil {
		return nil, err
	}
	var items []menuFolder
	for _, f := range folders {
		items = append(items, menuFolder{f.Path, share.Label(home, f.Path), f.On, share.GuestPath(home, folders, f.Path)})
	}
	return items, nil
}

func (w *routingWindow) controlGuide(name string) (string, error) {
	switch name {
	case "hostControl":
		alias := guestssh.Alias(w.root, w.home)
		return fmt.Sprintf(`您在主电脑上，可通过 SSH 免密码连接子电脑。系统 ssh 和 scp 需要在 AVM 设置里添加 SSH 配置。
登录子电脑：ssh %s
从子电脑复制文件：scp %s:~/example.txt .`, alias, alias), nil
	case "hostScreen":
		return "您在主电脑上。请让子电脑窗口保持打开、未最小化，并位于当前空间。\n" +
			screenGuide("avm screen", "输入 ASCII 文字", "hello"), nil
	case "guestShell":
		return `您在子电脑里，可用 ~/.local/bin/avm host "sw_vers" 在主电脑运行命令。
命令以主电脑用户身份执行，路径也在主电脑上解析。`, nil
	case "guestScreen":
		return "您在子电脑里。查看主电脑画面需要「屏幕录制」，发送键鼠输入需要「辅助功能」。\n" +
			screenGuide("~/.local/bin/avm host screen", "输入文字", "你好"), nil
	default:
		return "", errUnknownPreference
	}
}

func screenGuide(command, typeLabel, sample string) string {
	return fmt.Sprintf(`查看画面尺寸：%[1]s list
截图：%[1]s shot
点击：%[1]s click 100 200
%[2]s：%[1]s type "%[3]s"
按键：%[1]s key return
坐标按最近一次 shot 的像素计算，左上角为原点。画面尺寸变化后请重新截图。`, command, typeLabel, sample)
}

func quoted(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func copyText(text string) error {
	command := exec.Command("/usr/bin/pbcopy")
	// Without a UTF-8 locale pbcopy garbles Chinese.
	command.Env = append(os.Environ(), "LANG=en_US.UTF-8")
	command.Stdin = strings.NewReader(text)
	return command.Run()
}

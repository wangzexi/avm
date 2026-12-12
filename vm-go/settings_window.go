//go:build darwin && arm64

package main

/*
#include "desktop.h"
*/
import "C"

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"local.avm/vm/internal/share"
	"local.avm/vm/internal/update"
)

// deleteMarker asks the VM process to remove the guest once it has shut down.
const deleteMarker = "delete-pending"

// settingsState is what the pages outside networking show. Sizes are in GiB.
type settingsState struct {
	Folders      []menuFolder `json:"folders"`
	Clipboard    bool         `json:"clipboard"`
	Audio        bool         `json:"audio"`
	Microphone   bool         `json:"microphone"`
	HostControl  bool         `json:"hostControl"`
	GuestControl bool         `json:"guestControl"`
	// Permissions is only looked up while the guest may control this Mac.
	Permissions       *permissions `json:"permissions"`
	CPUs              int          `json:"cpus"`
	Memory            int          `json:"memory"`
	Disk              int          `json:"disk"`
	MinCPUs           int          `json:"minCpus"`
	MaxCPUs           int          `json:"maxCpus"`
	MinMemory         int          `json:"minMemory"`
	MaxMemory         int          `json:"maxMemory"`
	RecommendedCPUs   int          `json:"recommendedCpus"`
	RecommendedMemory int          `json:"recommendedMemory"`
	Account           *account     `json:"account"`
	AutoUpdate        bool         `json:"autoUpdate"`
	Version           string       `json:"version"`
	// Updatable is false for a build that was not published as a release.
	Updatable bool `json:"updatable"`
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
	state := settingsState{DataDir: tilde(home, root), ImageDir: tilde(home, filepath.Join(home, "Downloads")), Clipboard: p.Clipboard, Audio: p.Audio, Microphone: p.Microphone, HostControl: p.HostControl, GuestControl: p.GuestControl, AutoUpdate: p.AutoUpdate, Version: update.Version(), MinCPUs: smallestGuestCPUs, MinMemory: smallestGuestMemory}
	if p.GuestControl {
		granted := hostPermissions()
		state.Permissions = &granted
	}
	cores, memory, err := hostSize()
	if err != nil {
		return state, err
	}
	_, state.Updatable = update.Release()
	state.MaxCPUs, state.MaxMemory = cores, largestGuestMemory(memory)
	state.RecommendedCPUs, state.RecommendedMemory = recommend(cores, memory)
	if state.Folders, err = listShares(root, home); err != nil {
		return state, err
	}
	bundle := filepath.Join(root, "Guest.vm")
	state.Account = loadAccount(bundle)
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
	if disk, err := os.Stat(filepath.Join(bundle, "disk.img")); err == nil {
		state.Disk = int(disk.Size() / gib)
	}
	return state, nil
}

// changeSettings applies one request of the settings pages.
func (w *routingWindow) changeSettings(input string) error {
	var request struct {
		Op     string `json:"op"`
		Name   string `json:"name"`
		Path   string `json:"path"`
		On     bool   `json:"on"`
		CPUs   int    `json:"cpus"`
		Memory int    `json:"memory"`
	}
	if len(input) > 8<<10 || json.Unmarshal([]byte(input), &request) != nil {
		return errors.New("设置请求无效")
	}
	switch request.Op {
	case "get":
		return nil
	case "share":
		return toggleShare(w.root, w.home, request.Path)
	case "pref":
		p := loadPreferences(w.root)
		switch request.Name {
		case "clipboard":
			p.Clipboard = request.On
		case "audio":
			p.Audio = request.On
		case "microphone":
			p.Microphone = request.On
		case "hostControl":
			p.HostControl = request.On
		case "guestControl":
			p.GuestControl = request.On
		case "autoUpdate":
			p.AutoUpdate = request.On
		default:
			return errors.New("设置请求无效")
		}
		return savePreferences(w.root, p)
	case "reveal":
		// The page names one of the two; it never supplies a path.
		switch request.Name {
		case "data":
			return revealFolder(w.root)
		case "images":
			return revealFolder(filepath.Join(w.home, "Downloads"))
		}
	case "permission":
		return requestPermission(request.Name)
	case "copy":
		text := guestGuide
		if request.Name == "hostControl" {
			text = hostGuide(w.root, w.home)
		}
		return copyText(text)
	case "resources":
		return setResources(filepath.Join(w.root, "Guest.vm"), request.CPUs, request.Memory)
	case "delete":
		return w.deleteGuest()
	case "update":
		go w.updateNow()
		return nil
	}
	return errors.New("设置请求无效")
}

// deleteGuest leaves the removal to the VM process, which holds the disk open
// until the guest has stopped.
func (w *routingWindow) deleteGuest() error {
	if !w.attached {
		return errors.New("请从运行中的子电脑打开设置")
	}
	if err := os.WriteFile(filepath.Join(w.root, deleteMarker), nil, 0600); err != nil {
		return err
	}
	return syscall.Kill(os.Getppid(), syscall.SIGTERM)
}

// removeDeletedGuest finishes a deletion. Only call it after the guest stopped.
// The network and sharing settings stay for a new guest.
func removeDeletedGuest(root string) error {
	marker := filepath.Join(root, deleteMarker)
	if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.Remove(marker); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(root, personalizeMarker))
	return os.RemoveAll(filepath.Join(root, "Guest.vm"))
}

// settingsAction handles what the settings window asks beyond networking and
// sends the pages the resulting state.
func (w *routingWindow) settingsAction(action int, input string) error {
	var err error
	if action == C.avmActionAddShare {
		err = addShare(w.root, w.home, input)
	} else {
		err = w.changeSettings(input)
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

const guestGuide = "你运行在一台 macOS 虚拟机（子电脑）里。需要操作外面那台宿主 Mac 时，用命令 ~/.local/bin/avm host \"命令\"。它还能用 ~/.local/bin/avm screen 看宿主的屏幕、操作鼠标键盘。先运行 ~/.local/bin/avm help 看完整用法。"

// hostGuide names the launcher by its full path, so nothing has to be added to
// the user's PATH.
func hostGuide(root, home string) string {
	executable, err := os.Executable()
	if err != nil {
		return ""
	}
	command := quoted(filepath.Join(filepath.Dir(executable), "avm"))
	if root != filepath.Join(home, ".avm") {
		command += " -root " + quoted(root)
	}
	return "这台 Mac 上有一台 macOS 虚拟机（子电脑）。需要在它里面做事时，运行：" + command + " vm \"命令\"。它的网络节点、线路、共享文件夹和开关也都能用这个命令改。先运行 " + command + " help 看完整用法。"
}

func quoted(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func copyText(text string) error {
	command := exec.Command("/usr/bin/pbcopy")
	// Without a UTF-8 locale pbcopy garbles Chinese.
	command.Env = append(os.Environ(), "LANG=en_US.UTF-8")
	command.Stdin = strings.NewReader(text)
	return command.Run()
}

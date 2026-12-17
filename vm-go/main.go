//go:build darwin && arm64

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	vz "github.com/Code-Hex/vz/v4"

	"local.avm/vm/internal/profile"
)

func init() {
	runtime.LockOSThread()
}

type settings struct {
	DiskTargetGiB      int    `json:"diskTargetGiB,omitempty"`
	RestoredMacOSMajor int64  `json:"restoredMacOSMajor,omitempty"`
	Hardware           []byte `json:"hardware"`
	Machine            []byte `json:"machine"`
	MAC                string `json:"mac"`
	CPUs               uint   `json:"cpus"`
	Memory             uint64 `json:"memory"`
}

type options struct {
	ipsw       string
	diskGiB    uint64
	root       string
	gateway    string
	proxy      string
	bootstrap  bool
	cloneFrom  string
	microphone bool
	mute       bool
	launched   bool
}

func main() {
	var opts options
	var networkMode, attached, firstRun, showPermissions, commandMode bool
	flag.BoolVar(&commandMode, "cli", false, "carry out the command in the remaining arguments for -root, then exit")
	flag.BoolVar(&showPermissions, "permissions", false, "print which screen control permissions are granted, then exit")
	flag.BoolVar(&networkMode, "network", false, "打开 -root 的设置窗口")
	flag.BoolVar(&attached, "attached", false, "与 -network 一起使用，表示设置窗口由运行中的子电脑进程打开")
	flag.BoolVar(&firstRun, "setup", false, "与 -network 一起使用，在设置窗口显示子电脑创建页")
	flag.StringVar(&opts.root, "root", "", "isolated development profile containing Guest.vm")
	flag.StringVar(&opts.gateway, "gateway", "", "absolute path to the avm-gateway executable")
	flag.StringVar(&opts.proxy, "proxy", "", "gateway configuration (default <root>/singbox.json)")
	flag.StringVar(&opts.ipsw, "install", "", "从本地 IPSW 安装子电脑后退出")
	flag.StringVar(&opts.cloneFrom, "clone-from", "", "将模板目录中的子电脑克隆到 -root 后退出")
	flag.Uint64Var(&opts.diskGiB, "disk-gib", newDiskGiB, "virtual disk size for installation")
	flag.BoolVar(&opts.bootstrap, "bootstrap-agent", false, "将子电脑 Agent 安装器以只读方式提供给子电脑")
	flag.BoolVar(&opts.launched, "launcher-control", false, "receive quit requests on the launcher pipe")
	flag.Parse()
	if showPermissions {
		_ = json.NewEncoder(os.Stdout).Encode(ownPermissions())
		return
	}
	if commandMode {
		if !filepath.IsAbs(opts.root) {
			fmt.Fprintln(os.Stderr, "provide an absolute -root")
			os.Exit(2)
		}
		if err := runCLI(opts, flag.Args(), os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	var err error
	if networkMode {
		if !filepath.IsAbs(opts.root) {
			err = errors.New("provide an absolute -root")
		} else {
			err = runRouting(opts, attached, firstRun)
			if errors.Is(err, errOpenGuest) {
				os.Exit(profile.SetupOpenStatus)
			}
		}
	} else {
		err = run(opts)
		if errors.Is(err, errRestart) {
			// A new process, because this one holds the guest's disk.
			os.Exit(profile.RestartStatus)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "avm-vm-go:", err)
		os.Exit(1)
	}
}

func run(opts options) error {
	if !filepath.IsAbs(opts.root) || (opts.gateway != "" && !filepath.IsAbs(opts.gateway)) || (opts.proxy != "" && (opts.gateway == "" || !filepath.IsAbs(opts.proxy))) {
		return errors.New("provide absolute paths for -root, -gateway, and -proxy, and use -proxy only with -gateway")
	}
	profile, err := os.Stat(opts.root)
	if err != nil {
		return err
	}
	if !profile.IsDir() || profile.Mode().Perm()&0077 != 0 || profile.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return errors.New("development profile must be a private directory owned by the current user")
	}
	lock, err := os.OpenFile(filepath.Join(opts.root, "guest.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("获取子电脑磁盘锁：%w", err)
	}
	// A number left by an earlier run must not be taken for this one.
	if err := lock.Truncate(0); err != nil {
		return err
	}
	bundle := filepath.Join(opts.root, "Guest.vm")
	if opts.cloneFrom != "" {
		if opts.ipsw != "" {
			return errors.New("use -clone-from on its own")
		}
		return cloneGuest(opts, bundle)
	}
	if opts.ipsw != "" {
		return installGuest(opts, bundle)
	}
	quit, stop, requests, release := quitControl(opts.launched)
	defer release()
	// "avm stop" 只能向持有 profile 锁的这一轮发送信号。
	if _, err := lock.WriteAt([]byte(strconv.Itoa(os.Getpid())), 0); err != nil {
		return err
	}
	if err := finishSetup(bundle); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(bundle, "settings.json"))
	if err != nil {
		return err
	}
	var s settings
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	applyDiskTarget(bundle, s.DiskTargetGiB)
	restartOnce := applyPendingGrant(bundle, grantAccess, os.Stderr)
	var offline offlineScreenSharingCheck
	if !restartOnce {
		offline = checkScreenSharingBeforeBoot(bundle)
	}
	var startOptions []vz.VirtualMachineStartOption
	prefs := loadPreferences(opts.root)
	opts.microphone = prefs.Microphone
	opts.mute = !prefs.Audio
	if data, err := json.Marshal(bootedWith{CPUs: int(s.CPUs), Memory: int(s.Memory / gib), Audio: prefs.Audio, Microphone: prefs.Microphone}); err == nil {
		if err := replaceFile(filepath.Join(bundle, bootedFile), data); err != nil {
			fmt.Fprintln(os.Stderr, "记录启动配置:", err)
		}
	}
	// Only a deletion asked for during this run counts.
	_ = os.Remove(filepath.Join(opts.root, deleteMarker))
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
	if err != nil {
		return err
	}
	nic := os.NewFile(uintptr(fds[0]), "guest-nic")
	peer := os.NewFile(uintptr(fds[1]), "gateway")
	defer nic.Close()
	defer peer.Close()
	for _, fd := range fds {
		syscall.CloseOnExec(fd)
		for _, option := range []int{syscall.SO_RCVBUF, syscall.SO_SNDBUF} {
			if err := syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, option, 256*1024); err != nil {
				return err
			}
		}
	}
	conf, err := configuration(bundle, s, opts, nic)
	if err != nil {
		return fmt.Errorf("配置子电脑失败：%w", err)
	}
	vm, err := vz.NewVirtualMachine(conf)
	if err != nil {
		return err
	}
	if quit.Err() != nil {
		return nil
	}
	stopGateway := func() {}
	if opts.gateway != "" {
		proxy := opts.proxy
		if proxy == "" {
			proxy = filepath.Join(opts.root, "singbox.json")
		}
		stop, err := superviseGateway(opts.gateway, proxy, s.MAC, opts.root, peer)
		if err != nil {
			return err
		}
		stopGateway = sync.OnceFunc(stop)
		defer stopGateway()
	}
	listener, err := listenExec(filepath.Join(opts.root, "exec.sock"), vm)
	if err != nil {
		return err
	}
	defer listener.Close()
	stopInput, err := serveDevInput(opts.root)
	if err != nil {
		return err
	}
	stopInput = sync.OnceFunc(stopInput)
	defer stopInput()
	changed := make(chan vz.VirtualMachineState, 1)
	unsubscribe, err := vm.StateChangedNotify(changed)
	if err != nil {
		return err
	}
	defer unsubscribe()
	if quit.Err() != nil {
		return nil
	}
	if err := vm.Start(startOptions...); err != nil {
		return fmt.Errorf("启动子电脑失败：%w", err)
	}
	routing := &routingProcess{}
	background, stopBackground := context.WithCancel(context.Background())
	config := opts.proxy
	if config == "" {
		config = filepath.Join(opts.root, "singbox.json")
	}
	refresh := &routingWindow{root: opts.root, gateway: opts.gateway, config: config}
	go keepSubscriptionsFresh(refresh, background.Done())
	go syncClipboard(opts.root, background.Done())
	go askPermissions(opts.root)
	stopSharing := startSharing(opts.root, background.Done())
	stopHostControl := startHostControl(opts.root, background.Done())
	go personalizeOnFirstBoot(opts.root, vm, background.Done())
	restart := make(chan struct{})
	if restartOnce {
		go restartAfterFirstLogin(vm, background.Done(), func() { close(restart) })
	} else {
		go checkScreenSharingAfterLogin(background, func(argv []string, timeout time.Duration) (int, []byte, error) {
			return guestRun(vm, argv, timeout)
		}, offline, os.Stderr)
	}
	wait, agent := guestStopFunctions(vm, changed)
	finish := func(outcome guestExit) error {
		stopBackground()
		routing.stop()
		refresh.processes.stop()
		stopGateway()
		_ = listener.Close()
		stopInput()
		stopHostControl()
		stopSharing()
		if !outcome.clean {
			_ = os.Remove(filepath.Join(opts.root, deleteMarker))
			return nil
		}
		if err := removeDeletedGuest(opts.root); err != nil {
			return err
		}
		if outcome.restart && quit.Err() == nil {
			if err := os.WriteFile(filepath.Join(bundle, grantMarker), []byte(grantRestarted), 0600); err != nil {
				return err
			}
			return errRestart
		}
		return nil
	}
	fmt.Println("avm-vm-go: guest running")
	actions := vmWindow{vm: vm, opts: opts, quit: quit, stop: stop, routing: routing}
	session := func(closing func(bool)) error {
		result := waitForGuestExit(quit, restart, vm, changed, wait, agent, closing, os.Stderr)
		return finish(result)
	}
	err = openDesktop(actions, requests, session)
	if quit.Err() != nil && errors.Is(err, errRestart) {
		return nil
	}
	return err
}

var errRestart = errors.New("restart the guest")

func configuration(bundle string, s settings, opts options, nic *os.File) (*vz.VirtualMachineConfiguration, error) {
	hardware, err := vz.NewMacHardwareModelWithData(s.Hardware)
	if err != nil {
		return nil, err
	}
	machine, err := vz.NewMacMachineIdentifierWithData(s.Machine)
	if err != nil {
		return nil, err
	}
	aux, err := vz.NewMacAuxiliaryStorage(filepath.Join(bundle, "aux"))
	if err != nil {
		return nil, err
	}
	platform, err := vz.NewMacPlatformConfiguration(vz.WithMacHardwareModel(hardware), vz.WithMacMachineIdentifier(machine), vz.WithMacAuxiliaryStorage(aux))
	if err != nil {
		return nil, err
	}
	boot, err := vz.NewMacOSBootLoader()
	if err != nil {
		return nil, err
	}
	conf, err := vz.NewVirtualMachineConfiguration(boot, s.CPUs, s.Memory)
	if err != nil {
		return nil, err
	}
	conf.SetPlatformVirtualMachineConfiguration(platform)

	disk, err := vz.NewDiskImageStorageDeviceAttachment(filepath.Join(bundle, "disk.img"), false)
	if err != nil {
		return nil, err
	}
	block, err := vz.NewVirtioBlockDeviceConfiguration(disk)
	if err != nil {
		return nil, err
	}
	conf.SetStorageDevicesVirtualMachineConfiguration([]vz.StorageDeviceConfiguration{block})

	display, err := vz.NewMacGraphicsDisplayConfiguration(1440, 900, 110)
	if err != nil {
		return nil, err
	}
	graphics, err := vz.NewMacGraphicsDeviceConfiguration()
	if err != nil {
		return nil, err
	}
	graphics.SetDisplays(display)
	conf.SetGraphicsDevicesVirtualMachineConfiguration([]vz.GraphicsDeviceConfiguration{graphics})
	keyboard, err := vz.NewUSBKeyboardConfiguration()
	if err != nil {
		return nil, err
	}
	conf.SetKeyboardsVirtualMachineConfiguration([]vz.KeyboardConfiguration{keyboard})
	pointer, err := vz.NewUSBScreenCoordinatePointingDeviceConfiguration()
	if err != nil {
		return nil, err
	}
	conf.SetPointingDevicesVirtualMachineConfiguration([]vz.PointingDeviceConfiguration{pointer})

	if nic != nil {
		attachment, err := vz.NewFileHandleNetworkDeviceAttachment(nic)
		if err != nil {
			return nil, err
		}
		device, err := vz.NewVirtioNetworkDeviceConfiguration(attachment)
		if err != nil {
			return nil, err
		}
		address, err := net.ParseMAC(s.MAC)
		if err != nil {
			return nil, err
		}
		mac, err := vz.NewMACAddress(address)
		if err != nil {
			return nil, err
		}
		device.SetMACAddress(mac)
		conf.SetNetworkDevicesVirtualMachineConfiguration([]*vz.VirtioNetworkDeviceConfiguration{device})

		socket, err := vz.NewVirtioSocketDeviceConfiguration()
		if err != nil {
			return nil, err
		}
		conf.SetSocketDevicesVirtualMachineConfiguration([]vz.SocketDeviceConfiguration{socket})
		// Only for installing the agent; files are shared over NFS once it runs.
		if opts.bootstrap {
			installer, err := bootstrapShare()
			if err != nil {
				return nil, err
			}
			conf.SetDirectorySharingDevicesVirtualMachineConfiguration([]vz.DirectorySharingDeviceConfiguration{installer})
		}
	}
	if !opts.mute || opts.microphone {
		if err := addSound(conf, !opts.mute, opts.microphone); err != nil {
			return nil, err
		}
	}
	valid, err := conf.Validate()
	if err != nil {
		return nil, err
	}
	if !valid {
		return nil, errors.New("Apple 虚拟化框架拒绝了子电脑配置")
	}
	return conf, nil
}

func addSound(conf *vz.VirtualMachineConfiguration, speaker, microphone bool) error {
	device, err := vz.NewVirtioSoundDeviceConfiguration()
	if err != nil {
		return err
	}
	var streams []vz.VirtioSoundDeviceStreamConfiguration
	if speaker {
		output, err := vz.NewVirtioSoundDeviceHostOutputStreamConfiguration()
		if err != nil {
			return err
		}
		streams = append(streams, output)
	}
	if microphone {
		input, err := vz.NewVirtioSoundDeviceHostInputStreamConfiguration()
		if err != nil {
			return err
		}
		streams = append(streams, input)
	}
	device.SetStreams(streams...)
	conf.SetAudioDevicesVirtualMachineConfiguration([]vz.AudioDeviceConfiguration{device})
	return nil
}

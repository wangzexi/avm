//go:build darwin && arm64

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

var variant = "development"

// launcher is the application's process. It has nothing to show of its own
// while things go well: it opens the first-run window or the guest, and quits
// when they close.
type launcher struct {
	window              *mygo.Window
	root, binaries      string
	authorizing         bool
	cancelAuthorization func()
	problem             string
}

func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	defaultRoot := filepath.Join(home, "Library", "Application Support", "avm-dev", "dev")
	root := &defaultRoot
	if variant == "distribution" {
		defaultRoot = filepath.Join(home, "Library", "Application Support", "avm")
	} else {
		root = flag.String("root", defaultRoot, "private AVM development profile")
	}
	flag.Parse()
	if !filepath.IsAbs(*root) {
		log.Fatal("profile path must be absolute")
	}
	if err := os.MkdirAll(*root, 0700); err != nil {
		log.Fatal(err)
	}
	profile, err := os.Stat(*root)
	if err != nil {
		log.Fatal(err)
	}
	if !profile.IsDir() || profile.Mode().Perm()&0077 != 0 || profile.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		log.Fatal("profile must be a private directory owned by the current user")
	}
	if args := flag.Args(); len(args) > 1 && args[0] == "network" && args[1] == "proxy" {
		executable, err := os.Executable()
		if err != nil {
			log.Fatal(err)
		}
		if err := proxyCommand(*root, filepath.Dir(executable), args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if args := flag.Args(); len(args) == 1 && args[0] == "start" {
		os.Exit(startFromCommandLine(*root))
	}
	if args := flag.Args(); len(args) != 0 {
		if args[0] == "help" {
			fmt.Println(usage)
			os.Exit(settingsCommand(*root, args))
		}
		if isSettingsCommand(args[0]) {
			os.Exit(settingsCommand(*root, args))
		}
		status, err := runInGuest(*root, args)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(status)
	}
	lock, err := os.OpenFile(filepath.Join(*root, "launcher.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		log.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		log.Fatal("avm is already open for this profile")
	}
	executable, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	s := &launcher{root: *root, binaries: filepath.Dir(executable)}
	mygo.App.WhenReady(func() {
		s.window = mygo.NewWindow(mygo.WindowOptions{
			Title: "AVM", Width: 360, Height: 180, Content: ui.View(s.view),
		})
		s.open()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func (s *launcher) view(c *ui.Context) {
	ui.Column(c).Fill().Padding(24).Gap(12).Children(func() {
		switch {
		case s.authorizing:
			ui.Text(c, "等待 macOS 麦克风授权")
			if ui.Button(c.Key("skip-microphone"), "暂不接入麦克风，先启动").Clicked() && s.cancelAuthorization != nil {
				go s.cancelAuthorization()
			}
		case s.problem != "":
			ui.Text(c, "子电脑没能打开").FontSize(18).Bold()
			ui.Text(c, s.problem)
			if ui.PrimaryButton(c.Key("retry"), "重试").Clicked() {
				s.open()
			}
		}
	})
}

// open shows whichever of the two the profile is ready for.
func (s *launcher) open() {
	s.problem = ""
	if !s.guestExists() {
		s.setUp()
		return
	}
	if !microphoneWanted(s.root) {
		s.window.Hide()
		s.start()
		return
	}
	s.authorizing = true
	s.window.Show()
	s.cancelAuthorization = requestMicrophone(func(granted bool) {
		s.window.Update(func() {
			s.authorizing = false
			s.cancelAuthorization = nil
			s.window.Hide()
			if granted {
				s.start()
			} else {
				s.start("-no-host-microphone")
			}
		})
	})
}

// setUp runs the first-run window until the user closes it.
func (s *launcher) setUp() {
	s.window.Hide()
	s.run(func() *exec.Cmd {
		return exec.Command(filepath.Join(s.binaries, "avm-network"), "-network", "-setup", "-root", s.root, "-gateway", filepath.Join(s.binaries, "avm-gateway"))
	}, func() {
		if s.guestExists() {
			s.open()
		} else {
			mygo.App.Quit()
		}
	})
}

func (s *launcher) start(extra ...string) {
	s.run(func() *exec.Cmd {
		args := append([]string{"-root", s.root}, s.desktopArgs()...)
		return exec.Command(filepath.Join(s.binaries, "avm-vm-go"), append(args, extra...)...)
	}, func() {
		// Deleting the guest closes it, and the next thing to do is make another.
		if s.guestExists() {
			mygo.App.Quit()
		} else {
			s.setUp()
		}
	})
}

// run starts a process with its output in launcher.log and calls then when it
// has ended well.
func (s *launcher) run(command func() *exec.Cmd, then func()) {
	fail := func(problem string) {
		s.problem = problem
		s.window.Show()
	}
	logFile, err := os.OpenFile(filepath.Join(s.root, "launcher.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		fail(err.Error())
		return
	}
	logged := func() *exec.Cmd {
		cmd := command()
		cmd.Stdout, cmd.Stderr = logFile, logFile
		return cmd
	}
	cmd := logged()
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		fail(err.Error())
		return
	}
	go func() {
		err := waitThroughRestarts(cmd, logged)
		_ = logFile.Close()
		s.window.Update(func() {
			var exit *exec.ExitError
			switch {
			case errors.As(err, &exit):
				fail(fmt.Sprintf("进程退出（%d），详情见 launcher.log", exit.ExitCode()))
			case err != nil:
				fail(err.Error())
			default:
				then()
			}
		})
	}()
}

// microphoneWanted is false once the user switches the microphone off in the
// settings window, so that macOS is not asked for it.
func microphoneWanted(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, "preferences.json"))
	var saved struct {
		Microphone *bool `json:"microphone"`
	}
	return err != nil || json.Unmarshal(data, &saved) != nil || saved.Microphone == nil || *saved.Microphone
}

// desktopArgs are the VM process arguments for a normal start. Without
// singbox.json the gateway still runs and the guest has a link but no way out.
func (s *launcher) desktopArgs() []string {
	return []string{"-gateway", filepath.Join(s.binaries, "avm-gateway"), "-proxy", filepath.Join(s.root, "singbox.json")}
}

func (s *launcher) guestExists() bool {
	_, err := os.Stat(filepath.Join(s.root, "Guest.vm", "settings.json"))
	return err == nil
}

func isSettingsCommand(verb string) bool {
	switch verb {
	case "status", "network", "link", "advanced", "create", "stop":
		return true
	}
	return false
}

// settingsCommand hands a command to the program that holds the settings code.
func settingsCommand(root string, args []string) int {
	executable, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	binaries := filepath.Dir(executable)
	command := exec.Command(filepath.Join(binaries, "avm-network"), append([]string{"-cli", "-root", root, "-gateway", filepath.Join(binaries, "avm-gateway"), "--"}, args...)...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode()
		}
		log.Fatal(err)
	}
	return 0
}

// startFromCommandLine is the one-command equivalent of opening the application: it
// starts the guest with the gateway and the profile's singbox.json and returns
// when the VM process exits.
func startFromCommandLine(root string) int {
	executable, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	s := &launcher{root: root, binaries: filepath.Dir(executable)}
	if !s.guestExists() {
		log.Fatal("no guest in this profile; install one first")
	}
	lock, err := os.OpenFile(filepath.Join(root, "launcher.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		log.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		log.Fatal("avm is already open for this profile")
	}
	command := func() *exec.Cmd {
		cmd := exec.Command(filepath.Join(s.binaries, "avm-vm-go"), append([]string{"-root", root}, s.desktopArgs()...)...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		return cmd
	}
	cmd := command()
	err = cmd.Start()
	if err == nil {
		err = waitThroughRestarts(cmd, command)
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode()
		}
		log.Fatal(err)
	}
	return 0
}

//go:build darwin && arm64

package main

import (
	"bytes"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"local.avm/vm/internal/profile"
)

// hostExecFixture runs the real guest command against the real command service.
type hostExecFixture struct {
	t         *testing.T
	root      string
	guestHome string
}

func newHostExecFixture(t *testing.T, token string) *hostExecFixture {
	t.Helper()
	f := &hostExecFixture{t: t, root: t.TempDir(), guestHome: t.TempDir()}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go serveHostExec(f.root, "secret", listener)
	f.configure(token, listener.Addr().String())
	return f
}

func (f *hostExecFixture) configure(token, address string) {
	path := filepath.Join(f.guestHome, ".config", "avm", "host")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("http://host:1/exec\n"+token+"\n"+address+"\n"), 0600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *hostExecFixture) allow() {
	f.t.Helper()
	if err := savePreferences(f.root, preferences{GuestControl: true}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *hostExecFixture) command(args ...string) *exec.Cmd {
	command := exec.Command("/bin/sh", append([]string{"guest_avm.sh", "host"}, args...)...)
	command.Env = append(os.Environ(), "HOME="+f.guestHome)
	return command
}

func (f *hostExecFixture) run(stdin string, args ...string) (stdout, stderr string, status int) {
	f.t.Helper()
	command := f.command(args...)
	var out, errors strings.Builder
	command.Stdout, command.Stderr = &out, &errors
	if stdin != "" {
		command.Stdin = strings.NewReader(stdin)
	}
	_ = command.Run()
	return out.String(), errors.String(), command.ProcessState.ExitCode()
}

func TestGuestRunsHostCommandsOnlyWhenAllowed(t *testing.T) {
	f := newHostExecFixture(t, "secret")
	marker := filepath.Join(f.root, "ran")
	if _, stderr, status := f.run("", "touch '"+marker+"'"); status == 0 || !strings.Contains(stderr, "没有允许") {
		t.Errorf("ran with the switch off: %d %q", status, stderr)
	}
	f.allow()
	f.configure("wrong", strings.TrimPrefix(readAddress(t, f), ""))
	if _, _, status := f.run("", "touch '"+marker+"'"); status == 0 {
		t.Error("ran with the wrong token")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a refused command ran")
	}
	f.configure("secret", readAddress(t, f))
	if out, _, status := f.run("", "echo a b | tr a-z A-Z; exit 7"); status != 7 || out != "A B\n" {
		t.Errorf("command line: %d %q", status, out)
	}
	if out, _, status := f.run("", "printf", "[%s]", "two words", "a&b=c"); status != 0 || out != "[two words][a&b=c]" {
		t.Errorf("arguments: %d %q", status, out)
	}
	longArg := strings.Repeat("long", 20000)
	if out, _, status := f.run("", "printf", "[%s]", `引号'"`, longArg); status != 0 || out != "[引号'\"]["+longArg+"]" {
		t.Errorf("long arguments: %d %.40q", status, out)
	}
	if out, _, status := f.run("piped 中文\n", "cat"); status != 0 || out != "piped 中文\n" {
		t.Errorf("piped input: %d %q", status, out)
	}
	if out, errs, status := f.run("", "echo out; echo err >&2; kill -9 $$"); out != "out\n" || errs != "err\n" || status != 137 {
		t.Errorf("streams and a killed command: %d %q %q", status, out, errs)
	}
	if out, _, status := f.run("", "pwd"); status != 0 || strings.TrimSpace(out) != homeOfHost(t) {
		t.Errorf("directory: %d %q", status, out)
	}
	command := exec.Command("/bin/sh", "guest_avm.sh", "help")
	if out, err := command.CombinedOutput(); err != nil || !strings.Contains(string(out), "avm host") {
		t.Errorf("help: %v %q", err, out)
	}
}

func readAddress(t *testing.T, f *hostExecFixture) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.guestHome, ".config", "avm", "host"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	return lines[2]
}

func homeOfHost(t *testing.T) string {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(home)
	return resolved
}

func TestHostCommandsStreamBothWaysWithoutLimits(t *testing.T) {
	f := newHostExecFixture(t, "secret")
	f.allow()

	// Output arrives while the command still runs.
	command := f.command("printf first; sleep 3; printf second")
	pipe, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	first := make([]byte, 5)
	if _, err := io.ReadFull(pipe, first); err != nil || string(first) != "first" || time.Since(start) > 2500*time.Millisecond {
		t.Errorf("output was not streamed: %v %q after %v", err, first, time.Since(start))
	}
	_ = command.Process.Kill()
	_ = command.Wait()

	// A command that answers as it reads, with more in both directions than any
	// buffer holds, must neither stall nor change the data.
	input := bytes.Repeat([]byte("0123456789abcdef"), 1<<20) // 16 MiB
	big := f.command("cat")
	big.Stdin = bytes.NewReader(input)
	var got bytes.Buffer
	big.Stdout = &got
	done := make(chan error, 1)
	if err := big.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- big.Wait() }()
	select {
	case err := <-done:
		if err != nil || !bytes.Equal(got.Bytes(), input) {
			t.Errorf("big input: %v, %d bytes back of %d", err, got.Len(), len(input))
		}
	case <-time.After(60 * time.Second):
		_ = big.Process.Kill()
		t.Fatal("big input stalled")
	}

	// Much more output than the old limit, discarded as it comes.
	count := f.command("head -c 40000000 /dev/zero")
	var counter countingWriter
	count.Stdout = &counter
	if err := count.Run(); err != nil || counter.n != 40000000 {
		t.Errorf("big output: %v %d", err, counter.n)
	}
}

type countingWriter struct{ n int }

func (c *countingWriter) Write(p []byte) (int, error) { c.n += len(p); return len(p), nil }

func TestHostCommandEndsWhenTheGuestHangsUpOrTheSwitchGoesOff(t *testing.T) {
	f := newHostExecFixture(t, "secret")
	f.allow()
	pidFile := filepath.Join(f.root, "pid")
	command := f.command("sh -c 'echo $$ >" + pidFile + "; exec sleep 60'")
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	pid := waitForPid(t, pidFile)
	_ = command.Process.Kill() // the guest goes away without a word
	_ = command.Wait()
	waitForExit(t, pid, "after the guest hung up")

	pidFile = filepath.Join(f.root, "pid2")
	command = f.command("sh -c 'echo $$ >" + pidFile + "; exec sleep 60'")
	var stderr strings.Builder
	command.Stderr = &stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	pid = waitForPid(t, pidFile)
	if err := savePreferences(f.root, preferences{GuestControl: false}); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- command.Wait() }()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		_ = command.Process.Kill()
		t.Fatal("the guest's command was not ended when the switch went off")
	}
	waitForExit(t, pid, "after the switch went off")
	if !strings.Contains(stderr.String(), "关闭") {
		t.Errorf("no reason was given: %q", stderr.String())
	}
}

func waitForPid(t *testing.T, path string) int {
	t.Helper()
	for range 100 {
		if data, err := os.ReadFile(path); err == nil && strings.HasSuffix(string(data), "\n") {
			pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
			return pid
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the command did not start")
	return 0
}

func waitForExit(t *testing.T, pid int, when string) {
	t.Helper()
	for range 100 {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Errorf("the command still ran %s", when)
}

// The terminal the guest's `avm host` is run in is a real one here.
func TestHostCommandsCanUseATerminal(t *testing.T) {
	f := newHostExecFixture(t, "secret")
	f.allow()
	master, slave, err := openTerminal(30, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	command := f.command("tty; stty size; echo $TERM; sleep 1; stty size; read line; echo got:$line; sleep 60")
	command.Env = append(command.Env, "TERM=xterm-test")
	command.Stdin, command.Stdout, command.Stderr = slave, slave, slave
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	slave.Close()
	var seen strings.Builder
	var lock sync.Mutex
	go func() {
		buffer := make([]byte, 4096)
		for {
			n, err := master.Read(buffer)
			lock.Lock()
			seen.Write(buffer[:n])
			lock.Unlock()
			if err != nil {
				return
			}
		}
	}()
	output := func() string { lock.Lock(); defer lock.Unlock(); return seen.String() }
	waitFor := func(want string) {
		t.Helper()
		for range 150 {
			if strings.Contains(output(), want) {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("never saw %q in %q", want, output())
	}
	waitFor("30 100")
	waitFor("xterm-test")
	if !strings.Contains(output(), "/dev/tty") {
		t.Errorf("the command has no terminal: %q", output())
	}
	size := unix.Winsize{Row: 40, Col: 120}
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &size); err != nil {
		t.Fatal(err)
	}
	waitFor("40 120")
	if _, err := master.WriteString("hello\r"); err != nil {
		t.Fatal(err)
	}
	waitFor("got:hello")
	// Control-C is only a key, and the host's terminal turns it into a signal.
	if _, err := master.Write([]byte{3}); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- command.Wait() }()
	select {
	case <-finished:
		if code := command.ProcessState.ExitCode(); code != 130 {
			t.Errorf("exit status after control-C is %d: %q", code, output())
		}
	case <-time.After(10 * time.Second):
		_ = command.Process.Kill()
		t.Fatalf("control-C did not end the command: %q", output())
	}
}

func TestOnlyTheHostMayControlTheGuestByDefault(t *testing.T) {
	root := t.TempDir()
	for _, saved := range []string{"", "not json", `{"clipboard":false}`} {
		if saved != "" {
			if err := os.WriteFile(filepath.Join(root, profile.SettingsName), []byte(saved), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if p := loadPreferences(root); p.GuestControl || !p.HostControl {
			t.Errorf("%q: %+v", saved, p)
		}
	}
}

func TestGuestAlwaysHasTheCommandButReachesTheHostOnlyWhenOn(t *testing.T) {
	home := t.TempDir()
	install := func(state string) {
		command := exec.Command("/bin/sh", "-c", installScript, "avm", state, "http://host:1/exec", "token", guestCommand, "host:2")
		command.Env = append(os.Environ(), "HOME="+home)
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", state, err, out)
		}
	}
	config := filepath.Join(home, ".config/avm/host")
	for _, state := range []string{"off", "on", "off"} {
		install(state)
		if info, err := os.Stat(filepath.Join(home, ".local/bin/avm")); err != nil || info.Mode().Perm()&0100 == 0 {
			t.Fatalf("%s: the command is missing: %v", state, err)
		}
		if _, err := os.Stat(config); (err == nil) != (state == "on") {
			t.Errorf("%s: access to the host: %v", state, err)
		}
	}
	profile, _ := os.ReadFile(filepath.Join(home, ".zprofile"))
	if strings.Count(string(profile), "# avm command") != 1 {
		t.Errorf("PATH added more than once:\n%s", profile)
	}
}

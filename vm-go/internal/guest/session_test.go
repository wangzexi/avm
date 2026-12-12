package guest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// agent returns a Dial that starts the real agent for each connection.
func agent(t *testing.T) func() (net.Conn, error) {
	t.Helper()
	path := os.Getenv("AVM_AGENT")
	if path == "" {
		t.Skip("AVM_AGENT is not set; scripts/check.sh runs this")
	}
	// So that a rebuilt agent is not answered from the test cache.
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	return func() (net.Conn, error) {
		pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
		if err != nil {
			return nil, err
		}
		syscall.CloseOnExec(pair[0])
		ours := os.NewFile(uintptr(pair[0]), "host")
		theirs := os.NewFile(uintptr(pair[1]), "guest")
		defer ours.Close()
		defer theirs.Close()
		process := exec.Command(path, "--stdio")
		process.Stdin, process.Stderr = theirs, os.Stderr
		if err := process.Start(); err != nil {
			return nil, err
		}
		go func() { _ = process.Wait() }()
		return net.FileConn(ours)
	}
}

func session(t *testing.T, request Request, stdin io.Reader) (int, string, string) {
	t.Helper()
	conn, err := agent(t)()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	var out, errs bytes.Buffer
	status, err := Run(conn, request, stdin, &out, &errs)
	if err != nil {
		t.Fatal(err)
	}
	return status, out.String(), errs.String()
}

func sh(script string) Request { return Request{Argv: []string{"/bin/sh", "-c", script}} }

func TestSessionCarriesStreamsAndStatus(t *testing.T) {
	status, out, errs := session(t, sh("cat; echo bad >&2; exit 3"), strings.NewReader("piped in"))
	if status != 3 || out != "piped in" || errs != "bad\n" {
		t.Fatalf("%d %q %q", status, out, errs)
	}
}

func TestSessionHasNoSizeLimit(t *testing.T) {
	big := bytes.Repeat([]byte("0123456789abcdef"), 1<<20)
	status, out, _ := session(t, Request{Argv: []string{"/bin/cat"}}, bytes.NewReader(big))
	if status != 0 || out != string(big) {
		t.Fatalf("status %d, %d of %d bytes", status, len(out), len(big))
	}
}

func TestSessionDoesNotWaitForWhatIsLeftInTheBackground(t *testing.T) {
	start := time.Now()
	status, out, _ := session(t, sh("sleep 30 & echo $!"), nil)
	pid, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || status != 0 || time.Since(start) > 10*time.Second {
		t.Fatalf("%d %q after %s", status, out, time.Since(start))
	}
	// As with ssh, it is left running.
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Errorf("background process: %v", err)
	}
}

func TestSessionLetsPipelinesEnd(t *testing.T) {
	status, out, errs := session(t, sh("yes | head -1"), nil)
	if status != 0 || out != "y\n" || errs != "" {
		t.Fatalf("%d %q %q", status, out, errs)
	}
}

func TestSessionReportsACommandThatCannotStart(t *testing.T) {
	status, _, errs := session(t, Request{Argv: []string{"/no/such/program"}}, nil)
	if status != 127 || !strings.Contains(errs, "/no/such/program") {
		t.Fatalf("%d %q", status, errs)
	}
}

func TestSessionCanHaveATerminal(t *testing.T) {
	request := sh("tty >/dev/null && stty size")
	request.TTY = &Window{Rows: 33, Cols: 101}
	status, out, _ := session(t, request, nil)
	if status != 0 || strings.TrimSpace(out) != "33 101" {
		t.Fatalf("%d %q", status, out)
	}
}

func TestClosingTheConnectionEndsTheCommand(t *testing.T) {
	for name, terminal := range map[string]*Window{"pipes": nil, "terminal": {Rows: 24, Cols: 80}} {
		t.Run(name, func(t *testing.T) {
			conn, err := agent(t)()
			if err != nil {
				t.Fatal(err)
			}
			read, write := io.Pipe()
			request := sh("sleep 30 & echo $!; wait")
			request.TTY = terminal
			go func() { _, _ = Run(conn, request, nil, write, io.Discard) }()
			line := make([]byte, 64)
			n, err := read.Read(line)
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(line[:n])))
			if err != nil {
				t.Fatal(err)
			}
			_ = conn.Close()
			waitUntilGone(t, pid)
		})
	}
}

func waitUntilGone(t *testing.T, pid int) {
	t.Helper()
	for range 200 {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Errorf("process %d is still running", pid)
}

// serve puts an exec.sock in front of the agent, as the VM process does.
func serve(t *testing.T, dial func() (net.Conn, error)) string {
	t.Helper()
	root, err := os.MkdirTemp(".", ".avm-exec-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	listener, err := net.Listen("unix", filepath.Join(root, "exec.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = Serve(conn, dial)
			}()
		}
	}()
	return root
}

func TestExecSocketCarriesSessions(t *testing.T) {
	root := serve(t, agent(t))
	reply, err := Exec(root, 20*time.Second, "/bin/sh", "-c", "echo one; exit 2")
	if err != nil || reply.Status != 2 || string(reply.Output) != "one\n" {
		t.Fatalf("%+v %q, %v", reply.Status, reply.Output, err)
	}
	var out bytes.Buffer
	status, err := Stream(root, Request{Argv: []string{"/bin/cat"}}, strings.NewReader("two"), &out, io.Discard)
	if err != nil || status != 0 || out.String() != "two" {
		t.Fatalf("%d %q, %v", status, out.String(), err)
	}
}

func TestExecSocketEndsACommandNobodyWaitsFor(t *testing.T) {
	root := serve(t, agent(t))
	mark := filepath.Join(t.TempDir(), "pid")
	if _, err := Exec(root, time.Second, "/bin/sh", "-c", `echo $$ >"$1"; exec sleep 30`, "sh", mark); err == nil {
		t.Fatal("did not time out")
	}
	data, err := os.ReadFile(mark)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	waitUntilGone(t, pid)
}

type failedInput struct{ err error }

func (f failedInput) Read([]byte) (int, error) { return 0, f.err }

func TestSessionAbortsOnInputReadError(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	_ = client.SetDeadline(time.Now().Add(2 * time.Second))
	aborted := make(chan error, 1)
	go func() {
		var request Request
		if err := json.NewDecoder(server).Decode(&request); err != nil {
			aborted <- err
			return
		}
		_, err := server.Read(make([]byte, 1))
		aborted <- err
	}()
	inputErr := errors.New("file read failed")
	if _, err := Run(client, sh("cat"), failedInput{inputErr}, io.Discard, io.Discard); !errors.Is(err, inputErr) {
		t.Fatalf("got %v, want %v", err, inputErr)
	}
	if err := <-aborted; err != io.EOF {
		t.Fatalf("session sent data instead of disconnecting: %v", err)
	}
}

func TestSessionKeepsExitStatusWhenGuestStopsReading(t *testing.T) {
	status, _, _ := session(t, sh("exec 0<&-; exit 19"), strings.NewReader(strings.Repeat("x", 8<<20)))
	if status != 19 {
		t.Fatalf("got exit %d", status)
	}
}

func TestDisconnectWhileInputIsBackpressured(t *testing.T) {
	conn, err := agent(t)()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	read, write := io.Pipe()
	defer read.Close()
	defer write.Close()
	go func() {
		_, err := Run(conn, sh("echo $$; exec sleep 30"),
			strings.NewReader(strings.Repeat("x", 8<<20)), write, io.Discard)
		_ = write.CloseWithError(err)
	}()
	pid := readSessionPID(t, read)
	// Once the input deadline expires, the agent has stopped draining the socket.
	<-time.After(5 * time.Second)
	_ = conn.Close()
	waitUntilGone(t, pid)
}

func TestDisconnectKillsDescendantsThatIgnoreHangup(t *testing.T) {
	conn, err := agent(t)()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	read, write := io.Pipe()
	defer read.Close()
	defer write.Close()
	go func() {
		_, err := Run(conn, sh("trap '' HUP; sleep 30 & echo $!; trap - HUP; wait"), nil, write, io.Discard)
		_ = write.CloseWithError(err)
	}()
	pid := readSessionPID(t, read)
	_ = conn.Close()
	waitUntilGone(t, pid)
}

func readSessionPID(t *testing.T, read io.Reader) int {
	t.Helper()
	var pid int
	if _, err := fmt.Fscan(read, &pid); err != nil || pid <= 0 {
		t.Fatalf("session PID %d: %v", pid, err)
	}
	return pid
}

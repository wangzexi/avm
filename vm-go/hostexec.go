//go:build darwin && arm64

package main

import (
	"bufio"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"regexp"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// `avm host` in the guest is one TCP connection to this Mac per command, which
// carries the command's input and output as frames, so it behaves as if the
// command ran here: input and output stream in both directions, there is no
// time or size limit, a terminal can be asked for, and the exit status comes
// back. HTTP could not do this: a request has one body and one reply.
//
// A frame is one byte of kind, a big-endian uint32 length and the payload.
const (
	// Guest to host.
	frameHello  = 'H' // JSON helloRequest, always first
	frameStdin  = 'I'
	frameEOF    = 'E' // stdin is finished (ignored with a terminal)
	frameSignal = 'S' // INT, TERM, HUP or QUIT, for the command's process group
	frameResize = 'W' // rows and cols, two big-endian uint16s
	// Host to guest.
	frameStdout = 'O'
	frameStderr = 'R'
	frameExit   = 'X' // big-endian uint32 status, ends the session
	frameError  = 'M' // a message for the user, ends the session

	maxFrame      = 64 << 10
	maxHelloFrame = 1 << 20
	// What is left running after the command ends must not hold the reply.
	outputGrace = 2 * time.Second
	// How long a command gets to shut down after the guest hangs up.
	hangupGrace = 2 * time.Second
	stdinQueue  = 64
)

type helloRequest struct {
	Token string   `json:"token"`
	Argv  []string `json:"argv"`
	TTY   *struct {
		Rows uint16 `json:"rows"`
		Cols uint16 `json:"cols"`
	} `json:"tty"`
	Term string `json:"term"`
}

var safeTerm = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)

var signalNames = map[string]syscall.Signal{
	"INT": syscall.SIGINT, "TERM": syscall.SIGTERM, "HUP": syscall.SIGHUP, "QUIT": syscall.SIGQUIT,
}

type frameWriter struct {
	mu   sync.Mutex
	conn net.Conn
}

// send splits long payloads so no frame is over maxFrame. A writer is shared by
// the output of the command and by the messages of the server.
func (w *frameWriter) send(kind byte, payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for first := true; first || len(payload) > 0; first = false {
		chunk := payload[:min(len(payload), maxFrame)]
		payload = payload[len(chunk):]
		header := [5]byte{kind}
		binary.BigEndian.PutUint32(header[1:], uint32(len(chunk)))
		if _, err := w.conn.Write(append(header[:], chunk...)); err != nil {
			return err
		}
	}
	return nil
}

func readFrame(r io.Reader, limit uint32) (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(header[1:])
	if length > limit {
		return 0, nil, errors.New("frame too long")
	}
	payload := make([]byte, length)
	_, err := io.ReadFull(r, payload)
	return header[0], payload, err
}

// serveHostExec answers every connection on the listener until it is closed.
func serveHostExec(root, token string, listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go handleHostExec(root, token, conn)
	}
}

func handleHostExec(root, token string, conn net.Conn) {
	defer conn.Close()
	out := &frameWriter{conn: conn}
	reader := bufio.NewReaderSize(conn, 128<<10)
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	kind, payload, err := readFrame(reader, maxHelloFrame)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil || kind != frameHello {
		return
	}
	var request helloRequest
	if json.Unmarshal(payload, &request) != nil || len(request.Argv) == 0 {
		_ = out.send(frameError, []byte("avm: 请求无效\n"))
		return
	}
	if subtle.ConstantTimeCompare([]byte(request.Token), []byte(token)) != 1 {
		_ = out.send(frameError, []byte("avm: 口令不对\n"))
		return
	}
	if !loadPreferences(root).GuestShell {
		_ = out.send(frameError, []byte("avm: 主电脑没有允许子电脑运行命令\n"))
		return
	}
	runHostSession(root, conn, reader, out, request)
}

func runHostSession(root string, conn net.Conn, reader *bufio.Reader, out *frameWriter, request helloRequest) {
	fail := func(err error) { _ = out.send(frameError, []byte("avm: "+err.Error()+"\n")) }
	command := exec.Command("/bin/zsh", shellArgs(request.Argv)...)
	command.Dir, _ = os.UserHomeDir()

	var master *os.File       // the terminal, when one was asked for
	var stdin io.WriteCloser  // where the command's input goes
	var streams []*outputPipe // what the command writes
	var childEnds []*os.File  // closed here once the command has them
	if request.TTY != nil {
		var slave *os.File
		var err error
		master, slave, err = openTerminal(request.TTY.Rows, request.TTY.Cols)
		if err != nil {
			fail(err)
			return
		}
		defer master.Close()
		command.Stdin, command.Stdout, command.Stderr = slave, slave, slave
		command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
		if safeTerm.MatchString(request.Term) {
			command.Env = append(os.Environ(), "TERM="+request.Term)
		}
		childEnds = []*os.File{slave}
		stdin = master
		streams = []*outputPipe{{master: master, kind: frameStdout}}
	} else {
		inRead, inWrite, err := os.Pipe()
		if err != nil {
			fail(err)
			return
		}
		outRead, outWrite, err1 := os.Pipe()
		errRead, errWrite, err2 := os.Pipe()
		if err1 != nil || err2 != nil {
			fail(errors.Join(err1, err2))
			return
		}
		command.Stdin, command.Stdout, command.Stderr = inRead, outWrite, errWrite
		command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		childEnds = []*os.File{inRead, outWrite, errWrite}
		stdin = inWrite
		streams = []*outputPipe{{file: outRead, kind: frameStdout}, {file: errRead, kind: frameStderr}}
	}
	err := command.Start()
	for _, f := range childEnds {
		f.Close()
	}
	if err != nil {
		fail(err)
		return
	}
	group := command.Process.Pid // the command leads its own group (or session)
	signalGroup := func(signal syscall.Signal) { _ = syscall.Kill(-group, signal) }

	done := make(chan struct{})
	revoke := sync.OnceFunc(func() {
		// 即使子电脑停止读取，也必须在有限时间内结束已撤销授权的命令。
		_ = conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
		_ = out.send(frameError, []byte("avm: 主电脑关闭了「运行命令」，命令已终止\n"))
		signalGroup(syscall.SIGKILL)
	})
	var finished sync.WaitGroup
	for _, stream := range streams {
		finished.Add(1)
		go func() {
			defer finished.Done()
			if err := stream.pump(out, done); err != nil {
				signalGroup(syscall.SIGHUP)
			}
		}()
	}

	// Input waits in a queue so a command that is slow to read it does not stop
	// the server from hearing signals, hang-ups and resizes.
	queue := make(chan []byte, stdinQueue)
	go func() {
		for {
			select {
			case chunk, ok := <-queue:
				if !ok {
					if master == nil {
						stdin.Close()
					}
					return
				}
				// Once the command stops reading, the rest is thrown away.
				_, _ = stdin.Write(chunk)
			case <-done:
				return
			}
		}
	}()
	var hungUp atomic.Bool
	inputEnded := make(chan struct{})
	go func() {
		defer close(inputEnded)
		defer func() {
			select {
			case <-done: // the command is gone, and its group number may not be ours any more
				return
			default:
			}
			if !hungUp.Load() {
				return
			}
			signalGroup(syscall.SIGHUP)
			select {
			case <-done:
			case <-time.After(hangupGrace):
				signalGroup(syscall.SIGKILL)
			}
		}()
		closed := false
		for {
			kind, payload, err := readFrame(reader, maxFrame)
			if err != nil {
				hungUp.Store(true)
				if !closed {
					close(queue)
				}
				return
			}
			if !loadPreferences(root).GuestShell {
				revoke()
				return
			}
			switch kind {
			case frameStdin:
				if closed {
					continue
				}
				// After the session is over what comes is read and dropped, so
				// the connection can end without a reset.
				select {
				case queue <- payload:
				case <-done:
				}
			case frameEOF:
				if !closed && master == nil {
					closed = true
					close(queue)
				}
			case frameSignal:
				if signal, ok := signalNames[string(payload)]; ok {
					signalGroup(signal)
				}
			case frameResize:
				if master != nil && len(payload) == 4 {
					size := unix.Winsize{Row: binary.BigEndian.Uint16(payload), Col: binary.BigEndian.Uint16(payload[2:])}
					_ = unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &size)
				}
			}
		}
	}()
	// 空闲连接没有输入帧，也要撤销正在运行的命令。
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(time.Second):
				if !loadPreferences(root).GuestShell {
					revoke()
					return
				}
			}
		}
	}()

	waitErr := command.Wait()
	status := 0
	if state := command.ProcessState; state != nil {
		if wait, ok := state.Sys().(syscall.WaitStatus); ok && wait.Signaled() {
			status = 128 + int(wait.Signal())
		} else {
			status = state.ExitCode()
		}
	} else if waitErr != nil {
		status = 1
	}
	drained := make(chan struct{})
	go func() { finished.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-time.After(outputGrace):
	}
	close(done)
	for _, stream := range streams {
		stream.close()
	}
	if master == nil {
		stdin.Close()
	}
	var code [4]byte
	binary.BigEndian.PutUint32(code[:], uint32(status))
	_ = out.send(frameExit, code[:])
	// Closing with unread input would reset the connection and could take the
	// status with it, so say that nothing more is coming and let the guest hang up.
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.CloseWrite()
		_ = conn.SetReadDeadline(time.Now().Add(outputGrace))
		<-inputEnded
	}
}

// outputPipe is one thing the command writes: a pipe, or the terminal.
type outputPipe struct {
	file   *os.File
	master *os.File
	kind   byte
	closed atomic.Bool
}

func (p *outputPipe) close() {
	p.closed.Store(true)
	if p.file != nil {
		p.file.Close()
	}
}

// pump forwards output as it appears. It stops at the end of the output, at an
// error, or when the session is over. Waiting for the guest to take a frame is
// what holds the command back when the guest reads slowly.
func (p *outputPipe) pump(out *frameWriter, done <-chan struct{}) error {
	buffer := make([]byte, maxFrame)
	for {
		var n int
		var err error
		if p.master != nil {
			n, err = readTerminal(p.master, buffer, done)
		} else {
			n, err = p.file.Read(buffer)
		}
		if n > 0 {
			if sendErr := out.send(p.kind, buffer[:n]); sendErr != nil {
				return sendErr
			}
		}
		if err != nil {
			return nil
		}
	}
}

// readTerminal reads from a terminal's master side, which reports the end of
// the output by an error and is not one to wake a Close, so it looks at the
// session now and then.
func readTerminal(master *os.File, buffer []byte, done <-chan struct{}) (int, error) {
	fd := int(master.Fd())
	for {
		select {
		case <-done:
			return 0, io.EOF
		default:
		}
		var readable unix.FdSet
		readable.Set(fd)
		timeout := unix.NsecToTimeval(int64(200 * time.Millisecond))
		ready, err := unix.Select(fd+1, &readable, nil, nil, &timeout)
		if err == unix.EINTR || (err == nil && ready == 0) {
			continue
		}
		if err != nil {
			return 0, err
		}
		n, err := unix.Read(fd, buffer)
		if err == unix.EINTR || err == unix.EAGAIN {
			continue
		}
		if err != nil || n == 0 {
			return 0, io.EOF
		}
		return n, nil
	}
}

// openTerminal makes a pseudo-terminal of the given size. The Go standard
// library has none, and one is only a few calls on macOS.
func openTerminal(rows, cols uint16) (master, slave *os.File, err error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("opening a terminal: %w", err)
	}
	master = os.NewFile(uintptr(fd), "/dev/ptmx")
	defer func() {
		if err != nil {
			master.Close()
		}
	}()
	if err = unix.IoctlSetInt(fd, unix.TIOCPTYGRANT, 0); err != nil {
		return nil, nil, fmt.Errorf("opening a terminal (grant): %w", err)
	}
	if err = unix.IoctlSetInt(fd, unix.TIOCPTYUNLK, 0); err != nil {
		return nil, nil, fmt.Errorf("opening a terminal (unlock): %w", err)
	}
	var name [128]byte
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
		err = fmt.Errorf("opening a terminal (name): %w", errno)
		return nil, nil, err
	}
	path := unix.ByteSliceToString(name[:])
	slave, err = os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("opening a terminal: %w", err)
	}
	// macOS refuses a size until the other end is open.
	size := unix.Winsize{Row: rows, Col: cols}
	if rows == 0 || cols == 0 {
		size = unix.Winsize{Row: 24, Col: 80}
	}
	if err = unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &size); err != nil {
		slave.Close()
		return nil, nil, fmt.Errorf("opening a terminal (size): %w", err)
	}
	return master, slave, nil
}

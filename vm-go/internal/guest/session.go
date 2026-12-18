package guest

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"time"

	"local.avm/vm/internal/localunix"
)

// The protocol is described in app/Sources/avm-agent/Session.swift.

// Port is where the agent carries one process per connection.
const Port = 4050

// Window is the size of a terminal.
type Window struct {
	Rows uint16 `json:"rows"`
	Cols uint16 `json:"cols"`
}

// Request says what a session runs.
type Request struct {
	Argv []string `json:"argv"`
	// TTY asks for a terminal of this size.
	TTY *Window `json:"tty,omitempty"`
}

func writeFrame(w io.Writer, kind byte, payload []byte) error {
	frame := binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(payload)))
	_, err := w.Write(append(frame, payload...))
	return err
}

// Run carries one session over conn until the process exits, and returns its
// status. Closing conn ends the process.
func Run(conn io.ReadWriteCloser, request Request, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	line, err := json.Marshal(request)
	if err != nil {
		return 0, err
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return 0, err
	}
	type inputFailure struct {
		err  error
		read bool
	}
	failed := make(chan inputFailure, 1)
	inputError := func(exit bool, err error) error {
		select {
		case failure := <-failed:
			if failure.read || !exit {
				return failure.err
			}
		default:
		}
		return err
	}
	var header [5]byte
	go func() {
		piece := make([]byte, 32<<10)
		for stdin != nil {
			n, err := stdin.Read(piece)
			if err != nil && !errors.Is(err, io.EOF) {
				failed <- inputFailure{fmt.Errorf("读取标准输入: %w", err), true}
				_ = conn.Close()
				return
			}
			if n > 0 {
				if err := writeFrame(conn, 'i', piece[:n]); err != nil {
					failed <- inputFailure{err, false}
					return
				}
			}
			if err != nil {
				break
			}
		}
		if err := writeFrame(conn, 'e', nil); err != nil {
			failed <- inputFailure{err, false}
		}
	}()
	for {
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return 0, inputError(false, fmt.Errorf("与子电脑的连接断开：%w", err))
		}
		size := int64(binary.BigEndian.Uint32(header[1:]))
		to := io.Discard
		switch header[0] {
		case 'o':
			to = stdout
		case 'r':
			to = stderr
		case 'x':
			var status uint32
			err := binary.Read(conn, binary.BigEndian, &status)
			return int(status), inputError(err == nil, err)
		}
		if _, err := io.CopyN(to, conn, size); err != nil {
			return 0, inputError(false, err)
		}
	}
}

// Stream runs a session in the guest of the profile at root.
func Stream(root string, request Request, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	conn, err := dialProfile(root)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	return Run(conn, request, stdin, stdout, stderr)
}

func dialProfile(root string) (net.Conn, error) {
	address, cleanup, err := localunix.Path(filepath.Join(root, "exec.sock"), false)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	return net.DialTimeout("unix", address, 2*time.Second)
}

// Serve joins one connection to exec.sock to a session in the guest. Either side
// closing ends both, so a client that stops waiting takes its command with it.
func Serve(client net.Conn, dial func() (net.Conn, error)) error {
	conn, err := dial()
	if err != nil {
		return err
	}
	defer conn.Close()
	go func() {
		_, _ = io.Copy(conn, client)
		_ = conn.Close()
	}()
	_, _ = io.Copy(client, conn)
	return nil
}

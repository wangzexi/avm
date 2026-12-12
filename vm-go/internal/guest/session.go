package guest

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"time"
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
func Run(conn io.ReadWriter, request Request, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	line, err := json.Marshal(request)
	if err != nil {
		return 0, err
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		return 0, err
	}
	var header [5]byte
	go func() {
		piece := make([]byte, 32<<10)
		for stdin != nil {
			n, err := stdin.Read(piece)
			if n > 0 && writeFrame(conn, 'i', piece[:n]) != nil {
				return
			}
			if err != nil {
				break
			}
		}
		_ = writeFrame(conn, 'e', nil)
	}()
	for {
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return 0, fmt.Errorf("和来宾的连接断了: %w", err)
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
			return int(status), err
		}
		if _, err := io.CopyN(to, conn, size); err != nil {
			return 0, err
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
	return net.DialTimeout("unix", filepath.Join(root, "exec.sock"), 2*time.Second)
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

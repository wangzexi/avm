// Package guest runs commands in the VM, on the host through the profile's
// exec.sock.
package guest

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// maxOutput bounds what Exec may keep in the host's memory.
const maxOutput = 8 << 20

const (
	SSHPort           = 22
	ScreenSharingPort = 5900
)

type Reply struct {
	Status int
	Output []byte
}

// 只通过 Write 接收数据，避免 io.Copy 绕过大小检查。
type capped struct{ buffer bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if len(p) > maxOutput-c.buffer.Len() {
		return 0, errors.New("命令输出超过大小限制")
	}
	return c.buffer.Write(p)
}

func (c *capped) Bytes() []byte { return c.buffer.Bytes() }

// Exec runs argv in the guest of the profile at root and returns its combined
// output. A zero timeout waits for as long as the command takes.
func Exec(root string, timeout time.Duration, argv ...string) (Reply, error) {
	conn, err := dialProfile(root)
	if err != nil {
		return Reply{}, err
	}
	defer conn.Close()
	return Collect(conn, timeout, argv...)
}

// Collect is Exec over a connection already made.
func Collect(conn net.Conn, timeout time.Duration, argv ...string) (Reply, error) {
	var reply Reply
	if timeout > 0 {
		if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
			return reply, err
		}
	}
	var output capped
	status, err := Run(conn, Request{Argv: argv}, nil, &output, &output)
	reply.Status, reply.Output = status, output.Bytes()
	return reply, err
}

// Pipe runs argv in the guest with stdin and stdout connected to the caller. A
// non-zero status is an error carrying what the command wrote to stderr.
func Pipe(root string, timeout time.Duration, stdin io.Reader, stdout io.Writer, argv ...string) error {
	conn, err := dialProfile(root)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	return pipe(conn, stdin, stdout, argv...)
}

func pipe(conn io.ReadWriteCloser, stdin io.Reader, stdout io.Writer, argv ...string) error {
	var stderr capped
	status, err := Run(conn, Request{Argv: argv}, stdin, stdout, &stderr)
	if err == nil && status != 0 {
		err = fmt.Errorf("exit status %d: %s", status, bytes.TrimSpace(stderr.Bytes()))
	}
	return err
}

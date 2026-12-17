package guest

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

const outputLimit = 8 << 20

func outputSession(frames func(io.Writer) error) net.Conn {
	client, peer := net.Pipe()
	go func() {
		defer peer.Close()
		input := bufio.NewReader(peer)
		if _, err := input.ReadString('\n'); err != nil {
			return
		}
		if _, err := io.CopyN(io.Discard, input, 5); err != nil {
			return
		}
		_ = frames(peer)
	}()
	return client
}

func writeOutput(w io.Writer, kind byte, size int) error {
	payload := bytes.Repeat([]byte("a"), 32<<10)
	for size > 0 {
		n := min(size, len(payload))
		if err := writeFrame(w, kind, payload[:n]); err != nil {
			return err
		}
		size -= n
	}
	return nil
}

func TestCollectCapsCombinedOutput(t *testing.T) {
	for _, extra := range []int{0, 1} {
		t.Run(fmt.Sprintf("extra_%d", extra), func(t *testing.T) {
			conn := outputSession(func(w io.Writer) error {
				if err := writeOutput(w, 'o', outputLimit/2); err != nil {
					return err
				}
				if err := writeOutput(w, 'r', outputLimit/2+extra); err != nil {
					return err
				}
				return writeFrame(w, 'x', binary.BigEndian.AppendUint32(nil, 7))
			})
			defer conn.Close()
			reply, err := Collect(conn, 5*time.Second, "/bin/false")
			if extra == 0 && (err != nil || reply.Status != 7) {
				t.Fatalf("Collect status = %d, error = %v", reply.Status, err)
			}
			if extra != 0 && (err == nil || err.Error() != "命令输出超过大小限制") {
				t.Fatalf("Collect accepted excess output: %v", err)
			}
			if len(reply.Output) != outputLimit {
				t.Fatalf("Collect returned %d bytes, want %d", len(reply.Output), outputLimit)
			}
		})
	}
}

func TestPipeCapsStderr(t *testing.T) {
	for _, extra := range []int{0, 1} {
		t.Run(fmt.Sprintf("extra_%d", extra), func(t *testing.T) {
			conn := outputSession(func(w io.Writer) error {
				if err := writeOutput(w, 'o', outputLimit+1); err != nil {
					return err
				}
				if err := writeOutput(w, 'r', outputLimit+extra); err != nil {
					return err
				}
				return writeFrame(w, 'x', binary.BigEndian.AppendUint32(nil, 7))
			})
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var stdout bytes.Buffer
			err := pipe(conn, nil, &stdout, "/bin/false")
			if stdout.Len() != outputLimit+1 {
				t.Fatalf("stdout length = %d, error = %.80v", stdout.Len(), err)
			}
			if extra != 0 {
				if err == nil || err.Error() != "命令输出超过大小限制" {
					t.Fatalf("Pipe accepted excess stderr: %v", err)
				}
			} else {
				const prefix = "exit status 7: "
				if err == nil || !strings.HasPrefix(err.Error(), prefix) || len(err.Error()) != len(prefix)+outputLimit {
					t.Fatalf("Pipe did not retain stderr at the limit: %.80v", err)
				}
			}
		})
	}
}

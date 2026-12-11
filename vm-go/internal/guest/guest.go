// Package guest runs commands in the VM through the profile's exec.sock.
package guest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"time"
)

// maxRequest is the frame limit of the guest agent's command channel.
const maxRequest = 65536

type Reply struct {
	Status int
	Output []byte
}

// Exec runs argv in the guest of the profile at root. A zero timeout waits for
// as long as the command takes.
func Exec(root string, timeout time.Duration, argv ...string) (Reply, error) {
	var reply Reply
	request, err := json.Marshal(argv)
	if err != nil {
		return reply, err
	}
	if len(request)+1 > maxRequest {
		return reply, errors.New("命令超过来宾请求大小限制")
	}
	conn, err := net.DialTimeout("unix", filepath.Join(root, "exec.sock"), 2*time.Second)
	if err != nil {
		return reply, err
	}
	defer conn.Close()
	if timeout > 0 {
		if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
			return reply, err
		}
	}
	if _, err := conn.Write(append(request, '\n')); err != nil {
		return reply, err
	}
	if err := json.NewDecoder(conn).Decode(&reply); err != nil {
		return reply, fmt.Errorf("读取来宾响应: %w", err)
	}
	return reply, nil
}

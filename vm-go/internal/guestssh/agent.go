package guestssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh/agent"

	"local.avm/vm/internal/localunix"
)

const socketName = "agent.sock"

func Start(root, home, executable, user string, key ed25519.PrivateKey) (func(), error) {
	dir := filepath.Join(root, "ssh")
	socket := filepath.Join(dir, socketName)
	if info, err := os.Lstat(socket); err == nil {
		// 子电脑进程持有 profile 锁，旧套接字只可能来自上次异常退出。
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("SSH agent 路径上不是套接字")
		}
		if err := os.Remove(socket); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// OpenSSH 会对 IdentityAgent 和 IdentityFile 展开环境变量。
	address, cleanup, err := localunix.Path(socket, strings.Contains(socket, "${"))
	if err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
	if err != nil {
		cleanup()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	stop := sync.OnceFunc(func() {
		cancel()
		_ = listener.Close()
		cleanup()
	})
	keep := false
	defer func() {
		if !keep {
			stop()
		}
	}()
	if err := os.Chmod(socket, 0600); err != nil {
		return nil, err
	}
	if err := writeFile(filepath.Join(dir, publicKeyName), PublicKey(key), 0600); err != nil {
		return nil, err
	}
	data, err := config(root, home, executable, user, address)
	if err != nil {
		return nil, err
	}
	identities := agent.NewKeyring()
	if err := identities.Add(agent.AddedKey{PrivateKey: key, Comment: "avm"}); err != nil {
		return nil, err
	}
	if err := writeFile(ConfigPath(root), data, 0600); err != nil {
		return nil, err
	}
	go func() {
		for {
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			go func() {
				abort := context.AfterFunc(ctx, func() { _ = conn.Close() })
				defer abort()
				defer conn.Close()
				_ = serveAgent(conn, identities, func() bool { return ctx.Err() == nil && Enabled(root) })
			}()
		}
	}()
	keep = true
	return stop, nil
}

const (
	agentFailure           = 5
	agentRequestIdentities = 11
	agentSignRequest       = 13
	maxAgentRequest        = 1 << 20
)

func serveAgent(conn io.ReadWriter, identities agent.Agent, enabled func() bool) error {
	var header [4]byte
	for {
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return err
		}
		n := binary.BigEndian.Uint32(header[:])
		if n == 0 || n > maxAgentRequest {
			return errors.New("SSH agent 请求长度无效")
		}
		request := make([]byte, n)
		if _, err := io.ReadFull(conn, request); err != nil {
			return err
		}
		// 库也接受旧协议和管理请求，AVM 只把两种获准请求交给它。
		switch {
		case request[0] == agentRequestIdentities && n == 1,
			request[0] == agentSignRequest && enabled():
			reader := io.MultiReader(bytes.NewReader(header[:]), bytes.NewReader(request))
			stream := struct {
				io.Reader
				io.Writer
			}{reader, conn}
			if err := agent.ServeAgent(identities, stream); !errors.Is(err, io.EOF) {
				return err
			}
		default:
			if _, err := conn.Write([]byte{0, 0, 0, 1, agentFailure}); err != nil {
				return err
			}
		}
	}
}

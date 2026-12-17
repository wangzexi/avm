package main

import (
	"errors"
	"os"
	"os/exec"
	"sync"

	"local.avm/vm/internal/profile"
)

// 启动器先等子进程退出，再决定是否接续首次配置。管道关闭也能通知子进程启动器已经消失。
type childProcess struct {
	mu       sync.Mutex
	control  *os.File
	done     chan struct{}
	stopping bool
}

func (p *childProcess) start(command func() *exec.Cmd) (*exec.Cmd, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopping {
		return nil, nil
	}
	cmd, err := p.startChild(command)
	if err == nil {
		p.done = make(chan struct{})
	}
	return cmd, err
}

func (p *childProcess) startChild(command func() *exec.Cmd) (*exec.Cmd, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer read.Close()
	cmd := command()
	cmd.Args = append(cmd.Args, "-launcher-control")
	cmd.ExtraFiles = append(cmd.ExtraFiles, read)
	if err := cmd.Start(); err != nil {
		_ = write.Close()
		return nil, err
	}
	p.control = write
	return cmd, nil
}

func (p *childProcess) wait(cmd *exec.Cmd, again func() *exec.Cmd) error {
	for {
		err := cmd.Wait()
		p.mu.Lock()
		_ = p.control.Close()
		p.control = nil
		var exit *exec.ExitError
		if !p.stopping && errors.As(err, &exit) && exit.ExitCode() == profile.RestartStatus {
			cmd, err = p.startChild(again)
			if err == nil {
				p.mu.Unlock()
				continue
			}
		}
		close(p.done)
		p.done = nil
		p.mu.Unlock()
		return err
	}
}

func (p *childProcess) requestQuit() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.control == nil {
		return false
	}
	_, _ = p.control.Write([]byte{'q'})
	return true
}

func (p *childProcess) stop() {
	p.mu.Lock()
	p.stopping = true
	if p.control != nil {
		_ = p.control.Close()
	}
	done := p.done
	p.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (p *childProcess) isStopping() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopping
}

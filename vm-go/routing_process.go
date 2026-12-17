//go:build darwin && arm64

package main

/*
#include "desktop.h"
*/
import "C"

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/cgo"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type routingProcess struct {
	mu     sync.Mutex
	pid    int
	cancel context.CancelFunc
	done   chan struct{}
	closed bool
}

func routingArgs(opts options) []string {
	args := []string{"-network", "-attached", "-root", opts.root}
	if opts.gateway != "" {
		args = append(args, "-gateway", opts.gateway)
	}
	if opts.proxy != "" {
		args = append(args, "-proxy", opts.proxy)
	}
	return args
}

func (p *routingProcess) open(opts options) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	if p.pid != 0 {
		C.avmActivateProcess(C.int(p.pid))
		return nil
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, filepath.Join(filepath.Dir(executable), "avm-network"), routingArgs(opts)...)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	// 给设置进程时间回收正在试测的网关。窗口事件循环失去响应时仍能退出。
	cmd.WaitDelay = 3 * time.Second
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return err
	}
	done := make(chan struct{})
	p.pid, p.cancel, p.done = cmd.Process.Pid, cancel, done
	go func() {
		_ = cmd.Wait()
		cancel()
		p.mu.Lock()
		p.pid, p.cancel, p.done = 0, nil, nil
		close(done)
		p.mu.Unlock()
	}()
	return nil
}

func (p *routingProcess) stop() {
	p.mu.Lock()
	p.closed = true
	cancel, done := p.cancel, p.done
	p.mu.Unlock()
	if done != nil {
		cancel()
		<-done
	}
}

// 窗口关闭时要等待试测或校验用的网关退出。
type windowProcesses struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	closed  bool
	running sync.WaitGroup
}

func (p *windowProcesses) start(work func(context.Context)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	ctx := p.contextLocked()
	p.running.Add(1)
	go func() {
		defer p.running.Done()
		work(ctx)
	}()
}

func (p *windowProcesses) contextLocked() context.Context {
	if p.ctx == nil {
		p.ctx, p.cancel = context.WithCancel(context.Background())
	}
	return p.ctx
}

func (p *windowProcesses) run(timeout time.Duration, program string, args ...string) ([]byte, error) {
	return p.runContext(context.Background(), timeout, program, args...)
}

func (p *windowProcesses) runContext(parent context.Context, timeout time.Duration, program string, args ...string) ([]byte, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, context.Canceled
	}
	if deadline, ok := parent.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	ctx, cancel := context.WithTimeout(p.contextLocked(), timeout)
	stop := context.AfterFunc(parent, cancel)
	p.running.Add(1)
	p.mu.Unlock()
	defer p.running.Done()
	defer cancel()
	defer stop()
	output, err := exec.CommandContext(ctx, program, args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		output = append(output, exit.Stderr...)
	}
	if ctx.Err() != nil {
		return output, ctx.Err()
	}
	return output, err
}

func (p *windowProcesses) stop() {
	p.mu.Lock()
	p.closed = true
	if p.cancel != nil {
		p.cancel()
	}
	p.mu.Unlock()
	p.running.Wait()
}

type routingActions struct {
	window *routingWindow
	parent int
	quit   context.CancelFunc
	openVM atomic.Bool
}

func (r *routingActions) handle(action int, input string) error {
	switch action {
	case C.avmActionRequestQuit, C.avmActionShutdown:
		if r.parent > 1 && os.Getppid() == r.parent {
			if action == C.avmActionRequestQuit {
				return syscall.Kill(r.parent, syscall.SIGUSR1)
			}
			_ = syscall.Kill(r.parent, syscall.SIGTERM)
		}
		r.quit()
	case C.avmActionCloseSettings:
		r.quit()
	case C.avmActionOpenGuest:
		if r.window.firstRun {
			r.openVM.Store(true)
			r.quit()
		}
	default:
		return r.window.handle(action, input)
	}
	return nil
}

var errOpenGuest = errors.New("open the newly created guest")

func runRouting(opts options, attached, firstRun bool) error {
	quit, stop, requests, release := quitControl(opts.launched)
	defer release()
	config := opts.proxy
	if config == "" {
		config = filepath.Join(opts.root, "singbox.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	work, cancelWork := context.WithCancel(quit)
	defer cancelWork()
	window := &routingWindow{root: opts.root, gateway: opts.gateway, config: config, home: home, attached: attached, firstRun: firstRun,
		processes: windowProcesses{ctx: work, cancel: cancelWork}}
	actions := &routingActions{window: window, quit: stop}
	if attached {
		actions.parent = os.Getppid()
		go func() {
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for actions.parent > 1 && os.Getppid() == actions.parent {
				select {
				case <-quit.Done():
					return
				case <-tick.C:
				}
			}
			stop()
		}()
	}
	handle := cgo.NewHandle(actionHandler(actions))
	defer handle.Delete()
	inDock := C.int(0)
	if firstRun {
		inDock = 1
	}
	finished := make(chan struct{})
	go func() {
		for quit.Err() == nil {
			select {
			case <-requests:
				_ = actions.handle(C.avmActionRequestQuit, "")
			case <-quit.Done():
			}
		}
		window.stopCreating(true)
		window.processes.stop()
		close(finished)
		C.avmDesktopStop()
	}()
	C.avmRoutingRun(C.uintptr_t(handle), inDock)
	stop()
	<-finished
	if actions.openVM.Load() {
		return errOpenGuest
	}
	return nil
}

//go:build darwin && arm64

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	vz "github.com/Code-Hex/vz/v4"
)

type fakeShutdownVM struct {
	state      atomic.Int32
	requests   int
	forced     atomic.Int32
	accepts    bool
	stopFailed bool
}

func (v *fakeShutdownVM) State() vz.VirtualMachineState {
	return vz.VirtualMachineState(v.state.Load())
}
func (v *fakeShutdownVM) CanRequestStop() bool { return true }
func (v *fakeShutdownVM) RequestStop() (bool, error) {
	v.requests++
	return v.accepts, nil
}
func (v *fakeShutdownVM) Stop() error {
	v.forced.Add(1)
	if v.stopFailed {
		return fmt.Errorf("test stop failure")
	}
	v.state.Store(int32(vz.VirtualMachineStateStopped))
	return nil
}

func TestGuestExit(t *testing.T) {
	for _, tt := range []struct {
		name               string
		stopped, restart   bool
		cancelDuringWait   bool
		cleanAfter         time.Duration
		wantClean          bool
		wantRestart        bool
		wantResume         bool
		wantForce          bool
		wantAgent, failure bool
	}{
		{name: "already stopped", stopped: true, wantClean: true},
		{name: "power button", cleanAfter: powerButtonWait, wantClean: true},
		{name: "agent fallback", cleanAfter: agentStopWait, wantClean: true, wantAgent: true},
		{name: "forced on timeout", wantForce: true, wantAgent: true},
		{name: "failed force is logged", wantForce: true, wantAgent: true, failure: true},
		{name: "first login restarts after graceful stop", restart: true, cleanAfter: powerButtonWait, wantClean: true, wantRestart: true},
		{name: "first login timeout keeps running", restart: true, wantAgent: true, wantClean: true, wantResume: true},
		{name: "quit wins over first login restart", restart: true, cancelDuringWait: true, cleanAfter: powerButtonWait, wantClean: true},
		{name: "quit during first login timeout forces stop", restart: true, cancelDuringWait: true, wantForce: true, wantAgent: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, quit := context.WithCancel(context.Background())
			defer quit()
			vm := &fakeShutdownVM{accepts: true, stopFailed: tt.failure}
			if !tt.stopped {
				vm.state.Store(int32(vz.VirtualMachineStateRunning))
			}
			reboot := make(chan struct{})
			changed := make(chan vz.VirtualMachineState, 1)
			if tt.restart {
				close(reboot)
			} else {
				quit()
			}
			wait := func(duration time.Duration) bool {
				if tt.cancelDuringWait {
					quit()
				}
				if duration == tt.cleanAfter {
					vm.state.Store(int32(vz.VirtualMachineStateStopped))
					return true
				}
				return false
			}
			var progress []bool
			closing := func(active bool) {
				progress = append(progress, active)
				if !active {
					if !tt.wantResume {
						t.Error("意外恢复窗口")
					}
					// 模拟继续使用后，用户从子电脑内正常关机。
					vm.state.Store(int32(vz.VirtualMachineStateStopped))
				}
			}
			agent := make(chan struct{}, 1)
			var log bytes.Buffer
			got := waitForGuestExit(ctx, reboot, vm, changed, wait, func() { agent <- struct{}{} }, closing, &log)
			if got.clean != tt.wantClean || got.restart != tt.wantRestart || (vm.forced.Load() == 1) != tt.wantForce {
				t.Errorf("退出结果 %+v，强制关机 %d 次", got, vm.forced.Load())
			}
			var wantProgress []bool
			wantRequests := 0
			if !tt.stopped {
				wantProgress = []bool{true}
				wantRequests = 1
			}
			if tt.wantResume {
				wantProgress = append(wantProgress, false)
			}
			if !slices.Equal(progress, wantProgress) || vm.requests != wantRequests {
				t.Errorf("进度 %v，电源请求 %d 次", progress, vm.requests)
			}
			if tt.wantAgent {
				select {
				case <-agent:
				case <-time.After(time.Second):
					t.Error("没有尝试通过 Agent 关机")
				}
			}
			if tt.wantForce != strings.Contains(log.String(), "正在强制关机") ||
				tt.failure != strings.Contains(log.String(), "强制关机失败") {
				t.Errorf("日志 %q", log.String())
			}
		})
	}
}

func TestForceStopHasDeadline(t *testing.T) {
	vm := &fakeShutdownVM{}
	vm.state.Store(int32(vz.VirtualMachineStateStopping))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var log bytes.Buffer
	forceGuestStop(ctx, blockingVM{vm}, nil, &log)
	if !strings.Contains(log.String(), "强制关机超时") {
		t.Errorf("日志 %q", log.String())
	}
}

type blockingVM struct{ *fakeShutdownVM }

// 使用与关机等待不同的状态模拟框架未能完成停止。
func (v blockingVM) Stop() error { return nil }

func TestQuitControlSignals(t *testing.T) {
	if os.Getenv("AVM_TEST_QUIT_SIGNAL") == "1" {
		quit, _, requests, release := quitControl(false)
		defer release()
		fmt.Println("ready")
		select {
		case <-quit.Done():
			fmt.Println("quit")
		case <-requests:
			t.Fatal("信号不应显示确认")
		case <-time.After(3 * time.Second):
			t.Fatal("没有收到退出信号")
		}
		return
	}
	for _, sig := range []os.Signal{syscall.SIGTERM, os.Interrupt} {
		t.Run(sig.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestQuitControlSignals$")
			cmd.Env = append(os.Environ(), "AVM_TEST_QUIT_SIGNAL=1")
			output, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cmd.Wait() }()
			var message string
			if _, err := fmt.Fscan(output, &message); err != nil || message != "ready" {
				t.Fatalf("子进程没有就绪：%q %v", message, err)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if _, err := fmt.Fscan(output, &message); err != nil || message != "quit" {
				t.Fatalf("子进程没有直接进入关机：%q %v", message, err)
			}
		})
	}
}

func TestQuitControlPipe(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	quit, stop := context.WithCancel(context.Background())
	defer stop()
	requests := make(chan struct{}, 1)
	go readQuitControl(read, stop, requests)
	if _, err := write.Write([]byte{'q'}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-requests:
	case <-time.After(time.Second):
		t.Fatal("没有收到交互退出请求")
	}
	if quit.Err() != nil {
		t.Fatal("交互退出尚待用户确认")
	}
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-quit.Done():
	case <-time.After(time.Second):
		t.Fatal("启动器退出后没有直接关机")
	}
}

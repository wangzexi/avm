//go:build darwin && arm64

package main

import (
	"context"
	"fmt"
	"io"
	"time"

	vz "github.com/Code-Hex/vz/v4"
)

const (
	powerButtonWait = 4 * time.Second
	agentStopWait   = 26 * time.Second
	forceStopWait   = 5 * time.Second
)

type shutdownVM interface {
	State() vz.VirtualMachineState
	CanRequestStop() bool
	RequestStop() (bool, error)
	Stop() error
}

func guestStopped(vm shutdownVM) bool {
	state := vm.State()
	return state == vz.VirtualMachineStateStopped || state == vz.VirtualMachineStateError
}

func waitForGuestStop(ctx context.Context, vm shutdownVM, changed <-chan vz.VirtualMachineState) bool {
	for !guestStopped(vm) {
		select {
		case <-changed:
		case <-ctx.Done():
			return guestStopped(vm)
		}
	}
	return true
}

func requestGuestStop(vm shutdownVM, wait func(time.Duration) bool, agent func()) bool {
	if guestStopped(vm) {
		return true
	}
	if vm.CanRequestStop() {
		if accepted, err := vm.RequestStop(); err == nil && accepted && wait(powerButtonWait) {
			return true
		}
	}
	// 电源请求送达后，桌面也可能没有响应。仍在运行时再让 Agent 请求关机。
	if vm.State() == vz.VirtualMachineStateRunning {
		go agent()
	}
	return wait(agentStopWait)
}

func forceGuestStop(ctx context.Context, vm shutdownVM, changed <-chan vz.VirtualMachineState, log io.Writer) {
	if guestStopped(vm) {
		return
	}
	fmt.Fprintf(log, "avm-vm-go: 子电脑正常关机超时，正在强制关机（状态 %s）\n", vm.State())
	finished := make(chan error, 1)
	go func() { finished <- vm.Stop() }()
	select {
	case err := <-finished:
		if err != nil && !guestStopped(vm) {
			fmt.Fprintf(log, "avm-vm-go: 子电脑强制关机失败，退出进程以结束运行：%v\n", err)
			return
		}
	case <-ctx.Done():
	}
	if !waitForGuestStop(ctx, vm, changed) {
		fmt.Fprintf(log, "avm-vm-go: 子电脑强制关机超时，退出进程以结束运行（状态 %s）\n", vm.State())
	}
}

type guestExit struct {
	restart bool
	clean   bool
}

func waitForGuestExit(quit context.Context, restart <-chan struct{}, vm shutdownVM, changed <-chan vz.VirtualMachineState,
	wait func(time.Duration) bool, agent func(), closing func(bool), log io.Writer) guestExit {
	for !guestStopped(vm) {
		restarting := false
		select {
		case <-changed:
			continue
		case <-quit.Done():
		case <-restart:
			restart = nil
			restarting = quit.Err() == nil
		}
		closing(true)
		if requestGuestStop(vm, wait, agent) {
			clean := vm.State() == vz.VirtualMachineStateStopped
			return guestExit{clean: clean, restart: clean && restarting && quit.Err() == nil}
		}
		// 首次配置需要在关机后修改磁盘。自动重启只在正常关机成功后接续。
		if restarting && quit.Err() == nil {
			fmt.Fprintln(log, "avm-vm-go: 首次配置自动重启时正常关机超时，可继续使用子电脑")
			closing(false)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), forceStopWait)
		forceGuestStop(ctx, vm, changed, log)
		cancel()
		return guestExit{}
	}
	return guestExit{clean: vm.State() == vz.VirtualMachineStateStopped}
}

func guestStopFunctions(vm *vz.VirtualMachine, changed <-chan vz.VirtualMachineState) (func(time.Duration) bool, func()) {
	wait := func(timeout time.Duration) bool {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return waitForGuestStop(ctx, vm, changed)
	}
	agent := func() {
		// 关机开始后连接会断开。关机前收到的脚本错误才有诊断价值。
		status, output, err := guestRun(vm, []string{"/usr/bin/osascript", "-e", `tell application "System Events" to shut down`}, agentStopWait)
		if err == nil && status != 0 {
			fmt.Printf("avm-vm-go: 子电脑 Agent 未能请求关机（%d）：%s\n", status, output)
		}
	}
	return wait, agent
}

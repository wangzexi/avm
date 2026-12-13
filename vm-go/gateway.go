//go:build darwin && arm64

package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

func superviseGateway(path, config, mac, root string, nic *os.File) (func(), error) {
	reload := make(chan os.Signal, 1)
	signal.Notify(reload, syscall.SIGHUP)
	stop := make(chan struct{})
	stopped := make(chan struct{})
	var program os.FileInfo
	start := func() (*exec.Cmd, <-chan error, error) {
		program, _ = os.Stat(path)
		process := exec.Command(path, config, mac)
		process.Env = append(os.Environ(), "AVM_PROFILE_ROOT="+root)
		process.Stdin, process.Stdout, process.Stderr = nic, os.Stdout, os.Stderr
		if err := process.Start(); err != nil {
			return nil, nil, err
		}
		finished := make(chan error, 1)
		go func() { finished <- process.Wait() }()
		return process, finished, nil
	}
	process, finished, err := start()
	if err != nil {
		signal.Stop(reload)
		return nil, err
	}
	go func() {
		defer close(stopped)
		retry := time.NewTicker(time.Second)
		defer retry.Stop()
		for {
			select {
			case <-stop:
				if process != nil {
					_ = process.Process.Kill()
					<-finished
				}
				return
			case <-reload:
				fmt.Fprintln(os.Stderr, "avm-vm-go: SIGHUP, restarting gateway")
				if process != nil {
					_ = process.Process.Kill()
					<-finished
				}
				process, finished, err = start()
			case exit := <-finished:
				// Restarts were silent before, which hid an unexplained
				// gateway PID change during a live test.
				fmt.Fprintf(os.Stderr, "avm-vm-go: gateway pid %d exited (%v); restarting\n", process.Process.Pid, exit)
				process, finished = nil, nil
				continue
			case <-retry.C:
				if process != nil {
					// An update replaces the application under the running
					// guest. Only the gateway restarts; the guest is offline
					// for that moment and never routed around it.
					now, statErr := os.Stat(path)
					if statErr != nil || program == nil || os.SameFile(program, now) {
						continue
					}
					fmt.Fprintln(os.Stderr, "avm-vm-go: gateway program replaced, restarting it")
					_ = process.Process.Kill()
					<-finished
				}
				process, finished, err = start()
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "avm-vm-go: restarting gateway:", err)
			}
		}
	}()
	return func() {
		close(stop)
		<-stopped
		signal.Stop(reload)
	}, nil
}

//go:build darwin && arm64

package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// 管道读端不得传给网关或安装器，否则它们会依赖启动器的内部协议。
func quitControl(launched bool) (context.Context, context.CancelFunc, <-chan struct{}, func()) {
	signals, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	ctx, quit := context.WithCancel(signals)
	requests := make(chan struct{}, 1)
	interactive := make(chan os.Signal, 1)
	signal.Notify(interactive, syscall.SIGUSR1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-interactive:
				select {
				case requests <- struct{}{}:
				default:
				}
			}
		}
	}()
	file := (*os.File)(nil)
	if launched {
		syscall.CloseOnExec(3)
		file = os.NewFile(3, "launcher control")
		go readQuitControl(file, quit, requests)
	}
	return ctx, quit, requests, func() {
		if file != nil {
			_ = file.Close()
		}
		signal.Stop(interactive)
		stopSignals()
		quit()
	}
}

func readQuitControl(file *os.File, quit context.CancelFunc, requests chan<- struct{}) {
	var message [1]byte
	for {
		if _, err := file.Read(message[:]); err != nil {
			quit()
			return
		}
		if message[0] == 'q' {
			select {
			case requests <- struct{}{}:
			default:
			}
		}
	}
}

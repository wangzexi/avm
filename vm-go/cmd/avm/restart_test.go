package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"local.avm/vm/internal/profile"
)

func TestVMIsStartedAgainOnlyWhenItAsks(t *testing.T) {
	for _, last := range []int{0, 3} {
		var owner childProcess
		starts := 0
		command := func() *exec.Cmd {
			starts++
			status := profile.RestartStatus
			if starts == 3 {
				status = last
			}
			return exec.Command("/bin/sh", "-c", "exit "+strconv.Itoa(status))
		}
		first, err := owner.start(command)
		if err != nil {
			t.Fatal(err)
		}
		err = owner.wait(first, command)
		if starts != 3 || (err == nil) != (last == 0) {
			t.Errorf("ending with %d: %d starts, %v", last, starts, err)
		}
	}
}

func TestLauncherQuitWaitsForChildAndSuppressesRestart(t *testing.T) {
	var owner childProcess
	received := make(chan string, 1)
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	go func() {
		var message string
		_, _ = fmt.Fscan(read, &message)
		received <- message
	}()
	child, err := owner.start(func() *exec.Cmd {
		cmd := exec.Command("/bin/sh", "-c", `read -r command <&3; echo "$command"; exit 75`)
		cmd.Stdout = write
		return cmd
	})
	_ = write.Close()
	if err != nil {
		t.Fatal(err)
	}
	restarted := false
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_ = owner.wait(child, func() *exec.Cmd {
			restarted = true
			return exec.Command("/bin/sh", "-c", "exit 0")
		})
	}()
	if !owner.requestQuit() {
		t.Error("没有转发交互退出请求")
	}
	stopped := make(chan struct{})
	go func() {
		owner.stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("启动器没有等到子进程退出")
	}
	<-finished
	if got := <-received; got != "q" || restarted {
		t.Fatalf("收到了 %q，自动重启 %v", got, restarted)
	}
}

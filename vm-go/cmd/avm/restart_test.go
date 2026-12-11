package main

import (
	"os/exec"
	"strconv"
	"testing"

	"local.avm/vm/internal/profile"
)

func TestVMIsStartedAgainOnlyWhenItAsks(t *testing.T) {
	exiting := func(status int) *exec.Cmd { return exec.Command("/bin/sh", "-c", "exit "+strconv.Itoa(status)) }
	for _, last := range []int{0, 3} {
		starts := 0
		first := exiting(profile.RestartStatus)
		if err := first.Start(); err != nil {
			t.Fatal(err)
		}
		err := waitThroughRestarts(first, func() *exec.Cmd {
			starts++
			if starts < 2 {
				return exiting(profile.RestartStatus)
			}
			return exiting(last)
		})
		if starts != 2 || (err == nil) != (last == 0) {
			t.Errorf("ending with %d: %d restarts, %v", last, starts, err)
		}
	}
}

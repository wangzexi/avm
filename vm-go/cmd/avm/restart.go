package main

import (
	"errors"
	"os/exec"

	"local.avm/vm/internal/profile"
)

// waitThroughRestarts waits for the VM process, starting another one for as
// long as it asks to be restarted.
func waitThroughRestarts(running *exec.Cmd, again func() *exec.Cmd) error {
	err := running.Wait()
	var exit *exec.ExitError
	for errors.As(err, &exit) && exit.ExitCode() == profile.RestartStatus {
		err = again().Run()
	}
	return err
}

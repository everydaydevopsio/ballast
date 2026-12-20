//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func runMCPProcess(command *exec.Cmd) error {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return stopMCPProcessTree(command) }
	if err := command.Start(); err != nil {
		return err
	}
	waitErr := command.Wait()
	// Wait returns on parent exit because output goes to a file descriptor.
	// Reap any background installers before returning, even on parent success.
	stopErr := stopMCPProcessTree(command)
	if waitErr != nil {
		return waitErr
	}
	return stopErr
}

func stopMCPProcessTree(command *exec.Cmd) error {
	if command.Process == nil {
		return nil
	}
	if err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}

//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func runMCPProcess(command *exec.Cmd) error {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return stopMCPProcessTree(command) }
	return command.Run()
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

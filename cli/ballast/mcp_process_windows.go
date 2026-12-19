//go:build windows

package main

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"time"
)

func prepareMCPProcess(command *exec.Cmd) {}

func stopMCPProcessTree(command *exec.Cmd) error {
	if command.Process == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "taskkill", "/T", "/F", "/PID", strconv.Itoa(command.Process.Pid)).Run(); err != nil {
		if killErr := command.Process.Kill(); killErr != nil {
			return fmt.Errorf("stop process tree: %v; stop parent: %w", err, killErr)
		}
	}
	return nil
}

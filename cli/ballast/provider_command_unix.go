//go:build !windows

package main

import (
	"context"
	"os/exec"
)

func providerCommand(ctx context.Context, cli string, args ...string) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, cli, args...), nil
}

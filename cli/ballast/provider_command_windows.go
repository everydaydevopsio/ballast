//go:build windows

package main

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// Windows CreateProcess does not directly execute npm's .cmd/.bat shims.
// The shell command is restricted to fixed provider arguments and paths with
// no cmd metacharacters; spaces are quoted without invoking a search path.
func providerCommand(ctx context.Context, cli string, args ...string) (*exec.Cmd, error) {
	ext := strings.ToLower(filepath.Ext(cli))
	if ext != ".cmd" && ext != ".bat" {
		return exec.CommandContext(ctx, cli, args...), nil
	}
	if !filepath.IsAbs(cli) {
		return nil, fmt.Errorf("provider batch launcher must be absolute: %s", cli)
	}
	parts := append([]string{cli}, args...)
	for i, part := range parts {
		if strings.ContainsAny(part, "\"%!=^&|<>()\r\n") {
			return nil, fmt.Errorf("unsupported character in provider command argument %d", i)
		}
		parts[i] = `"` + part + `"`
	}
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, fmt.Errorf("locate Windows command interpreter: %w", err)
	}
	interpreter := filepath.Join(systemDir, "cmd.exe")
	line := `"` + strings.Join(parts, " ") + `"`
	command := exec.CommandContext(ctx, interpreter)
	// Go escapes quotes in arguments for CreateProcess. cmd.exe needs the
	// /s /c payload verbatim so it can strip just the outer quote pair.
	command.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + interpreter + `" /d /s /c ` + line}
	return command, nil
}

//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestMCPRejectsDeviceAndFIFOConfigWithoutOpening(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, ".rulesrc.json")
	if err := os.Symlink("/dev/zero", config); err != nil {
		t.Fatal(err)
	}
	if _, err := callBallastMCP("ballast_inspect", mcpToolArgs{Root: root}); err == nil || !strings.Contains(err.Error(), "not a regular") {
		t.Fatalf("device config should be rejected: %v", err)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(config, 0o600); err != nil {
		t.Skipf("FIFO unavailable: %v", err)
	}
	if _, err := callBallastMCP("ballast_inspect", mcpToolArgs{Root: root}); err == nil || !strings.Contains(err.Error(), "not a regular") {
		t.Fatalf("FIFO config should be rejected: %v", err)
	}
}

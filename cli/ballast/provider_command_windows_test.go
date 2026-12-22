//go:build windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProviderCommandWindowsBatchLaunchWithSpaces(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "provider with spaces (x86)")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(dir, "ballast candidate (x86).exe")
	for _, ext := range []string{".cmd", ".bat"} {
		path := filepath.Join(dir, "claude agent"+ext)
		if err := os.WriteFile(path, []byte("@echo off\r\necho [1:%~1][2:%~2][3:%~3][4:%~4][5:%~5][6:%~6][7:%~7][8:%~8]\r\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		command, err := providerCommand(context.Background(), path, "mcp", "add", "--scope", "user", "ballast", "--", launcher, "mcp", "serve")
		if err != nil {
			t.Fatal(err)
		}
		output, err := command.CombinedOutput()
		if err != nil || strings.TrimSpace(string(output)) != "[1:mcp][2:add][3:--scope][4:user][5:ballast][6:--][7:"+launcher+"][8:mcp]" {
			t.Fatalf("%s lost the launcher argument with spaces: %q %v", ext, output, err)
		}
	}
	if _, err := providerCommand(context.Background(), filepath.Join(dir, "unsafe&name.cmd"), "mcp", "list"); err == nil {
		t.Fatal("cmd metacharacter in launcher was accepted")
	}
}

func TestProviderBatchTimeoutStopsDescendants(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "provider with spaces")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	started := filepath.Join(dir, "started")
	survived := filepath.Join(dir, "survived")
	t.Setenv("BALLAST_MCP_TEST_CHILD", "1")
	t.Setenv("BALLAST_MCP_TEST_STARTED", started)
	t.Setenv("BALLAST_MCP_TEST_MARKER", survived)
	batch := filepath.Join(dir, "codex agent.cmd")
	if err := os.WriteFile(batch, []byte("@echo off\r\n\""+os.Args[0]+"\" mcp child\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	command, err := providerCommand(ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	if _, err := runContainedCommand(command, 4096); err == nil {
		t.Fatal("timed-out provider command succeeded")
	}
	if time.Since(begin) > 2*time.Second {
		t.Fatal("provider command remained blocked after deadline")
	}
	time.Sleep(600 * time.Millisecond)
	if _, err := os.Stat(survived); !os.IsNotExist(err) {
		t.Fatalf("provider descendant survived timeout: %v", err)
	}
}

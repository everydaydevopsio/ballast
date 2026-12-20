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

func TestAuditRejectsLinkedDeviceAndFIFOEvidence(t *testing.T) {
	_, _, _ = rulesTestHomes(t)
	project := t.TempDir()
	t.Chdir(project)
	config := filepath.Join(project, ".rulesrc.json")
	if err := os.Symlink("/dev/zero", config); err != nil {
		t.Fatal(err)
	}
	output := captureStdout(t, func() { _ = run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project: inaccessible") || !strings.Contains(output, "not a regular") {
		t.Fatal(output)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	security := filepath.Join(project, "SECURITY.md")
	if err := syscall.Mkfifo(security, 0o600); err != nil {
		t.Skipf("FIFO unavailable: %v", err)
	}
	output = captureStdout(t, func() { _ = run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project security mapping: unknown") || strings.Contains(output, "guidance found (SECURITY.md)") {
		t.Fatal(output)
	}
}

func TestAuditRejectsFIFORuleSurface(t *testing.T) {
	_, _, _ = rulesTestHomes(t)
	project := t.TempDir()
	t.Chdir(project)
	if err := os.WriteFile(".rulesrc.json", []byte(`{"targets":["cursor"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(".cursor", "rules"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(".cursor", "rules", "security.mdc"), 0o600); err != nil {
		t.Skipf("FIFO unavailable: %v", err)
	}
	output := captureStdout(t, func() { _ = run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project cursor guidance: inaccessible") || strings.Contains(output, "project cursor guidance: configured") {
		t.Fatal(output)
	}
}

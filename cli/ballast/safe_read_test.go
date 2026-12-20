package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPRejectsOversizedAndLinkedProjectConfig(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, ".rulesrc.json")
	if err := os.WriteFile(config, []byte(strings.Repeat(" ", 1024*1024+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := callBallastMCP("ballast_inspect", mcpToolArgs{Root: root}); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized config should be rejected before parsing: %v", err)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "target"), config); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := callBallastMCP("ballast_status", mcpToolArgs{Root: root}); err == nil || !strings.Contains(err.Error(), "not a regular") {
		t.Fatalf("linked config should be rejected before reading: %v", err)
	}
}

func TestDiscoveryIgnoresOversizedPubspecAndGitmodules(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pubspec.yaml"), []byte("flutter:\n"+strings.Repeat(" ", 1024*1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	if isFlutterDartProfileDir(root) {
		t.Fatal("oversized pubspec was interpreted as Flutter evidence")
	}
	if err := os.WriteFile(filepath.Join(root, ".gitmodules"), []byte("path = dependency\n"+strings.Repeat(" ", 1024*1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := gitSubmodulePaths(root); len(got) != 0 {
		t.Fatalf("oversized Git metadata was parsed: %v", got)
	}
}

func TestAuditBoundsProjectConfigAndSecurityEvidence(t *testing.T) {
	_, _, _ = rulesTestHomes(t)
	project := t.TempDir()
	t.Chdir(project)
	config := filepath.Join(project, ".rulesrc.json")
	if err := os.WriteFile(config, []byte(strings.Repeat(" ", 1024*1024+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	output := captureStdout(t, func() { _ = run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project: inaccessible") || !strings.Contains(output, "exceeds") {
		t.Fatal(output)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	security := filepath.Join(project, "SECURITY.md")
	if err := os.WriteFile(security, []byte("threat model\n"+strings.Repeat(" ", 1024*1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	output = captureStdout(t, func() { _ = run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project: generic") || !strings.Contains(output, "project security mapping: unknown") || strings.Contains(output, "guidance found (SECURITY.md)") {
		t.Fatal(output)
	}
}

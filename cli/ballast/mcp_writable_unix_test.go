//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPApplyRejectsReadOnlyProviderSurfaceBeforeProjectWrites(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write through mode-only permissions")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	surface := filepath.Join(root, ".codex")
	if err := os.Mkdir(surface, 0o500); err != nil {
		t.Fatal(err)
	}
	_, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "install", Targets: []string{"codex"}, Confirm: true})
	if err == nil || !strings.Contains(err.Error(), "not writable") {
		t.Fatalf("read-only target was accepted: %v", err)
	}
	for _, name := range []string{".rulesrc.json", ".gitignore", ".ballast"} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("apply partially wrote %s: %v", name, err)
		}
	}
}

func TestMCPWriteCheckLeavesNoProbeInCustomProviderDirectory(t *testing.T) {
	root := t.TempDir()
	surface := filepath.Join(root, ".codex")
	if err := os.Mkdir(surface, 0o700); err != nil {
		t.Fatal(err)
	}
	custom := filepath.Join(surface, "custom.txt")
	if err := os.WriteFile(custom, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := preflightMCPWritableTargets(root, []string{"codex", "claude"}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(surface)
	if err != nil || len(entries) != 1 || entries[0].Name() != "custom.txt" {
		t.Fatalf("write check changed custom directory: %v, %v", entries, err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".claude")); !os.IsNotExist(err) {
		t.Fatalf("write check left a newly created directory: %v", err)
	}
}

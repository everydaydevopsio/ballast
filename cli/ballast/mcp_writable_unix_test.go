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

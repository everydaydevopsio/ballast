package main

import (
	"os"
	"path/filepath"
	"testing"
)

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

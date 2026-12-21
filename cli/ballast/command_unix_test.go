//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPnpmSelectsSourcePackageManagerFromDir(t *testing.T) {
	project := filepath.Join(t.TempDir(), "project with spaces")
	source := filepath.Join(t.TempDir(), "source with spaces")
	bin := t.TempDir()
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "working-directory")
	launcher := filepath.Join(bin, "pnpm")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\npwd > \"$BALLAST_TEST_PWD_FILE\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("BALLAST_TEST_PWD_FILE", marker)
	t.Chdir(project)
	if err := runCommand("pnpm", []string{"--dir", source, "install", "--frozen-lockfile"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != source {
		t.Fatalf("pnpm started in %q, want source %q", got, source)
	}
}

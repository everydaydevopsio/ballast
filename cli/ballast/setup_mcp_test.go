package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("BALLAST_MCP_TEST_HELPER") == "1" {
		os.Exit(run(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func TestSetupInstallsTwoAgentsWithoutTouchingCustomInstructions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake provider executables use POSIX shell")
	}
	data, claude, codex := rulesTestHomes(t)
	bin := t.TempDir()
	for _, name := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.MkdirAll(claude, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claude, "CLAUDE.md"), []byte("Custom instruction\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if code := run([]string{"setup", "--no-mcp"}); code != 0 {
			t.Fatalf("setup %d: %d", i, code)
		}
	}
	for _, path := range []string{filepath.Join(claude, "CLAUDE.md"), filepath.Join(codex, "AGENTS.md")} {
		body, err := os.ReadFile(path)
		if err != nil || strings.Count(string(body), rulesBegin) != 1 {
			t.Fatalf("provider reference %s: %v", path, err)
		}
		if path == filepath.Join(claude, "CLAUDE.md") && !strings.Contains(string(body), "Custom instruction") {
			t.Fatal("custom instruction lost")
		}
	}
	for _, target := range []string{"claude", "codex"} {
		path, err := userSkillPath(target)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s skill: %v", target, err)
		}
	}
	if _, err := os.Stat(filepath.Join(data, "ballast", "sdlc", "SECURITY.md")); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"setup", "--status"}); code != 0 {
		t.Fatal(code)
	}
}

func TestSetupPreservesConflictingClaudeMCPEntry(t *testing.T) {
	_, claude, _ := rulesTestHomes(t)
	if err := os.MkdirAll(claude, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(claude, ".claude.json")
	custom := []byte(`{"custom":true,"mcpServers":{"ballast":{"type":"stdio","command":"/custom/ballast","args":["serve"]}}}`)
	if err := os.WriteFile(path, custom, 0o600); err != nil {
		t.Fatal(err)
	}
	state, err := ensureSetupMCP("claude", "claude", "/new/ballast")
	if state != "conflict" || err == nil {
		t.Fatalf("conflict: %s %v", state, err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, custom) {
		t.Fatal("custom Claude MCP config changed")
	}
}

func TestSetupPreservesLegacyManagedSkill(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake provider executable uses POSIX shell")
	}
	_, claude, _ := rulesTestHomes(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	path := filepath.Join(claude, "skills", "ballast", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := []byte("---\nname: ballast\n---\n<!-- ballast-user-skill version=5.24.0: managed -->\nCustom note\n")
	if err := os.WriteFile(path, legacy, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"setup", "--target", "claude", "--no-mcp"}); code == 0 {
		t.Fatal("legacy skill should require manual review")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, legacy) {
		t.Fatal("legacy skill changed")
	}
	if body, err := os.ReadFile(filepath.Join(claude, "CLAUDE.md")); err != nil || !strings.Contains(string(body), rulesBegin) {
		t.Fatal("portable rules were not installed despite independent skill conflict")
	}
	status := captureStdout(t, func() { run([]string{"setup", "--status", "--target", "claude"}) })
	if !strings.Contains(status, "management skill installed 5.24.0") || !strings.Contains(status, "unverified") {
		t.Fatalf("legacy status: %s", status)
	}
}

func TestSetupConflictLeavesRecoverableLocalState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake provider executable uses POSIX shell")
	}
	_, claude, _ := rulesTestHomes(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.MkdirAll(claude, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(claude, ".claude.json")
	custom := []byte(`{"custom":true,"mcpServers":{"ballast":{"type":"stdio","command":"/custom/ballast"}}}`)
	if err := os.WriteFile(path, custom, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"setup", "--target", "claude"}); code == 0 {
		t.Fatal("MCP conflict reported success")
	}
	if code := run([]string{"setup", "--target", "claude", "--no-mcp"}); code != 0 {
		t.Fatalf("retry without MCP: %d", code)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, custom) {
		t.Fatal("conflicting user config changed")
	}
	if body, err := os.ReadFile(filepath.Join(claude, "CLAUDE.md")); err != nil || strings.Count(string(body), rulesBegin) != 1 {
		t.Fatal("SDLC reference missing or duplicated after retry")
	}
}

func TestMCPStdioDiscoveryAndGenericProjectInspection(t *testing.T) {
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "go.mod"), []byte("module example.com/generic\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	requests := []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": mcpProtocolVersion}},
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		{"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
		{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "ballast_inspect", "arguments": map[string]any{"root": project}}},
	}
	var input, output bytes.Buffer
	for _, request := range requests {
		data, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		input.Write(data)
		input.WriteByte('\n')
	}
	if err := serveMCP(&input, &output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected three JSON-RPC responses, got %d: %s", len(lines), output.String())
	}
	if !strings.Contains(lines[1], "ballast_apply") || !strings.Contains(lines[2], `\"managed\":false`) || !strings.Contains(lines[2], "go") {
		t.Fatal(output.String())
	}
}

func TestMCPMutationRequiresConfirmationAndRejectsTraversal(t *testing.T) {
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: project, Action: "install", Targets: []string{"codex"}}); err == nil || !strings.Contains(err.Error(), "confirm") {
		t.Fatalf("missing confirmation accepted: %v", err)
	}
	if _, err := callBallastMCP("ballast_inspect", mcpToolArgs{Root: "../other"}); err == nil {
		t.Fatal("relative traversal accepted")
	}
	child := filepath.Join(project, "child")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := callBallastMCP("ballast_inspect", mcpToolArgs{Root: child}); err == nil {
		t.Fatal("subdirectory accepted as repository root")
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(project, ".codex")); err != nil {
		t.Fatal(err)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: project, Action: "install", Targets: []string{"codex"}, Confirm: true}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink write accepted: %v", err)
	}
	if err := os.Remove(filepath.Join(project, ".codex")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".ballast", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, ".ballast", "bin", "ballast-go")); err != nil {
		t.Fatal(err)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: project, Action: "install", Targets: []string{"codex"}, Confirm: true}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("nested tool symlink write accepted: %v", err)
	}
}

func TestMCPAuditReportsGenericAndConfiguredProjectGapsReadOnly(t *testing.T) {
	_, _, _ = rulesTestHomes(t)
	t.Setenv("BALLAST_MCP_TEST_HELPER", "1")
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	generic, err := callBallastMCP("ballast_audit", mcpToolArgs{Root: project})
	if err != nil || !strings.Contains(generic, "project: generic") || !strings.Contains(generic, "observed-compliance: unknown") {
		t.Fatalf("generic audit: %v %s", err, generic)
	}
	if err := os.WriteFile(filepath.Join(project, ".rulesrc.json"), []byte(`{"targets":["codex"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	configured, err := callBallastMCP("ballast_audit", mcpToolArgs{Root: project})
	if err != nil || !strings.Contains(configured, "project codex guidance: missing") || strings.Contains(configured, "project claude guidance: missing") {
		t.Fatalf("configured audit: %v %s", err, configured)
	}
	if _, err := os.Stat(filepath.Join(project, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatal("audit wrote project instructions")
	}
}

func TestProjectInstallPlanAcceptsNoTaskTracker(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/plain\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pyproject.toml"), []byte("[project]\nname = 'plain'\nversion = '0.1.0'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := resolveMonorepoPlan(root, []string{"install", "--target", "codex", "--agent", "sdlc-tools", "--task-system", "none", "--deployment-model", "none", "--yes"})
	if err != nil || plan == nil || plan.Config.TaskSystem != "none" {
		t.Fatalf("no-tracker project plan: %#v %v", plan, err)
	}
}

func TestMCPPlanInstallConfigureAndUpgradeContracts(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/plain\n\ngo 1.23\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := callBallastMCP("ballast_plan", mcpToolArgs{Root: root})
	if err != nil || !strings.Contains(plan, `"suggestedAction":"install"`) || !strings.Contains(plan, "owasp-security-scan") {
		t.Fatalf("generic plan: %v %s", err, plan)
	}
	previous := mcpInvokeCLI
	t.Cleanup(func() { mcpInvokeCLI = previous })
	var calls []string
	mcpInvokeCLI = func(project string, args ...string) (string, error) {
		if project != root {
			t.Fatalf("wrong project root: %s", project)
		}
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "install" {
			if err := os.WriteFile(filepath.Join(root, ".rulesrc.json"), []byte(`{"targets":["codex"],"languages":["go"],"paths":{"go":["."]},"taskSystem":"none","deploymentModel":"none"}`), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return "ok", nil
	}
	result, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "install", Targets: []string{"codex"}, Confirm: true})
	if err != nil || !strings.Contains(result, `"managed":true`) || !strings.Contains(calls[0], "--task-system none") || !strings.Contains(calls[0], "--skill ballast-audit,owasp-security-scan") {
		t.Fatalf("install: %v %s %v", err, result, calls)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "configure", Targets: []string{"claude"}, Confirm: true, AllowExisting: true}); err != nil {
		t.Fatalf("configure: %v", err)
	}
	if !strings.Contains(calls[1], "--target claude") || !strings.Contains(calls[1], "--task-system none") {
		t.Fatalf("configure options: %v", calls)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "upgrade", Confirm: true}); err == nil {
		t.Fatal("upgrade without patch decision accepted")
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "upgrade", Confirm: true, AllowExisting: true}); err != nil || calls[2] != "upgrade --patch" {
		t.Fatalf("upgrade: %v %v", err, calls)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "configure", Targets: []string{"--force"}, Confirm: true, AllowExisting: true}); err == nil {
		t.Fatal("invalid target accepted")
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "configure", Targets: []string{"claude"}, Agents: []string{"--force"}, Confirm: true, AllowExisting: true}); err == nil {
		t.Fatal("flag-like agent name accepted")
	}
}

func TestMCPAuditRedactsProviderPaths(t *testing.T) {
	report := "claude reference: missing (/private/claude/CLAUDE.md)\ncodex reference: configured (/private/codex/AGENTS.md)\nproject security: partial\n"
	redacted := redactMCPAuditPaths(report)
	if strings.Contains(redacted, "/private/") || !strings.Contains(redacted, "claude reference: missing") || !strings.Contains(redacted, "project security: partial") {
		t.Fatalf("unexpected redaction: %q", redacted)
	}
}

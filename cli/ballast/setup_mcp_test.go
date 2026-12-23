package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMCPCommandAcceptsOnlyStdioServe(t *testing.T) {
	for _, args := range [][]string{nil, {"tools"}, {"serve", "extra"}} {
		if code := runMCP(args); code == 0 {
			t.Fatalf("accepted unsupported MCP command: %v", args)
		}
	}
	empty, err := os.CreateTemp(t.TempDir(), "mcp-stdin-")
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	previous := os.Stdin
	os.Stdin = empty
	defer func() { os.Stdin = previous }()
	if code := runMCP([]string{"serve"}); code != 0 {
		t.Fatalf("stdio server rejected an empty but valid stream: %d", code)
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("BALLAST_MCP_TEST_NOISY") == "1" {
		_, _ = os.Stdout.Write(bytes.Repeat([]byte("x"), 128*1024))
		os.Exit(0)
	}
	if os.Getenv("BALLAST_MCP_TEST_GRANDCHILD") == "1" {
		time.Sleep(500 * time.Millisecond)
		_ = os.WriteFile(os.Getenv("BALLAST_MCP_TEST_MARKER"), []byte("survived"), 0o600)
		os.Exit(0)
	}
	if os.Getenv("BALLAST_MCP_TEST_EARLY_PARENT") == "1" {
		child := exec.Command(os.Args[0], "mcp", "grandchild")
		child.Env = append(os.Environ(), "BALLAST_MCP_TEST_EARLY_PARENT=0", "BALLAST_MCP_TEST_GRANDCHILD=1")
		sink, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			os.Exit(2)
		}
		child.Stdout, child.Stderr = sink, sink
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		_ = sink.Close()
		os.Exit(0)
	}
	if os.Getenv("BALLAST_MCP_TEST_CHILD") == "1" {
		if marker := os.Getenv("BALLAST_MCP_TEST_STARTED"); marker != "" {
			_ = os.WriteFile(marker, []byte("started"), 0o600)
		}
		child := exec.Command(os.Args[0], "mcp", "grandchild")
		child.Env = append(os.Environ(), "BALLAST_MCP_TEST_CHILD=0", "BALLAST_MCP_TEST_GRANDCHILD=1")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		_ = child.Wait()
		os.Exit(0)
	}
	if os.Getenv("BALLAST_MCP_TEST_HELPER") == "1" {
		os.Exit(run(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func TestMCPCancellationStopsInFlightApply(t *testing.T) {
	if runtime.GOOS == "windows" {
		// The Windows Job Object implementation must work without taskkill.
		t.Setenv("PATH", t.TempDir())
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	started := filepath.Join(root, "started")
	survived := filepath.Join(root, "survived")
	t.Setenv("BALLAST_MCP_TEST_CHILD", "1")
	t.Setenv("BALLAST_MCP_TEST_STARTED", started)
	t.Setenv("BALLAST_MCP_TEST_MARKER", survived)
	requestReader, requestWriter := io.Pipe()
	responseReader, responseWriter := io.Pipe()
	finished := make(chan error, 1)
	go func() { finished <- serveMCP(requestReader, responseWriter); _ = responseWriter.Close() }()
	responses := bufio.NewScanner(responseReader)
	if _, err := io.WriteString(requestWriter, "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\"}\n"); err != nil {
		t.Fatal(err)
	}
	if !responses.Scan() {
		t.Fatal("no initialize response")
	}
	args, err := json.Marshal(mcpToolArgs{Root: root, Action: "install", Targets: []string{"codex"}, Confirm: true})
	if err != nil {
		t.Fatal(err)
	}
	request := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ballast_apply","arguments":` + string(args) + `}}` + "\n"
	if _, err := io.WriteString(requestWriter, request); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("installer did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := io.WriteString(requestWriter, "{\"jsonrpc\":\"2.0\",\"method\":\"notifications/cancelled\",\"params\":{\"requestId\":2}}\n"); err != nil {
		t.Fatal(err)
	}
	response := make(chan string, 1)
	go func() {
		if responses.Scan() {
			response <- responses.Text()
		} else {
			response <- ""
		}
	}()
	select {
	case text := <-response:
		if !strings.Contains(text, `"isError":true`) {
			t.Fatalf("cancelled apply reported success: %s", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled apply did not stop promptly")
	}
	_ = requestWriter.Close()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("MCP server did not exit")
	}
	time.Sleep(550 * time.Millisecond)
	if _, err := os.Stat(survived); !os.IsNotExist(err) {
		t.Fatalf("cancelled child continued writing: %v", err)
	}
}

func TestMCPTimeoutStopsChildInstaller(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Setenv("PATH", t.TempDir())
	}
	root := t.TempDir()
	marker := filepath.Join(root, "survived")
	t.Setenv("BALLAST_MCP_TEST_CHILD", "1")
	t.Setenv("BALLAST_MCP_TEST_MARKER", marker)
	previous := mcpCLITimeout
	mcpCLITimeout = 200 * time.Millisecond
	t.Cleanup(func() { mcpCLITimeout = previous })
	start := time.Now()
	if _, err := executeMCPCLI(root, "mcp", "child"); err == nil {
		t.Fatal("timed-out installer reported success")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("timeout left inherited output pipes open")
	}
	time.Sleep(550 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("grandchild continued after timeout: %v", err)
	}
}

func TestMCPParentExitStopsBackgroundInstaller(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Setenv("PATH", t.TempDir())
	}
	root := t.TempDir()
	marker := filepath.Join(root, "survived")
	t.Setenv("BALLAST_MCP_TEST_EARLY_PARENT", "1")
	t.Setenv("BALLAST_MCP_TEST_MARKER", marker)
	if _, err := executeMCPCLI(root, "version"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("background installer wrote after parent exited: %v", err)
	}
}

func TestMCPSubprocessOutputIsBounded(t *testing.T) {
	t.Setenv("BALLAST_MCP_TEST_NOISY", "1")
	output, err := executeMCPCLI(t.TempDir(), "version")
	if err != nil {
		t.Fatal(err)
	}
	if len(output) > 33*1024 || !strings.HasSuffix(output, "[output truncated]") {
		t.Fatalf("subprocess output was not bounded: %d bytes", len(output))
	}
}

func TestSetupRejectsInvalidScopeAndUnavailableAgentsWithoutWriting(t *testing.T) {
	data, claudeHome, codexHome := rulesTestHomes(t)
	for _, args := range [][]string{
		{"--target"},
		{"--target", "unknown"},
		{"--status", "--no-mcp"},
		{"--unexpected"},
	} {
		if code := runSetup(args); code == 0 {
			t.Fatalf("accepted invalid setup options: %v", args)
		}
	}
	if status, noMCP, targets, err := parseSetupArgs([]string{"--target", "codex,claude,codex", "--no-mcp"}); err != nil || status || !noMCP || !slices.Equal(targets, []string{"codex", "claude"}) {
		t.Fatalf("target selection was not narrow and stable: %v %v %v %v", status, noMCP, targets, err)
	}
	t.Setenv("PATH", t.TempDir())
	if code := runSetup([]string{"--target", "claude,codex"}); code == 0 {
		t.Fatal("setup succeeded without either agent")
	}
	for _, path := range []string{filepath.Join(data, "ballast", "sdlc"), claudeHome, codexHome} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unavailable agent caused a write at %s: %v", path, err)
		}
	}
}

func TestSetupMCPStateRejectsMalformedAndConflictingProviderEntries(t *testing.T) {
	_, claudeHome, _ := rulesTestHomes(t)
	if err := os.MkdirAll(claudeHome, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(claudeHome, ".claude.json")
	for _, test := range []struct {
		name, contents, want string
		wantError            bool
	}{
		{"malformed", `{`, "unknown", true},
		{"foreign transport", `{"mcpServers":{"ballast":{"type":"http","command":"/fixture/ballast","args":["mcp","serve"]}}}`, "conflict", false},
		{"foreign command", `{"mcpServers":{"ballast":{"type":"stdio","command":"/other/ballast","args":["mcp","serve"]}}}`, "conflict", false},
		{"missing entry", `{"mcpServers":{"unrelated":{"type":"stdio","command":"other"}}}`, "missing", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := os.WriteFile(configPath, []byte(test.contents), 0o600); err != nil {
				t.Fatal(err)
			}
			state, err := setupMCPState("claude", "unused-claude", "/fixture/ballast")
			if state != test.want || (err != nil) != test.wantError {
				t.Fatalf("state=%q err=%v; want %q, error=%v", state, err, test.want, test.wantError)
			}
		})
	}
}

func TestSetupCodexMCPStateDoesNotTrustMalformedOrFailedInspection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake provider executable uses POSIX shell")
	}
	_, _, codexHome := rulesTestHomes(t)
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	provider := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(provider, []byte("#!/bin/sh\nif [ \"$BALLAST_FAKE_CODEX_FAIL\" = 1 ]; then exit 7; fi\nprintf '%s' \"$BALLAST_FAKE_CODEX_LIST\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, list string
		fail       bool
	}{
		{"invalid JSON", "{", false},
		{"wrong response shape", `{"mcpServers":[]}`, false},
		{"provider failure", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("BALLAST_FAKE_CODEX_LIST", test.list)
			if test.fail {
				t.Setenv("BALLAST_FAKE_CODEX_FAIL", "1")
			}
			state, err := setupMCPState("codex", provider, "/fixture/ballast")
			if state != "unknown" || err == nil {
				t.Fatalf("unverifiable Codex state reported as %q, %v", state, err)
			}
		})
	}
}

func TestSetupReportsDisabledCodexMCPWithoutReplacingIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake provider executable uses POSIX shell")
	}
	bin := t.TempDir()
	cli := filepath.Join(bin, "codex")
	stateFile := filepath.Join(bin, "servers.json")
	added := filepath.Join(bin, "added")
	launcher := filepath.Join(bin, "ballast")
	server := []map[string]any{{"name": "ballast", "enabled": false, "disabled_reason": "user disabled", "transport": map[string]any{"type": "stdio", "command": launcher, "args": []string{"mcp", "serve"}}}}
	data, err := json.Marshal(server)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, data, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nif [ \"$2\" = list ]; then cat \"$BALLAST_CODEX_MCP_STATE\"; exit 0; fi\nif [ \"$2\" = add ]; then touch \"$BALLAST_CODEX_MCP_ADDED\"; exit 0; fi\nexit 1\n"
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BALLAST_CODEX_MCP_STATE", stateFile)
	t.Setenv("BALLAST_CODEX_MCP_ADDED", added)
	if state, err := setupMCPState("codex", cli, launcher); err != nil || state != "disabled" {
		t.Fatalf("disabled state: %s %v", state, err)
	}
	if state, err := ensureSetupMCP("codex", cli, launcher); state != "disabled" || err == nil {
		t.Fatalf("disabled entry was treated as success: %s %v", state, err)
	}
	if _, err := os.Stat(added); !os.IsNotExist(err) {
		t.Fatal("disabled entry was replaced")
	}
}

func TestSetupCodexMCPStateAcceptsKnownAliasWarningBeforeJSON(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake provider executable uses POSIX shell")
	}
	bin := t.TempDir()
	cli := filepath.Join(bin, "codex")
	launcher := filepath.Join(bin, "ballast")
	stateFile := filepath.Join(bin, "servers.json")
	server := []map[string]any{{"name": "ballast", "enabled": true, "transport": map[string]any{
		"type": "stdio", "command": launcher, "args": []string{"mcp", "serve"},
	}}}
	data, err := json.Marshal(server)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, data, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf 'WARNING: proceeding, even though we could not create PATH aliases: test home\\n' >&2\ncat \"$BALLAST_CODEX_MCP_STATE\"\n"
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BALLAST_CODEX_MCP_STATE", stateFile)
	if state, err := setupMCPState("codex", cli, launcher); err != nil || state != "configured" {
		t.Fatalf("known warning hid enabled Codex MCP: %s %v", state, err)
	}
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nprintf 'WARNING: proceeding, even though we could not create PATH aliases: no payload\\n' >&2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if state, err := setupMCPState("codex", cli, launcher); state != "unknown" || err == nil {
		t.Fatalf("warning without JSON accepted: %s %v", state, err)
	}
}

func TestSetupIgnoresProjectOnlyCodexMCPEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake provider executable uses POSIX shell")
	}
	_, _, codexHome := rulesTestHomes(t)
	project := t.TempDir()
	bin := t.TempDir()
	launcher := filepath.Join(bin, "ballast")
	cli := filepath.Join(bin, "codex")
	state := filepath.Join(codexHome, "user-mcp-state.json")
	server := []map[string]any{{"name": "ballast", "enabled": true, "transport": map[string]any{"type": "stdio", "command": launcher, "args": []string{"mcp", "serve"}}}}
	data, err := json.Marshal(server)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(codexHome, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BALLAST_PROJECT_ROOT", project)
	t.Setenv("BALLAST_PROJECT_ENTRY", string(data))
	t.Setenv("BALLAST_USER_ENTRY", string(data))
	t.Setenv("BALLAST_USER_STATE", state)
	script := `#!/bin/sh
if [ "$2" = list ]; then
  if [ -f "$BALLAST_USER_STATE" ]; then cat "$BALLAST_USER_STATE";
  elif [ "$PWD" = "$BALLAST_PROJECT_ROOT" ]; then printf '%s' "$BALLAST_PROJECT_ENTRY";
  else printf '[]'; fi
  exit 0
fi
if [ "$2" = add ]; then printf '%s' "$BALLAST_USER_ENTRY" > "$BALLAST_USER_STATE"; exit 0; fi
exit 1
`
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	previousDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(project); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previousDir) })
	if state, err := setupMCPState("codex", cli, launcher); err != nil || state != "missing" {
		t.Fatalf("project-only entry masked user state: %s %v", state, err)
	}
	if state, err := ensureSetupMCP("codex", cli, launcher); err != nil || state != "configured" {
		t.Fatalf("user entry was not registered: %s %v", state, err)
	}
	if _, err := os.Stat(state); err != nil {
		t.Fatal("user entry missing")
	}
}

func TestSetupStatusDetectsMissingAndDamagedBundle(t *testing.T) {
	data, _, _ := rulesTestHomes(t)
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
	if output := captureStdout(t, func() { printSetupStatus("codex", "missing-codex", "missing-ballast", nil) }); !strings.Contains(output, "SDLC rules configured") {
		t.Fatalf("healthy bundle not recognized: %s", output)
	}
	if err := os.Remove(core); err != nil {
		t.Fatal(err)
	}
	if output := captureStdout(t, func() { printSetupStatus("codex", "missing-codex", "missing-ballast", nil) }); !strings.Contains(output, "SDLC reference configured") || !strings.Contains(output, "SDLC rules missing") {
		t.Fatalf("missing bundle concealed: %s", output)
	}
	if err := installRulesFiles(filepath.Dir(core)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core, []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	if output := captureStdout(t, func() { printSetupStatus("codex", "missing-codex", "missing-ballast", nil) }); !strings.Contains(output, "SDLC rules drifted") {
		t.Fatalf("damaged bundle concealed: %s", output)
	}
}

func TestSetupStatusDoesNotClaimInaccessibleOrMispointedReference(t *testing.T) {
	data, _, codex := rulesTestHomes(t)
	if code := runUserRules([]string{"install", "--target", "codex"}); code != 0 {
		t.Fatal(code)
	}
	provider := filepath.Join(codex, "AGENTS.md")
	core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
	if err := os.WriteFile(provider, []byte(rulesBlock("codex", filepath.Join(t.TempDir(), "AGENTS.md"))), 0o600); err != nil {
		t.Fatal(err)
	}
	status := captureStdout(t, func() { printSetupStatus("codex", "missing-codex", "missing-ballast", nil) })
	if !strings.Contains(status, "SDLC reference drifted") || strings.Contains(status, "SDLC reference configured") {
		t.Fatalf("mispointed reference reported as configured: %s", status)
	}
	if _, err := os.Stat(core); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(provider); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(provider, 0o700); err != nil {
		t.Fatal(err)
	}
	status = captureStdout(t, func() { printSetupStatus("codex", "missing-codex", "missing-ballast", nil) })
	if !strings.Contains(status, "SDLC reference inaccessible") || strings.Contains(status, "SDLC reference configured") {
		t.Fatalf("inaccessible reference reported as configured: %s", status)
	}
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

func TestSetupReportsCodexOverrideShadowingWithoutEditingIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake provider executable uses POSIX shell")
	}
	_, _, codex := rulesTestHomes(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.MkdirAll(codex, 0o700); err != nil {
		t.Fatal(err)
	}
	override := filepath.Join(codex, "AGENTS.override.md")
	custom := []byte("# Custom Codex override\n")
	if err := os.WriteFile(override, custom, 0o600); err != nil {
		t.Fatal(err)
	}
	setup := captureStdout(t, func() {
		if code := runSetup([]string{"--target", "codex", "--no-mcp"}); code == 0 {
			t.Fatal("setup hid a shadowing override")
		}
	})
	if !strings.Contains(setup, "shadows the installed SDLC reference") {
		t.Fatal(setup)
	}
	status := captureStdout(t, func() { _ = runSetup([]string{"--status", "--target", "codex"}) })
	if !strings.Contains(status, "SDLC reference shadowed") || strings.Contains(status, "SDLC rules configured") {
		t.Fatal(status)
	}
	if actual, err := os.ReadFile(override); err != nil || !bytes.Equal(actual, custom) {
		t.Fatalf("custom override changed: %v", err)
	}
}

func TestSetupReportsRecoverablePartialFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake provider executable uses POSIX shell")
	}
	for _, scenario := range []string{"relative config home", "provider file directory", "inaccessible override", "missing launcher"} {
		t.Run(scenario, func(t *testing.T) {
			_, _, codex := rulesTestHomes(t)
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if err := os.MkdirAll(codex, 0o700); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "relative config home":
				t.Setenv("CODEX_HOME", "relative-home")
			case "provider file directory":
				if err := os.Mkdir(filepath.Join(codex, "AGENTS.md"), 0o700); err != nil {
					t.Fatal(err)
				}
			case "inaccessible override":
				if err := os.Mkdir(filepath.Join(codex, "AGENTS.override.md"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"--target", "codex", "--no-mcp"}
			if scenario == "missing launcher" {
				args = []string{"--target", "codex"}
			}
			output := captureStdout(t, func() {
				if code := runSetup(args); code == 0 {
					t.Fatal("partial setup was reported as complete")
				}
			})
			switch scenario {
			case "relative config home":
				if !strings.Contains(output, "CODEX_HOME must be absolute") {
					t.Fatal(output)
				}
			case "provider file directory":
				if !strings.Contains(output, "SDLC rules failed") {
					t.Fatal(output)
				}
			case "inaccessible override":
				if !strings.Contains(output, "SDLC loading is unknown") {
					t.Fatal(output)
				}
			case "missing launcher":
				if !strings.Contains(output, "MCP unavailable") {
					t.Fatal(output)
				}
			}
		})
	}
}

func TestCodexOverrideClassificationHandlesIntegratedAndInvalidFiles(t *testing.T) {
	data, _, codex := rulesTestHomes(t)
	if err := os.MkdirAll(codex, 0o700); err != nil {
		t.Fatal(err)
	}
	override := filepath.Join(codex, "AGENTS.override.md")
	if state, _, err := codexOverrideState(); err != nil || state != "missing" {
		t.Fatalf("absent override = %q, %v", state, err)
	}
	if err := os.WriteFile(override, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if state, _, err := codexOverrideState(); err != nil || state != "missing" {
		t.Fatalf("empty override = %q, %v", state, err)
	}
	if err := os.WriteFile(override, []byte(rulesBegin+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if state, _, err := codexOverrideState(); err != nil || state != "shadowing" {
		t.Fatalf("marker without core reference = %q, %v", state, err)
	}
	core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
	for _, body := range []string{"Read " + core, rulesBlock("codex", core)} {
		if err := os.WriteFile(override, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if state, _, err := codexOverrideState(); err != nil || state != "referenced" {
			t.Fatalf("integrated override = %q, %v", state, err)
		}
	}
	if err := os.Remove(override); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(override, 0o700); err != nil {
		t.Fatal(err)
	}
	if state, _, err := codexOverrideState(); err != nil || state != "inaccessible" {
		t.Fatalf("directory override = %q, %v", state, err)
	}
}

func TestSetupRegistersBothProvidersAndRetriesIdempotently(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake provider executables use POSIX shell")
	}
	_, claude, codex := rulesTestHomes(t)
	bin := filepath.Join(t.TempDir(), "agent bin with spaces")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeCLI := `#!/bin/sh
if [ "$1" = mcp ] && [ "$2" = add ]; then
  mkdir -p "$CLAUDE_CONFIG_DIR"
  printf '{"mcpServers":{"ballast":{"type":"stdio","command":"%s","args":["mcp","serve"]}}}' "$BALLAST_TEST_EXEC" > "$CLAUDE_CONFIG_DIR/.claude.json"
  exit 0
fi
exit 1
`
	codexCLI := `#!/bin/sh
if [ "$1" = mcp ] && [ "$2" = list ]; then
  if [ -f "$BALLAST_CODEX_MCP_STATE" ]; then cat "$BALLAST_CODEX_MCP_STATE"; else printf '[]'; fi
  exit 0
fi
if [ "$1" = mcp ] && [ "$2" = add ]; then
	  printf '[{"name":"ballast","enabled":true,"transport":{"type":"stdio","command":"%s","args":["mcp","serve"]}}]' "$BALLAST_TEST_EXEC" > "$BALLAST_CODEX_MCP_STATE"
  exit 0
fi
exit 1
`
	for name, script := range map[string]string{"claude": claudeCLI, "codex": codexCLI} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(executable, filepath.Join(bin, "ballast")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BALLAST_TEST_EXEC", filepath.Join(bin, "ballast"))
	t.Setenv("BALLAST_CODEX_MCP_STATE", filepath.Join(codex, "mcp-state.json"))
	if err := os.MkdirAll(codex, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if code := run([]string{"setup"}); code != 0 {
			t.Fatalf("setup %d: %d", i, code)
		}
	}
	if state, err := setupMCPState("claude", filepath.Join(bin, "claude"), filepath.Join(bin, "ballast")); err != nil || state != "configured" {
		t.Fatalf("claude state: %s %v", state, err)
	}
	if state, err := setupMCPState("codex", filepath.Join(bin, "codex"), filepath.Join(bin, "ballast")); err != nil || state != "configured" {
		t.Fatalf("codex state: %s %v", state, err)
	}
	if _, err := os.Stat(filepath.Join(claude, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
}

func TestSetupRejectsStaleBallastOnPath(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ballast"), []byte("stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stableMCPLauncher(executable); err == nil || !strings.Contains(err.Error(), "not the running executable") {
		t.Fatalf("stale launcher accepted: %v", err)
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

func TestMCPStdioRejectsInvalidAndPrematureCalls(t *testing.T) {
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	var input, output bytes.Buffer
	input.WriteString("not-json\n")
	for _, request := range []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "tools/list"},
		{"jsonrpc": "2.0", "id": 2, "method": "initialize"},
		{"jsonrpc": "2.0", "id": 3, "method": "ping"},
		{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "ballast_inspect", "arguments": map[string]any{"root": 9}}},
		{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "unknown", "arguments": map[string]any{"root": project}}},
		{"jsonrpc": "2.0", "id": 6, "method": "unknown"},
	} {
		data, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		input.Write(append(data, '\n'))
	}
	if err := serveMCP(&input, &output); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 7 {
		t.Fatalf("expected seven protocol responses: %s", output.String())
	}
	for i, fragment := range []string{"-32700", "initialize first", "protocolVersion", `"result":{}`, "invalid tool arguments", "unknown Ballast tool", "method not found"} {
		if !strings.Contains(lines[i], fragment) {
			t.Fatalf("response %d missing %q: %s", i, fragment, lines[i])
		}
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
	if err := os.MkdirAll(filepath.Join(project, ".ballast", "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, ".ballast", "tools", "typescript")); err != nil {
		t.Fatal(err)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: project, Action: "install", Targets: []string{"codex"}, Confirm: true}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("nested tool symlink write accepted: %v", err)
	}
}

func TestMCPRequiresPatchDecisionForExistingSkillWithoutManifest(t *testing.T) {
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(project, ".claude", "skills", "ballast-audit", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skill, []byte("custom skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: project, Action: "install", Targets: []string{"claude"}, Confirm: true}); err == nil || !strings.Contains(err.Error(), "patch decision") {
		t.Fatalf("existing skill was not protected: %v", err)
	}
	if data, err := os.ReadFile(skill); err != nil || string(data) != "custom skill\n" {
		t.Fatal("existing skill changed")
	}
}

func TestMCPAllowsBackendLauncherLinksButRejectsWriteRedirects(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated Windows privileges")
	}
	project := t.TempDir()
	bin := filepath.Join(project, ".ballast", "tools", "typescript", "node_modules", ".bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	backend := filepath.Join(filepath.Dir(bin), "ballast", "index.js")
	if err := os.MkdirAll(filepath.Dir(backend), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backend, []byte("module.exports = {};\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../ballast/index.js", filepath.Join(bin, "ballast-typescript")); err != nil {
		t.Fatal(err)
	}
	if err := preflightMCPWrites(project, []string{"codex"}); err != nil {
		t.Fatalf("normal package launcher rejected: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, ".gitignore")); err != nil {
		t.Fatal(err)
	}
	if err := preflightMCPWrites(project, []string{"codex"}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf(".gitignore redirect accepted: %v", err)
	}
	if err := ensureGitignoreEntry(project, ".ballast/"); err == nil {
		t.Fatal("direct gitignore writer followed a symlink")
	}
	if got, err := os.ReadFile(outside); err != nil || string(got) != "mine\n" {
		t.Fatal("outside file changed")
	}
	if err := os.Remove(filepath.Join(project, ".gitignore")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".ballast", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(project, ".ballast", "bin", "ballast-go")); err != nil {
		t.Fatal(err)
	}
	if err := preflightMCPWrites(project, []string{"codex"}); err == nil || !strings.Contains(err.Error(), "external backend symlink") {
		t.Fatalf("external backend executable link accepted: %v", err)
	}
}

func TestMCPStatusPlanAndInvalidConfigurationRemainReadOnly(t *testing.T) {
	project := t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	status, err := callBallastMCP("ballast_status", mcpToolArgs{Root: project})
	if err != nil || !strings.Contains(status, `"managed":false`) || strings.Contains(status, "profiles") {
		t.Fatalf("generic status: %v %s", err, status)
	}
	plan, err := callBallastMCP("ballast_plan", mcpToolArgs{Root: project})
	if err != nil || !strings.Contains(plan, `"suggestedAction":"install"`) || !strings.Contains(plan, "ballast-audit") || !strings.Contains(plan, "securityFollowup") {
		t.Fatalf("generic plan: %v %s", err, plan)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: project, Action: "install", Confirm: true}); err == nil || !strings.Contains(err.Error(), "select at least one") {
		t.Fatalf("empty targets accepted: %v", err)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: project, Action: "install", Confirm: true, Targets: []string{"codex"}, TaskSystem: "made-up"}); err == nil || !strings.Contains(err.Error(), "task system") {
		t.Fatalf("unknown tracker accepted: %v", err)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: project, Action: "install", Confirm: true, Targets: []string{"codex"}, Deployment: "made-up"}); err == nil || !strings.Contains(err.Error(), "deployment") {
		t.Fatalf("unknown deployment accepted: %v", err)
	}
	if err := os.WriteFile(filepath.Join(project, ".rulesrc.json"), []byte(`{"ballastVersion":"5.24.0","targets":["codex"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	status, err = callBallastMCP("ballast_status", mcpToolArgs{Root: project})
	if err != nil || !strings.Contains(status, `"projectVersion":"5.24.0"`) {
		t.Fatalf("configured status: %v %s", err, status)
	}
	plan, err = callBallastMCP("ballast_plan", mcpToolArgs{Root: project})
	if err != nil || !strings.Contains(plan, `"suggestedAction":"upgrade"`) {
		t.Fatalf("configured plan: %v %s", err, plan)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: project, Action: "install", Confirm: true, Targets: []string{"codex"}}); err == nil || !strings.Contains(err.Error(), "already has") {
		t.Fatalf("duplicate install accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatal("read-only calls or rejected writes changed the project")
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
	if !strings.Contains(calls[1], "--target claude,codex") || !strings.Contains(calls[1], "--task-system none") {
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

func TestMCPConfigurePreservesSkillOnlyInstallAndRefreshesResult(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, ".rulesrc.json")
	if err := os.WriteFile(config, []byte(`{"targets":["codex"],"languages":["go"],"paths":{"go":["."]},"agents":[],"skills":["ballast-audit"],"taskSystem":"none","deploymentModel":"none","ballastVersion":"5.24.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := mcpInvokeCLI
	t.Cleanup(func() { mcpInvokeCLI = previous })
	mcpInvokeCLI = func(_ string, args ...string) (string, error) {
		if !slices.Contains(args, "claude,codex") {
			t.Fatalf("configure dropped existing target: %v", args)
		}
		if slices.Contains(args, "--agent") {
			t.Fatalf("skill-only configuration acquired rules: %v", args)
		}
		if !slices.Contains(args, "--skill") {
			t.Fatalf("skill-only configuration lost skills: %v", args)
		}
		if err := os.WriteFile(config, []byte(`{"targets":["codex","claude"],"languages":["go"],"paths":{"go":["."]},"agents":[],"skills":["ballast-audit"],"taskSystem":"jira","deploymentModel":"none","ballastVersion":"6.0.0"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		return "ok", nil
	}
	result, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "configure", Targets: []string{"claude"}, TaskSystem: "jira", Confirm: true, AllowExisting: true})
	if err != nil || !strings.Contains(result, `"taskSystem":"jira"`) || !strings.Contains(result, `"projectVersion":"6.0.0"`) || !strings.Contains(result, `"targets":["codex","claude"]`) {
		t.Fatalf("stale configure response: %v %s", err, result)
	}
}

func TestMCPManagedUpgradeSurvivesDiscoveryLimit(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".rulesrc.json"), []byte(`{"targets":["codex"],"languages":["go"],"paths":{"go":["."]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("file-%02d.go", i)), []byte("package sample\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	previousLimit, previousInvoke := mcpDiscoveryLimit, mcpInvokeCLI
	mcpDiscoveryLimit = 2
	mcpInvokeCLI = func(_ string, args ...string) (string, error) {
		if !slices.Equal(args, []string{"upgrade", "--patch"}) {
			t.Fatalf("unexpected upgrade command: %v", args)
		}
		return "ok", nil
	}
	t.Cleanup(func() { mcpDiscoveryLimit, mcpInvokeCLI = previousLimit, previousInvoke })
	plan, err := callBallastMCP("ballast_plan", mcpToolArgs{Root: root})
	if err != nil || !strings.Contains(plan, `"discoveryIncomplete":true`) || !strings.Contains(plan, "Review the saved configuration") {
		t.Fatalf("bounded plan did not disclose incomplete discovery: %v %s", err, plan)
	}
	result, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "upgrade", Confirm: true, AllowExisting: true})
	if err != nil || !strings.Contains(result, `"applied":"upgrade"`) {
		t.Fatalf("managed upgrade blocked by discovery limit: %v %s", err, result)
	}
}

func TestMCPPreflightRejectsExternalBackendBinDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires developer mode on Windows; the path check is platform independent")
	}
	root := t.TempDir()
	outside := t.TempDir()
	binParent := filepath.Join(root, ".ballast", "tools", "typescript", "node_modules")
	if err := os.MkdirAll(binParent, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "ballast-typescript"), []byte("external"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(binParent, ".bin")); err != nil {
		t.Fatal(err)
	}
	if err := preflightMCPWrites(root, []string{"codex"}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("external .bin directory accepted: %v", err)
	}
}

func TestMCPInstallIgnoresUnselectedAgentSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires developer mode on Windows")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	unrelated := t.TempDir()
	if err := os.Symlink(unrelated, filepath.Join(root, ".claude")); err != nil {
		t.Fatal(err)
	}
	previous := mcpInvokeCLI
	t.Cleanup(func() { mcpInvokeCLI = previous })
	mcpInvokeCLI = func(_ string, args ...string) (string, error) {
		if !slices.Contains(args, "codex") || slices.Contains(args, "claude") {
			t.Fatalf("install crossed into unselected Claude target: %v", args)
		}
		return "ok", os.WriteFile(filepath.Join(root, ".rulesrc.json"), []byte(`{"targets":["codex"]}`), 0o600)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "install", Targets: []string{"codex"}, Confirm: true}); err != nil {
		t.Fatalf("unselected symlink blocked Codex install: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(root, ".claude")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("unselected custom surface changed: %v", err)
	}
}

func TestGeminiFallbackRejectsDanglingExternalAgentsLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires developer mode on Windows")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".rulesrc.json"), []byte(`{"targets":["gemini"],"languages":["go"],"paths":{"go":["."]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "GEMINI.md"), []byte("# Existing Gemini guidance\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "external-agents.md")
	link := filepath.Join(root, "AGENTS.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "upgrade", Confirm: true, AllowExisting: true}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("Gemini MCP apply accepted fallback symlink: %v", err)
	}
	plan := &monorepoPlan{Targets: []string{"gemini"}, Config: monorepoConfig{Targets: []string{"gemini"}}}
	if err := updateMonorepoSupportFiles(root, plan, []string{"--patch"}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("direct Gemini fallback followed symlink: %v", err)
	}
	if _, err := os.Lstat(outside); !os.IsNotExist(err) {
		t.Fatalf("external target was created: %v", err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("custom AGENTS.md link was replaced: %v", err)
	}
}

func TestMCPReviewSkillRequiresExplicitReviewer(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	previous := mcpInvokeCLI
	t.Cleanup(func() { mcpInvokeCLI = previous })
	called := false
	mcpInvokeCLI = func(_ string, args ...string) (string, error) {
		called = true
		if !slices.Contains(args, "bosun") || !slices.Contains(args, "--code-reviewer") {
			t.Fatalf("explicit reviewer was not forwarded: %v", args)
		}
		if err := os.WriteFile(filepath.Join(root, ".rulesrc.json"), []byte(`{"targets":["codex"],"skills":["github-pr-review-cycle"],"codeReviewer":"bosun"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		return "ok", nil
	}
	args := mcpToolArgs{Root: root, Action: "install", Targets: []string{"codex"}, Skills: []string{"github-pr-review-cycle"}, Confirm: true}
	if _, err := callBallastMCP("ballast_apply", args); err == nil || !strings.Contains(err.Error(), "select codeReviewer") {
		t.Fatalf("reviewer was inferred without evidence: %v", err)
	}
	args.CodeReviewer = "skill:../other"
	if _, err := callBallastMCP("ballast_apply", args); err == nil || !strings.Contains(err.Error(), "invalid --code-reviewer") {
		t.Fatalf("unsafe reviewer was accepted: %v", err)
	}
	args.CodeReviewer = "bosun"
	result, err := callBallastMCP("ballast_apply", args)
	if err != nil || !called || !strings.Contains(result, `"codeReviewer":"bosun"`) {
		t.Fatalf("explicit reviewer install failed: %v %s", err, result)
	}
}

func TestMCPRejectsUnsafeSelectionsBeforeInvokingInstaller(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	previous := mcpInvokeCLI
	mcpInvokeCLI = func(_ string, _ ...string) (string, error) {
		t.Fatal("installer invoked for invalid selection")
		return "", nil
	}
	t.Cleanup(func() { mcpInvokeCLI = previous })
	for _, test := range []struct {
		name string
		args mcpToolArgs
	}{
		{"too many targets", mcpToolArgs{Targets: []string{"claude", "codex", "gemini", "cursor", "opencode", "claude"}}},
		{"unknown target", mcpToolArgs{Targets: []string{"private"}}},
		{"path-like agent", mcpToolArgs{Targets: []string{"codex"}, Agents: []string{"../private"}}},
		{"all agents sentinel", mcpToolArgs{Targets: []string{"codex"}, Agents: []string{"all"}}},
		{"flag-like skill", mcpToolArgs{Targets: []string{"codex"}, Skills: []string{"--force"}}},
		{"all skills reviewer bypass", mcpToolArgs{Targets: []string{"codex"}, Skills: []string{"all"}}},
		{"invalid reviewer", mcpToolArgs{Targets: []string{"codex"}, Skills: []string{"github-pr-review-cycle"}, CodeReviewer: "skill:../private"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := test.args
			args.Root, args.Action, args.Confirm = root, "install", true
			if _, err := callBallastMCP("ballast_apply", args); err == nil {
				t.Fatal("unsafe selection accepted")
			}
			if _, err := os.Lstat(filepath.Join(root, ".rulesrc.json")); !os.IsNotExist(err) {
				t.Fatalf("rejected selection wrote config: %v", err)
			}
		})
	}
}

func TestMCPApplyPreflightsSelectedSurfaceBeforeInstaller(t *testing.T) {
	root := filepath.Join(t.TempDir(), "repo with spaces")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A provider sandbox can expose an instruction surface as a file while
	// refusing directory creation. Detect this before any backend writes.
	blocked := filepath.Join(root, ".codex")
	if err := os.WriteFile(blocked, []byte("custom provider content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := mcpInvokeCLI
	mcpInvokeCLI = func(_ string, _ ...string) (string, error) {
		t.Fatal("installer invoked before selected surface write check")
		return "", nil
	}
	t.Cleanup(func() { mcpInvokeCLI = previous })
	_, err := callBallastMCP("ballast_apply", mcpToolArgs{
		Root: root, Action: "install", Targets: []string{"codex"},
		Confirm: true, AllowExisting: true,
	})
	if err == nil || !strings.Contains(err.Error(), "surface is not writable") {
		t.Fatalf("blocked selected surface was accepted: %v", err)
	}
	content, err := os.ReadFile(blocked)
	if err != nil || string(content) != "custom provider content\n" {
		t.Fatalf("custom provider content changed: %q, %v", content, err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".rulesrc.json")); !os.IsNotExist(err) {
		t.Fatalf("failed preflight left project config: %v", err)
	}
}

func TestMCPExplicitEmptyAgentsInstallsSkillOnly(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, ".rulesrc.json")
	previous := mcpInvokeCLI
	called := false
	mcpInvokeCLI = func(_ string, args ...string) (string, error) {
		called = true
		if slices.Contains(args, "--agent") || !slices.Contains(args, "ballast-audit") {
			t.Fatalf("skill-only selection changed: %v", args)
		}
		return "ok", os.WriteFile(config, []byte(`{"targets":["codex"],"agents":[],"skills":["ballast-audit"],"taskSystem":"none"}`), 0o600)
	}
	t.Cleanup(func() { mcpInvokeCLI = previous })
	var selection mcpToolArgs
	if err := json.Unmarshal([]byte(`{"action":"install","targets":["codex"],"agents":[],"skills":["ballast-audit"],"confirm":true}`), &selection); err != nil {
		t.Fatal(err)
	}
	selection.Root = root
	result, err := callBallastMCP("ballast_apply", selection)
	if err != nil || !called || !strings.Contains(result, `"agents":[]`) {
		t.Fatalf("skill-only install failed: %v %s", err, result)
	}
}

func TestMCPRejectsSelectionsInstallerCannotRepresent(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	previous := mcpInvokeCLI
	mcpInvokeCLI = func(_ string, _ ...string) (string, error) {
		t.Fatal("installer invoked for selection it cannot represent")
		return "", nil
	}
	t.Cleanup(func() { mcpInvokeCLI = previous })
	_, err := callBallastMCP("ballast_apply", mcpToolArgs{
		Root: root, Action: "install", Targets: []string{"codex"},
		Agents: []string{"docs"}, Skills: []string{}, Confirm: true,
	})
	if err == nil || !strings.Contains(err.Error(), "empty skills selection") {
		t.Fatalf("empty skills selection silently used defaults: %v", err)
	}
	config := filepath.Join(root, ".rulesrc.json")
	if err := os.WriteFile(config, []byte(`{"targets":["codex"],"agents":["docs"],"skills":["ballast-audit"],"taskSystem":"none"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = callBallastMCP("ballast_apply", mcpToolArgs{
		Root: root, Action: "configure", Targets: []string{"codex"},
		Agents: []string{}, Confirm: true, AllowExisting: true,
	})
	if err == nil || !strings.Contains(err.Error(), "clearing saved agents") {
		t.Fatalf("empty configured agents silently restored saved rules: %v", err)
	}
}

func TestMCPConfigurePreservesSavedReviewer(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, ".rulesrc.json")
	if err := os.WriteFile(config, []byte(`{"targets":["codex"],"agents":["docs"],"skills":["github-pr-review-cycle"],"codeReviewer":"bosun","taskSystem":"none"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := mcpInvokeCLI
	mcpInvokeCLI = func(_ string, args ...string) (string, error) {
		if !slices.Contains(args, "claude,codex") || !slices.Contains(args, "bosun") {
			t.Fatalf("configure discarded saved target or reviewer: %v", args)
		}
		return "ok", os.WriteFile(config, []byte(`{"targets":["claude","codex"],"agents":["docs"],"skills":["github-pr-review-cycle"],"codeReviewer":"bosun","taskSystem":"none"}`), 0o600)
	}
	t.Cleanup(func() { mcpInvokeCLI = previous })
	result, err := callBallastMCP("ballast_apply", mcpToolArgs{Root: root, Action: "configure", Targets: []string{"claude"}, Confirm: true, AllowExisting: true})
	if err != nil || !strings.Contains(result, `"codeReviewer":"bosun"`) || !strings.Contains(result, `"targets":["claude","codex"]`) {
		t.Fatalf("saved reviewer omitted from result: %v %s", err, result)
	}
}

func TestMCPRejectsNestedGitModuleRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(root, "module")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "go.mod"), []byte("module example.com/module\n\ngo 1.23\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := checkedMCPRoot(nested); err == nil {
		t.Fatal("nested module accepted as repository root")
	}
	if err := os.Mkdir(filepath.Join(nested, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := checkedMCPRoot(nested); err != nil || got != nested {
		t.Fatalf("nested repository rejected: %s %v", got, err)
	}
	if got, err := checkedMCPRoot(root); err != nil || got != root {
		t.Fatalf("repository root rejected: %s %v", got, err)
	}
}

func TestMCPAcceptsSupportedStandaloneProjectMarkers(t *testing.T) {
	for _, marker := range []string{"requirements.txt", "tsconfig.json", "Dockerfile", "compose.yaml", "docker-compose.yml"} {
		t.Run(marker, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, marker), []byte("# project\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			result, err := callBallastMCP("ballast_inspect", mcpToolArgs{Root: root})
			if err != nil || !strings.Contains(result, `"managed":false`) {
				t.Fatalf("standalone %s rejected: %v %s", marker, err, result)
			}
		})
	}
}

func TestMCPDiscoveryChecksCancellationAndScanBound(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go.mod", "requirements.txt", "tsconfig.json"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("project\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	previous := walkDirFunc
	t.Cleanup(func() { walkDirFunc = previous })
	walkDirFunc = func(path string, visit fs.WalkDirFunc) error {
		return filepath.WalkDir(path, func(current string, entry fs.DirEntry, err error) error {
			if filepath.Base(current) == "go.mod" {
				cancel()
			}
			return visit(current, entry, err)
		})
	}
	if _, err := callBallastMCPContext(ctx, "ballast_inspect", mcpToolArgs{Root: root}); !errors.Is(err, context.Canceled) {
		t.Fatalf("discovery ignored cancellation: %v", err)
	}
	walkDirFunc = previous
	if _, err := detectRepoProfilesWithConfigContext(context.Background(), root, nil, 2); err == nil || !strings.Contains(err.Error(), "exceeds 2 entries") {
		t.Fatalf("discovery ignored scan bound: %v", err)
	}
}

func TestMCPAuditRedactsProviderPaths(t *testing.T) {
	report := "claude reference: missing (/private/claude/CLAUDE.md)\ncodex reference: configured (version dev) (/private/codex/AGENTS.md)\ncodex discoverability: unknown (AGENTS.override.md takes precedence: /private/codex/AGENTS.override.md)\nproject security: partial\n"
	redacted := redactMCPAuditPaths(report)
	if strings.Contains(redacted, "/private/") || !strings.Contains(redacted, "claude reference: missing") || !strings.Contains(redacted, "codex reference: configured") || !strings.Contains(redacted, "codex discoverability: unknown") || !strings.Contains(redacted, "project security: partial") {
		t.Fatalf("unexpected redaction: %q", redacted)
	}
	shadowed := redactMCPAuditPaths("codex discoverability: shadowed (AGENTS.override.md takes precedence: /private/codex/AGENTS.override.md)")
	if strings.Contains(shadowed, "/private/") || !strings.Contains(shadowed, "codex discoverability: shadowed") {
		t.Fatalf("shadowed override was concealed or path leaked: %s", shadowed)
	}
	parenthesized := redactMCPAuditPaths("codex reference: configured (version dev) (/private/work (secret)/codex/AGENTS.md)")
	if strings.Contains(parenthesized, "/private/") || strings.Contains(parenthesized, "secret") || !strings.Contains(parenthesized, "codex reference: configured") {
		t.Fatalf("parenthesized provider path leaked: %s", parenthesized)
	}
}

func TestPrivateAuditFormatsStatusWithoutProviderPaths(t *testing.T) {
	_, _, _ = rulesTestHomes(t)
	codex := filepath.Join(t.TempDir(), "codex (work)")
	t.Setenv("CODEX_HOME", codex)
	if code := runUserRules([]string{"install", "--target", "codex"}); code != 0 {
		t.Fatal(code)
	}
	report := captureStdout(t, func() {
		if code := runUserRules([]string{"audit", "--no-provider-paths"}); code != 0 {
			t.Fatalf("private audit failed: %d", code)
		}
	})
	if strings.Contains(report, codex) || strings.Contains(report, "codex (work)") || !strings.Contains(report, "codex reference: configured (version") || !strings.Contains(report, "(provider path withheld)") {
		t.Fatalf("private audit leaked provider path or lost status: %s", report)
	}
}

func TestBoundedMCPOutputKeepsOnlyPrefix(t *testing.T) {
	output := boundedMCPOutput{limit: 32 * 1024}
	data := bytes.Repeat([]byte("x"), 100*1024)
	if n, err := output.Write(data); err != nil || n != len(data) {
		t.Fatalf("write: %d %v", n, err)
	}
	if output.Len() != output.limit || !output.truncated {
		t.Fatalf("unbounded output: %d bytes", output.Len())
	}
}

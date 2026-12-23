package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func rulesTestHomes(t *testing.T) (string, string, string) {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home with spaces")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	data := filepath.Join(home, "custom data")
	t.Setenv("XDG_DATA_HOME", data)
	claude := filepath.Join(home, "claude config")
	codex := filepath.Join(home, "codex home")
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CODEX_HOME", codex)
	original := version
	t.Cleanup(func() { version = original })
	version = "9.9.9"
	return data, claude, codex
}

func TestUserRulesRejectRelativeProviderOverrideWithoutWriting(t *testing.T) {
	data, _, _ := rulesTestHomes(t)
	t.Setenv("CODEX_HOME", "relative-codex")
	if code := run([]string{"user-rules", "install"}); code == 0 {
		t.Fatal("relative provider override accepted")
	}
	if _, err := os.Stat(filepath.Join(data, "ballast", "sdlc", "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("bundle partially installed: %v", err)
	}
}

func TestUserRulesReferenceIntegrityAndVersionPolicy(t *testing.T) {
	_, _, _ = rulesTestHomes(t)
	core := filepath.Join(t.TempDir(), "core rules.md")
	block := rulesBlock("claude", core)
	if _, _, state := rulesBlockState(block); state != "configured" {
		t.Fatal(state)
	}
	for _, test := range []struct {
		name, content, want string
	}{
		{"orphan end", rulesEnd, "drifted"},
		{"orphan begin", rulesBegin, "drifted"},
		{"missing end", strings.Replace(block, rulesEnd, "", 1), "drifted"},
		{"duplicate end", block + rulesEnd, "drifted"},
		{"missing marker terminator", strings.Replace(block, "-->", "--", 1), "drifted"},
		{"missing body newline", strings.Replace(block, "-->\n", "-->", 1), "drifted"},
		{"missing version", strings.Replace(block, "version=9.9.9 ", "", 1), "drifted"},
		{"duplicate marker", block + "\n" + block, "drifted"},
		{"edited import", strings.Replace(block, "@"+claudeImportPath(core, runtime.GOOS == "windows"), "@/unrelated", 1), "drifted"},
		{"newer version", strings.Replace(block, "version=9.9.9", "version=10.0.0", 1), "newer"},
		{"older version", strings.Replace(block, "version=9.9.9", "version=9.9.8", 1), "outdated"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, _, state := rulesBlockState(test.content)
			if state != test.want {
				t.Fatalf("state = %s, want %s", state, test.want)
			}
			updated, err := replaceRulesBlock(test.content, block)
			if test.want == "newer" || test.want == "drifted" {
				if err == nil {
					t.Fatal("edited or newer reference was overwritten")
				}
			} else if err != nil || updated != block {
				t.Fatalf("old reference did not upgrade: %v", err)
			}
		})
	}
}

func TestUserRulesRejectsDriftedRegistryAndNewerBundle(t *testing.T) {
	data, _, _ := rulesTestHomes(t)
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	dir := filepath.Join(data, "ballast", "sdlc")
	registry := filepath.Join(dir, rulesReferencesName)
	original, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry, append(original, []byte("edited")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"user-rules", "install"}); code == 0 {
		t.Fatal("drifted reference registry was overwritten")
	}
	if err := os.WriteFile(registry, original, 0o600); err != nil {
		t.Fatal(err)
	}
	core := filepath.Join(dir, "AGENTS.md")
	content, err := os.ReadFile(core)
	if err != nil {
		t.Fatal(err)
	}
	newer := strings.Replace(string(content), "version=9.9.9", "version=10.0.0", 1)
	if err := os.WriteFile(core, []byte(newer), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"user-rules", "install"}); code == 0 {
		t.Fatal("newer shared rules were downgraded")
	}
	if got, err := os.ReadFile(core); err != nil || string(got) != newer {
		t.Fatalf("newer rules changed: %v", err)
	}
}

func TestUserRulesStatusIncludesSharedBundleIntegrity(t *testing.T) {
	data, _, _ := rulesTestHomes(t)
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
	original, err := os.ReadFile(core)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(core); err != nil {
		t.Fatal(err)
	}
	status := captureStdout(t, func() { _ = run([]string{"user-rules", "status"}) })
	if strings.Contains(status, "claude: configured") || strings.Contains(status, "codex: configured") || !strings.Contains(status, "shared bundle missing") {
		t.Fatal(status)
	}
	if err := os.WriteFile(core, append(original, []byte("edited")...), 0o644); err != nil {
		t.Fatal(err)
	}
	status = captureStdout(t, func() { _ = run([]string{"user-rules", "status"}) })
	if strings.Contains(status, "claude: configured") || strings.Contains(status, "codex: configured") || !strings.Contains(status, "shared bundle drifted") {
		t.Fatal(status)
	}
}

func TestUserRulesStatusDoesNotTrustUnreadableBundleEntry(t *testing.T) {
	data, _, _ := rulesTestHomes(t)
	if code := runUserRules([]string{"install"}); code != 0 {
		t.Fatal(code)
	}
	core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
	if err := os.Remove(core); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(core, 0o700); err != nil {
		t.Fatal(err)
	}
	status := captureStdout(t, func() { _ = runUserRules([]string{"status"}) })
	if !strings.Contains(status, "shared bundle inaccessible") || strings.Contains(status, "claude: configured") || strings.Contains(status, "codex: configured") {
		t.Fatalf("inaccessible guidance was reported as configured: %s", status)
	}
}

func TestUserRulesRemovalRetainsCodexOverrideReference(t *testing.T) {
	data, _, codex := rulesTestHomes(t)
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
	override := filepath.Join(codex, "AGENTS.override.md")
	if err := os.WriteFile(override, []byte("Read "+core+" for SDLC guidance.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"user-rules", "remove"}); code != 0 {
		t.Fatal(code)
	}
	if _, err := os.Stat(core); err != nil {
		t.Fatal("override reference was stranded")
	}
	if err := os.Remove(override); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"user-rules", "remove"}); code != 0 {
		t.Fatal(code)
	}
	if _, err := os.Stat(core); !os.IsNotExist(err) {
		t.Fatalf("unreferenced bundle retained: %v", err)
	}
}

func TestUserRulesRemovalRetainsCodexOverrideReferenceForms(t *testing.T) {
	for _, form := range []string{"native", "quoted", "slash"} {
		t.Run(form, func(t *testing.T) {
			data, _, codex := rulesTestHomes(t)
			if code := runUserRules([]string{"install", "--target", "codex"}); code != 0 {
				t.Fatal(code)
			}
			core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
			reference := core
			switch form {
			case "quoted":
				reference = fmt.Sprintf("%q", core)
			case "slash":
				reference = filepath.ToSlash(core)
			}
			if err := os.WriteFile(filepath.Join(codex, "AGENTS.override.md"), []byte("Read "+reference+" for software work.\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if code := runUserRules([]string{"remove", "--target", "codex"}); code != 0 {
				t.Fatal(code)
			}
			if _, err := os.Stat(core); err != nil {
				t.Fatalf("%s override was stranded: %v", form, err)
			}
		})
	}
}

func TestScopedRemovalRetainsUnmarkedClaudeImport(t *testing.T) {
	data, claude, _ := rulesTestHomes(t)
	if code := runUserRules([]string{"install"}); code != 0 {
		t.Fatal(code)
	}
	core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
	custom := "Custom Claude instructions.\n@" + claudeImportPath(core, runtime.GOOS == "windows") + "\n"
	provider := filepath.Join(claude, "CLAUDE.md")
	if err := os.WriteFile(provider, []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := runUserRules([]string{"remove", "--target", "codex"}); code != 0 {
		t.Fatal(code)
	}
	if _, err := os.Stat(core); err != nil {
		t.Fatalf("scoped removal stranded custom Claude import: %v", err)
	}
	if got, err := os.ReadFile(provider); err != nil || string(got) != custom {
		t.Fatalf("custom Claude instructions changed: %q, %v", got, err)
	}
}

func TestAuditClassifiesInaccessibleNewerAndMispointedGuidance(t *testing.T) {
	for _, scenario := range []string{"bundle directory", "newer bundle", "wrong core", "unreadable provider"} {
		t.Run(scenario, func(t *testing.T) {
			data, _, codex := rulesTestHomes(t)
			if scenario == "unreadable provider" && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("permission fixture requires non-root Unix")
			}
			if code := runUserRules([]string{"install", "--target", "codex"}); code != 0 {
				t.Fatal(code)
			}
			core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
			provider := filepath.Join(codex, "AGENTS.md")
			switch scenario {
			case "bundle directory":
				if err := os.Remove(core); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(core, 0o700); err != nil {
					t.Fatal(err)
				}
			case "newer bundle":
				body, err := os.ReadFile(core)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(core, []byte(strings.Replace(string(body), "version=9.9.9", "version=10.0.0", 1)), 0o600); err != nil {
					t.Fatal(err)
				}
			case "wrong core":
				if err := os.WriteFile(provider, []byte(rulesBlock("codex", filepath.Join(t.TempDir(), "AGENTS.md"))), 0o600); err != nil {
					t.Fatal(err)
				}
			case "unreadable provider":
				if err := os.Chmod(provider, 0o000); err != nil {
					t.Fatal(err)
				}
			}
			report := captureStdout(t, func() { _ = runUserRules([]string{"audit"}) })
			want := map[string]string{
				"bundle directory":    "bundle AGENTS.md: inaccessible",
				"newer bundle":        "bundle AGENTS.md: newer",
				"wrong core":          "codex reference: drifted",
				"unreadable provider": "codex reference: inaccessible",
			}[scenario]
			if !strings.Contains(report, want) {
				t.Fatalf("audit missed %s: %s", scenario, report)
			}
		})
	}
}

func TestPathFreeAuditDistinguishesCodexOverrideDiscoverability(t *testing.T) {
	for _, scenario := range []struct {
		name, body, want string
	}{
		{"shadowed", "Custom instructions without the shared reference.\n", "codex discoverability: shadowed"},
		{"referenced", "", "codex discoverability: unknown"},
		{"inaccessible", "", "codex discoverability: unknown (AGENTS.override.md inaccessible)"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			data, _, codex := rulesTestHomes(t)
			if code := runUserRules([]string{"install", "--target", "codex"}); code != 0 {
				t.Fatal(code)
			}
			core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
			override := filepath.Join(codex, "AGENTS.override.md")
			switch scenario.name {
			case "referenced":
				if err := os.WriteFile(override, []byte("Read "+core+" for software work.\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "inaccessible":
				if err := os.Mkdir(override, 0o700); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.WriteFile(override, []byte(scenario.body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			report := captureStdout(t, func() {
				if code := runUserRules([]string{"audit", "--no-provider-paths"}); code != 0 {
					t.Fatalf("audit returned %d", code)
				}
			})
			if !strings.Contains(report, scenario.want) || strings.Contains(report, codex) {
				t.Fatalf("incorrect or path-leaking %s report: %s", scenario.name, report)
			}
			if !strings.Contains(report, "observed-compliance: unknown") {
				t.Fatalf("configuration was misreported as compliance: %s", report)
			}
		})
	}
}

func TestUserRulesLegacyRelativeRegistryRetainsBundle(t *testing.T) {
	data, _, _ := rulesTestHomes(t)
	dir := filepath.Join(data, "ballast", "sdlc")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeRulesReferences(dir, rulesReferences{Paths: []string{"relative/AGENTS.md"}}); err != nil {
		t.Fatal(err)
	}
	keep, err := bundleHasOtherReferences(dir)
	if err != nil || !keep {
		t.Fatalf("relative legacy entry was not retained: %v", err)
	}
}

func TestUserRulesFreshRepeatAndRemove(t *testing.T) {
	data, claude, codex := rulesTestHomes(t)
	claudeFile := filepath.Join(claude, "CLAUDE.md")
	codexFile := filepath.Join(codex, "AGENTS.md")
	for _, path := range []string{claudeFile, codexFile} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("# Personal notes\nKeep my preferences.\n\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if code := run([]string{"user-rules", "install"}); code != 0 {
			t.Fatalf("install %d: %d", i, code)
		}
	}
	version = "9.9.10"
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatalf("update: %d", code)
	}
	core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
	for _, path := range []string{core, filepath.Join(data, "ballast", "sdlc", "sdlc", "01-intake.md")} {
		body, err := os.ReadFile(path)
		if err != nil || !strings.HasPrefix(string(body), rulesFileMarker+"9.9.10") {
			t.Fatalf("managed content %s: %v", path, err)
		}
	}
	coreContent, err := os.ReadFile(core)
	if err != nil || !strings.Contains(string(coreContent), "<directory containing this AGENTS.md>/sdlc/<stage filename>") {
		t.Fatalf("distributed core does not identify the stage file location: %v", err)
	}
	for _, path := range []string{claudeFile, codexFile} {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		s := string(body)
		pathReference := core
		if path == claudeFile {
			pathReference = strings.ReplaceAll(core, " ", `\ `)
		}
		if !strings.Contains(s, "# Personal notes\nKeep my preferences.") || strings.Count(s, rulesBegin) != 1 || !strings.Contains(s, pathReference) {
			t.Fatalf("provider file %s: %q", path, s)
		}
	}
	claudeBody, _ := os.ReadFile(claudeFile)
	if !strings.Contains(string(claudeBody), `\ `) {
		t.Fatal("Claude import did not escape spaces")
	}
	if code := run([]string{"user-rules", "remove"}); code != 0 {
		t.Fatal(code)
	}
	for _, path := range []string{claudeFile, codexFile} {
		body, err := os.ReadFile(path)
		if err != nil || string(body) != "# Personal notes\nKeep my preferences.\n\n" {
			t.Fatalf("custom content lost: %s %q %v", path, body, err)
		}
	}
	if _, err := os.Stat(core); !os.IsNotExist(err) {
		t.Fatalf("core remains: %v", err)
	}
}

func TestUserRulesMigratesLegacyDotfilesLink(t *testing.T) {
	_, claude, codex := rulesTestHomes(t)
	old := filepath.Join(t.TempDir(), "dotfiles", "agents")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(old, "AGENTS.md")
	if err := os.WriteFile(oldFile, []byte("# Global Agent Rules\nold\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(claude, "CLAUDE.md"), filepath.Join(codex, "AGENTS.md")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(oldFile, path); err != nil {
			t.Fatal(err)
		}
	}
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	for _, path := range []string{filepath.Join(claude, "CLAUDE.md"), filepath.Join(codex, "AGENTS.md")} {
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("not migrated: %s %v", path, err)
		}
	}
	body, _ := os.ReadFile(oldFile)
	if string(body) != "# Global Agent Rules\nold\n" {
		t.Fatal("legacy source changed")
	}
}

func TestUserRulesPreservesUnrelatedAgentSymlink(t *testing.T) {
	data, claude, _ := rulesTestHomes(t)
	old := filepath.Join(t.TempDir(), "personal", "agents")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(old, "AGENTS.md")
	if err := os.WriteFile(oldFile, []byte("# Global Agent Rules\nCustom instructions.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(claude, 0o755); err != nil {
		t.Fatal(err)
	}
	provider := filepath.Join(claude, "CLAUDE.md")
	if err := os.Symlink(oldFile, provider); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"user-rules", "install"}); code == 0 {
		t.Fatal("unrelated symlink was migrated")
	}
	if info, err := os.Lstat(provider); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("unrelated symlink changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "ballast", "sdlc", "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("bundle installed after preflight failure: %v", err)
	}
}

func TestUserRulesLockSerializesWriters(t *testing.T) {
	data, _, _ := rulesTestHomes(t)
	dir := filepath.Join(data, "ballast", "sdlc")
	firstUnlock, err := lockUserRules(dir)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		close(entered)
		unlock, err := lockUserRules(dir)
		if err == nil {
			unlock()
		}
		finished <- err
	}()
	<-entered
	select {
	case err := <-finished:
		t.Fatalf("second writer entered before first released lock: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	firstUnlock()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second writer did not acquire released lock")
	}
}

func TestUserRulesDefaultHomesAndWindowsImport(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	dataDir := filepath.Join(home, ".local", "share", "ballast", "sdlc")
	if runtime.GOOS == "windows" {
		base, err := os.UserConfigDir()
		if err != nil {
			t.Fatal(err)
		}
		dataDir = filepath.Join(base, "ballast", "sdlc")
	}
	for _, path := range []string{filepath.Join(dataDir, "AGENTS.md"), filepath.Join(home, ".claude", "CLAUDE.md"), filepath.Join(home, ".codex", "AGENTS.md")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("default path %s: %v", path, err)
		}
	}
	if got := claudeImportPath(`C:\Users\Mark Allen\rules.md`, true); got != `C:/Users/Mark\ Allen/rules.md` {
		t.Fatalf("Windows Claude import: %q", got)
	}
}

func TestUserRulesRemovePreservesBundleUsedByOtherProviderHomes(t *testing.T) {
	data, claudeA, codexA := rulesTestHomes(t)
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
	claudeB := filepath.Join(t.TempDir(), "other claude")
	codexB := filepath.Join(t.TempDir(), "other codex")
	t.Setenv("CLAUDE_CONFIG_DIR", claudeB)
	t.Setenv("CODEX_HOME", codexB)
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	if code := run([]string{"user-rules", "remove"}); code != 0 {
		t.Fatal(code)
	}
	if _, err := os.Stat(core); err != nil {
		t.Fatalf("bundle still referenced by first homes: %v", err)
	}
	for _, path := range []string{filepath.Join(claudeA, "CLAUDE.md"), filepath.Join(codexA, "AGENTS.md")} {
		body, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(body), rulesBegin) {
			t.Fatalf("first home reference lost: %s %v", path, err)
		}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", claudeA)
	t.Setenv("CODEX_HOME", codexA)
	if code := run([]string{"user-rules", "remove"}); code != 0 {
		t.Fatal(code)
	}
	if _, err := os.Stat(core); !os.IsNotExist(err) {
		t.Fatalf("bundle remains after last reference removed: %v", err)
	}
}

func TestUserRulesRemoveKeepsUnregisteredLegacyBundle(t *testing.T) {
	data, _, _ := rulesTestHomes(t)
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	dir := filepath.Join(data, "ballast", "sdlc")
	if err := os.Remove(filepath.Join(dir, rulesReferencesName)); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"user-rules", "remove"}); code != 0 {
		t.Fatal(code)
	}
	if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Fatalf("unregistered bundle was deleted: %v", err)
	}
}

func TestUserRulesRemoveKeepsSeparateUserInstructions(t *testing.T) {
	_, claude, codex := rulesTestHomes(t)
	for _, path := range []string{filepath.Join(claude, "CLAUDE.md"), filepath.Join(codex, "AGENTS.md")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("First instruction"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	for _, path := range []string{filepath.Join(claude, "CLAUDE.md"), filepath.Join(codex, "AGENTS.md")} {
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.WriteString("Second instruction\n"); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if code := run([]string{"user-rules", "remove"}); code != 0 {
		t.Fatal(code)
	}
	for _, path := range []string{filepath.Join(claude, "CLAUDE.md"), filepath.Join(codex, "AGENTS.md")} {
		body, err := os.ReadFile(path)
		if err != nil || string(body) != "First instruction\nSecond instruction\n" {
			t.Fatalf("user instructions joined: %s %q %v", path, body, err)
		}
	}
}

func TestUserRulesPreservesPrivateProviderFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits")
	}
	_, claude, codex := rulesTestHomes(t)
	claudePath := filepath.Join(claude, "CLAUDE.md")
	if err := os.MkdirAll(claude, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudePath, []byte("private preferences\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	for _, path := range []string{claudePath, filepath.Join(codex, "AGENTS.md")} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("%s permissions widened to %04o", path, got)
		}
	}
	if code := run([]string{"user-rules", "remove"}); code != 0 {
		t.Fatal(code)
	}
	info, err := os.Stat(claudePath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private mode after uninstall: %v, %v", info, err)
	}
}

func TestUserRulesPreservesUnrelatedSymlinkAndRejectsRelativeDataHome(t *testing.T) {
	data, claude, codex := rulesTestHomes(t)
	path := filepath.Join(codex, "AGENTS.md")
	if err := os.MkdirAll(codex, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "custom.md")
	if err := os.WriteFile(target, []byte("custom"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"user-rules", "install"}); code == 0 {
		t.Fatal("unrelated symlink was accepted")
	}
	if _, err := os.Stat(filepath.Join(claude, "CLAUDE.md")); !os.IsNotExist(err) {
		t.Fatalf("partial provider install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "ballast", "sdlc", "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("partial bundle install: %v", err)
	}
	body, _ := os.ReadFile(target)
	if string(body) != "custom" {
		t.Fatal("unrelated target changed")
	}
	t.Setenv("XDG_DATA_HOME", "relative")
	if code := run([]string{"user-rules", "install"}); code == 0 {
		t.Fatal("relative XDG_DATA_HOME was accepted")
	}
}

func TestUserRulesAuditGenericAndProjectGaps(t *testing.T) {
	data, claude, codex := rulesTestHomes(t)
	t.Chdir(t.TempDir())
	output := captureStdout(t, func() {
		if code := run([]string{"user-rules", "audit"}); code != 0 {
			t.Fatal(code)
		}
	})
	for _, expected := range []string{"bundle AGENTS.md: missing", "claude reference: missing", "codex reference: missing", "observed-compliance: unknown", "project: generic"} {
		if !strings.Contains(output, expected) {
			t.Fatalf("missing %q in %s", expected, output)
		}
	}
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	output = captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
	for _, expected := range []string{"bundle AGENTS.md: configured (version 9.9.9)", "claude reference: configured", "codex reference: configured", "project: generic"} {
		if !strings.Contains(output, expected) {
			t.Fatalf("missing %q in %s", expected, output)
		}
	}
	// A configured reference is not evidence that either model loaded or obeyed it.
	if !strings.Contains(output, "observed-compliance: unknown") {
		t.Fatal(output)
	}
	if err := os.WriteFile(filepath.Join(codex, "AGENTS.override.md"), []byte("# Override\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	output = captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "codex discoverability: shadowed (AGENTS.override.md takes precedence") {
		t.Fatal(output)
	}
	project := t.TempDir()
	t.Chdir(project)
	if err := os.WriteFile(".rulesrc.json", []byte(`{"targets":["claude","codex"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	output = captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project security mapping: missing") || !strings.Contains(output, "project codex guidance: missing") {
		t.Fatal(output)
	}
	if err := os.WriteFile("AGENTS.md", []byte("# Security\nUse the project review policy.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	output = captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project security mapping: missing") || !strings.Contains(output, "control effectiveness unknown") {
		t.Fatal(output)
	}
	policy := "Risk assessment and threat model; trust boundary and input validation; authentication and authorization; least privilege and secret handling; dependency scan and provenance; security tests and review; deployment rollback; vulnerability monitoring; telemetry redaction.\n"
	if err := os.WriteFile("SECURITY.md", []byte(policy), 0o644); err != nil {
		t.Fatal(err)
	}
	output = captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project security mapping: documented (9/9 topics") || !strings.Contains(output, "concrete control unknown") {
		t.Fatal(output)
	}
	_ = data
	_ = claude
	_ = codex
}

func TestUserRulesAuditClassifiesInvalidProjectControls(t *testing.T) {
	_, _, _ = rulesTestHomes(t)
	project := t.TempDir()
	t.Chdir(project)
	for _, test := range []struct {
		config, want string
	}{
		{`{`, "project: drifted (.rulesrc.json:"},
		{`{"targets":["unknown"]}`, "project targets: unknown (unsupported target"},
		{`{"targets":["cursor"]}`, "project cursor guidance: missing"},
	} {
		if err := os.WriteFile(".rulesrc.json", []byte(test.config), 0o600); err != nil {
			t.Fatal(err)
		}
		output := captureStdout(t, func() { _ = run([]string{"user-rules", "audit"}) })
		if !strings.Contains(output, test.want) || !strings.Contains(output, "observed-compliance: unknown") {
			t.Fatalf("audit did not classify %q: %s", test.config, output)
		}
	}
	if err := os.WriteFile(".rulesrc.json", []byte(`{"targets":["cursor","codex"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(".cursor", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(".cursor", "rules"), []byte("custom"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(".codex", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("AGENTS.md", 0o700); err != nil {
		t.Fatal(err)
	}
	output := captureStdout(t, func() { _ = run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project cursor guidance: inaccessible") || !strings.Contains(output, "project codex guidance: inaccessible") {
		t.Fatal(output)
	}
}

func TestUserRulesAuditRejectsDanglingRuleLink(t *testing.T) {
	_, _, _ = rulesTestHomes(t)
	project := t.TempDir()
	t.Chdir(project)
	if err := os.WriteFile(".rulesrc.json", []byte(`{"targets":["cursor"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(".cursor", "rules"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing.mdc", filepath.Join(".cursor", "rules", "security.mdc")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	output := captureStdout(t, func() { _ = run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project cursor guidance: inaccessible") || strings.Contains(output, "project cursor guidance: configured") {
		t.Fatal(output)
	}
}

func TestUserRulesAuditMapsPluralTrustBoundaries(t *testing.T) {
	_, _, _ = rulesTestHomes(t)
	project := t.TempDir()
	t.Chdir(project)
	if err := os.WriteFile("SECURITY.md", []byte("## Trust boundaries and input\nNo external input in this local fixture.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	output := captureStdout(t, func() { _ = run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project security trust boundaries and input: guidance found (SECURITY.md)") {
		t.Fatal(output)
	}
	if !strings.Contains(output, "concrete control unknown") || !strings.Contains(output, "observed-compliance: unknown") {
		t.Fatal("static guidance was incorrectly treated as observed control effectiveness")
	}
}

func TestUserRulesAuditUsesConfiguredProjectTargets(t *testing.T) {
	_, _, _ = rulesTestHomes(t)
	project := t.TempDir()
	t.Chdir(project)
	policy := "Risk assessment and threat model; trust boundary and input validation; authentication and authorization; least privilege and secret handling; dependency scan and provenance; security tests and review; deployment rollback; vulnerability monitoring; telemetry redaction.\n"
	for _, tc := range []struct {
		target, path, absent string
	}{
		{"claude", "CLAUDE.md", "codex"},
		{"codex", "AGENTS.md", "claude"},
		{"gemini", "GEMINI.md", "codex"},
		{"cursor", ".cursor/rules/security.mdc", "claude"},
		{"opencode", ".opencode/common/security.md", "codex"},
	} {
		if err := os.WriteFile(".rulesrc.json", []byte(fmt.Sprintf(`{"targets":[%q]}`, tc.target)), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(tc.path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tc.path, []byte(policy), 0o644); err != nil {
			t.Fatal(err)
		}
		output := captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
		if !strings.Contains(output, "project "+tc.target+" guidance: configured") || strings.Contains(output, "project "+tc.absent+" guidance: missing") || !strings.Contains(output, "project security mapping: documented (9/9 topics") {
			t.Fatalf("single target %s: %s", tc.target, output)
		}
		if err := os.Remove(tc.path); err != nil {
			t.Fatal(err)
		}
		output = captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
		if !strings.Contains(output, "project "+tc.target+" guidance: missing") || strings.Contains(output, "project "+tc.absent+" guidance: missing") {
			t.Fatalf("missing target %s: %s", tc.target, output)
		}
	}
	if err := os.WriteFile(".rulesrc.json", []byte(`{"targets":"claude"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	output := captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project targets: unknown") || strings.Contains(output, "project codex guidance: missing") {
		t.Fatal(output)
	}
}

func TestUserRulesAuditIgnoresUnconfiguredTargetRules(t *testing.T) {
	_, _, _ = rulesTestHomes(t)
	project := t.TempDir()
	t.Chdir(project)
	if err := os.WriteFile(".rulesrc.json", []byte(`{"targets":["cursor"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("AGENTS.md", []byte("Threat model, input validation, authentication, authorization, least privilege, secrets, provenance, security tests, rollback, vulnerability monitoring, telemetry redaction.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	output := captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "project cursor guidance: missing") || !strings.Contains(output, "project security mapping: missing") || strings.Contains(output, "project codex guidance: missing") {
		t.Fatal(output)
	}
}

func TestUserRulesAuditDriftDuplicateAndStale(t *testing.T) {
	data, claude, codex := rulesTestHomes(t)
	t.Chdir(t.TempDir())
	if code := run([]string{"user-rules", "install"}); code != 0 {
		t.Fatal(code)
	}
	claudePath := filepath.Join(claude, "CLAUDE.md")
	body, _ := os.ReadFile(claudePath)
	if err := os.WriteFile(claudePath, append(body, []byte("\n"+rulesBegin)...), 0o644); err != nil {
		t.Fatal(err)
	}
	output := captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "claude reference: drifted") {
		t.Fatal(output)
	}
	if code := run([]string{"user-rules", "install"}); code == 0 {
		t.Fatal("duplicate block accepted")
	}
	if err := os.WriteFile(claudePath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
	coreBody, _ := os.ReadFile(core)
	stale := strings.Replace(string(coreBody), "version=9.9.9", "version=9.8.0", 1)
	if err := os.WriteFile(core, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}
	output = captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "bundle AGENTS.md: outdated") {
		t.Fatal(output)
	}
	if err := os.WriteFile(core, append(coreBody, []byte("custom edit")...), 0o644); err != nil {
		t.Fatal(err)
	}
	output = captureStdout(t, func() { run([]string{"user-rules", "audit"}) })
	if !strings.Contains(output, "bundle AGENTS.md: drifted") {
		t.Fatal(output)
	}
	if code := run([]string{"user-rules", "install"}); code == 0 {
		t.Fatal("edited managed file overwritten")
	}
	_ = codex
}

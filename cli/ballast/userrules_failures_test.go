package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUserRulesStatusDistinguishesOldAndNewSharedBundles(t *testing.T) {
	for _, test := range []struct{ version, want string }{
		{"9.9.8", "outdated"},
		{"10.0.0", "newer"},
	} {
		t.Run(test.want, func(t *testing.T) {
			data, _, _ := rulesTestHomes(t)
			if code := runUserRules([]string{"install"}); code != 0 {
				t.Fatal(code)
			}
			core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
			body, err := os.ReadFile(core)
			if err != nil {
				t.Fatal(err)
			}
			changed := strings.Replace(string(body), "version=9.9.9", "version="+test.version, 1)
			if err := os.WriteFile(core, []byte(changed), 0o644); err != nil {
				t.Fatal(err)
			}
			if state := userRulesBundleState(filepath.Dir(core)); !strings.HasPrefix(state, test.want+" (AGENTS.md)") {
				t.Fatalf("bundle state = %q", state)
			}
			output := captureStdout(t, func() { _ = runUserRules([]string{"status"}) })
			if !strings.Contains(output, "shared bundle "+test.want) || strings.Contains(output, "claude: configured") {
				t.Fatalf("provider status concealed %s bundle: %s", test.want, output)
			}
		})
	}
}

func TestUserRulesInstallRejectsValidlyMarkedMalformedRegistry(t *testing.T) {
	data, claude, _ := rulesTestHomes(t)
	if code := runUserRules([]string{"install"}); code != 0 {
		t.Fatal(code)
	}
	registry := filepath.Join(data, "ballast", "sdlc", rulesReferencesName)
	badJSON := []byte("{not-json}\n")
	marked := fmt.Sprintf("%s9.9.9 checksum=%x -->\n%s", rulesFileMarker, sha256.Sum256(badJSON), badJSON)
	if err := os.WriteFile(registry, []byte(marked), 0o600); err != nil {
		t.Fatal(err)
	}
	provider := filepath.Join(claude, "CLAUDE.md")
	before, err := os.ReadFile(provider)
	if err != nil {
		t.Fatal(err)
	}
	if code := runUserRules([]string{"install"}); code == 0 {
		t.Fatal("malformed reference registry accepted")
	}
	after, err := os.ReadFile(provider)
	if err != nil || string(after) != string(before) {
		t.Fatalf("provider was changed after registry failure: %v", err)
	}
}

func TestUserRulesInstallRefusesDirectoryAtProviderPathBeforeBundleWrite(t *testing.T) {
	data, _, codex := rulesTestHomes(t)
	provider := filepath.Join(codex, "AGENTS.md")
	if err := os.MkdirAll(provider, 0o700); err != nil {
		t.Fatal(err)
	}
	if code := runUserRules([]string{"install"}); code == 0 {
		t.Fatal("provider directory was replaced")
	}
	if _, err := os.Lstat(filepath.Join(data, "ballast", "sdlc", "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("bundle was partly installed: %v", err)
	}
}

func TestUserRulesRemoveKeepsBundleWhenProviderPathBecomesDirectory(t *testing.T) {
	data, _, codex := rulesTestHomes(t)
	if code := runUserRules([]string{"install"}); code != 0 {
		t.Fatal(code)
	}
	provider := filepath.Join(codex, "AGENTS.md")
	if err := os.Remove(provider); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(provider, 0o700); err != nil {
		t.Fatal(err)
	}
	if code := runUserRules([]string{"remove"}); code == 0 {
		t.Fatal("removal accepted a provider directory")
	}
	if _, err := os.Stat(filepath.Join(data, "ballast", "sdlc", "AGENTS.md")); err != nil {
		t.Fatalf("shared bundle was removed after provider failure: %v", err)
	}
}

func TestUserRulesRemovePreservesDriftedAndUnrelatedProviderPaths(t *testing.T) {
	for _, kind := range []string{"drifted", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			data, _, codex := rulesTestHomes(t)
			if code := runUserRulesForTargets([]string{"install"}, []string{"codex"}); code != 0 {
				t.Fatal(code)
			}
			provider := filepath.Join(codex, "AGENTS.md")
			if kind == "drifted" {
				body, err := os.ReadFile(provider)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(provider, append(body, []byte("\ncustom note")...), 0o600); err != nil {
					t.Fatal(err)
				}
				body, _ = os.ReadFile(provider)
				if err := os.WriteFile(provider, []byte(strings.Replace(string(body), "checksum=", "edited=", 1)), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Remove(provider); err != nil {
					t.Fatal(err)
				}
				unrelated := filepath.Join(t.TempDir(), "custom.md")
				if err := os.WriteFile(unrelated, []byte("custom instruction"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(unrelated, provider); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}
			if code := runUserRulesForTargets([]string{"remove"}, []string{"codex"}); code == 0 {
				t.Fatal("unsafe provider state was removed")
			}
			if _, err := os.Lstat(provider); err != nil {
				t.Fatalf("custom provider path changed: %v", err)
			}
			if _, err := os.Stat(filepath.Join(data, "ballast", "sdlc", "AGENTS.md")); err != nil {
				t.Fatalf("shared bundle removed after provider failure: %v", err)
			}
		})
	}
}

func TestUserRulesInstallFailsClosedOnInvalidDataAndProviderParents(t *testing.T) {
	t.Run("data parent is a file", func(t *testing.T) {
		_, _, codex := rulesTestHomes(t)
		blocked := filepath.Join(t.TempDir(), "data-file")
		if err := os.WriteFile(blocked, []byte("custom"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_DATA_HOME", blocked)
		if code := runUserRulesForTargets([]string{"install"}, []string{"codex"}); code == 0 {
			t.Fatal("installed through non-directory data home")
		}
		if _, err := os.Lstat(filepath.Join(codex, "AGENTS.md")); !os.IsNotExist(err) {
			t.Fatalf("provider changed before data-home failure: %v", err)
		}
	})
	t.Run("provider parent is a file", func(t *testing.T) {
		data, _, _ := rulesTestHomes(t)
		blocked := filepath.Join(t.TempDir(), "codex-file")
		if err := os.WriteFile(blocked, []byte("custom"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CODEX_HOME", blocked)
		if code := runUserRulesForTargets([]string{"install"}, []string{"codex"}); code == 0 {
			t.Fatal("installed through non-directory provider home")
		}
		if _, err := os.Lstat(filepath.Join(data, "ballast", "sdlc", "AGENTS.md")); !os.IsNotExist(err) {
			t.Fatalf("bundle written before provider preflight: %v", err)
		}
	})
}

func TestUserRulesInstallPreservesDamagedBundleEntry(t *testing.T) {
	data, _, codex := rulesTestHomes(t)
	if code := runUserRulesForTargets([]string{"install"}, []string{"codex"}); code != 0 {
		t.Fatal(code)
	}
	provider := filepath.Join(codex, "AGENTS.md")
	before, err := os.ReadFile(provider)
	if err != nil {
		t.Fatal(err)
	}
	core := filepath.Join(data, "ballast", "sdlc", "AGENTS.md")
	if err := os.Remove(core); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(core, 0o700); err != nil {
		t.Fatal(err)
	}
	if code := runUserRulesForTargets([]string{"install"}, []string{"codex"}); code == 0 {
		t.Fatal("damaged bundle entry was replaced")
	}
	after, err := os.ReadFile(provider)
	if err != nil || string(after) != string(before) {
		t.Fatalf("provider was modified after bundle preflight failed: %v", err)
	}
}

func TestUserRulesScopedRemoveIgnoresUnrelatedClaudeSymlink(t *testing.T) {
	data, claude, codex := rulesTestHomes(t)
	if err := os.MkdirAll(claude, 0o700); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(t.TempDir(), "custom-claude.md")
	if err := os.WriteFile(unrelated, []byte("custom guidance"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(claude, "CLAUDE.md")
	if err := os.Symlink(unrelated, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if code := runUserRules([]string{"install", "--target", "codex"}); code != 0 {
		t.Fatal(code)
	}
	if code := runUserRules([]string{"remove", "--target", "codex"}); code != 0 {
		t.Fatalf("Codex removal was blocked by unrelated Claude symlink: %d", code)
	}
	if _, err := os.Lstat(filepath.Join(codex, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("Codex reference survived scoped removal: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(data, "ballast", "sdlc", "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatalf("unused shared bundle survived scoped removal: %v", err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("unrelated Claude instructions changed: %v", err)
	}
	if code := runUserRules([]string{"remove", "--target", "unknown"}); code == 0 {
		t.Fatal("invalid target accepted")
	}
}

func TestUserRulesStatusDetectsLegacyLinkAndWrongCore(t *testing.T) {
	t.Run("legacy link", func(t *testing.T) {
		_, _, codex := rulesTestHomes(t)
		if err := os.MkdirAll(codex, 0o700); err != nil {
			t.Fatal(err)
		}
		legacy := filepath.Join(t.TempDir(), "dotfiles", "agents", "AGENTS.md")
		if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(legacy, []byte("# Global Agent Rules\nCustom guidance\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(legacy, filepath.Join(codex, "AGENTS.md")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		status := captureStdout(t, func() { _ = runUserRules([]string{"status", "--target", "codex"}) })
		if !strings.Contains(status, "legacy dotfiles link") || strings.Contains(status, "configured") {
			t.Fatalf("legacy reference was trusted: %s", status)
		}
		audit := captureStdout(t, func() { _ = runUserRules([]string{"audit"}) })
		if !strings.Contains(audit, "codex reference: outdated (legacy dotfiles link)") {
			t.Fatalf("audit missed legacy reference: %s", audit)
		}
	})
	t.Run("wrong shared core", func(t *testing.T) {
		_, _, codex := rulesTestHomes(t)
		if code := runUserRules([]string{"install", "--target", "codex"}); code != 0 {
			t.Fatal(code)
		}
		provider := filepath.Join(codex, "AGENTS.md")
		foreign := rulesBlock("codex", filepath.Join(t.TempDir(), "AGENTS.md"))
		if err := os.WriteFile(provider, []byte(foreign), 0o600); err != nil {
			t.Fatal(err)
		}
		status := captureStdout(t, func() { _ = runUserRules([]string{"status", "--target", "codex"}) })
		if !strings.Contains(status, "codex: drifted") {
			t.Fatalf("wrong shared core was trusted: %s", status)
		}
	})
}

func TestUserRulesRemoveRetainsBundleWhenRegistryOrCoreIsDamaged(t *testing.T) {
	for _, damaged := range []string{"registry", "core"} {
		t.Run(damaged, func(t *testing.T) {
			data, _, _ := rulesTestHomes(t)
			if code := runUserRules([]string{"install", "--target", "codex"}); code != 0 {
				t.Fatal(code)
			}
			dir := filepath.Join(data, "ballast", "sdlc")
			core := filepath.Join(dir, "AGENTS.md")
			path := core
			if damaged == "registry" {
				path = filepath.Join(dir, rulesReferencesName)
			}
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(body, []byte("custom edit")...), 0o600); err != nil {
				t.Fatal(err)
			}
			output := captureStdout(t, func() {
				code := runUserRules([]string{"remove", "--target", "codex"})
				if damaged == "registry" && code == 0 {
					t.Fatal("damaged registry was accepted")
				}
				if damaged == "core" && code != 0 {
					t.Fatal("safe removal of other managed files failed")
				}
			})
			if damaged == "core" && !strings.Contains(output, "preserved edited or unmanaged user rules file") {
				t.Fatalf("edited core preservation was not reported: %s", output)
			}
			if _, err := os.Stat(core); err != nil {
				t.Fatalf("bundle removed after %s damage: %v", damaged, err)
			}
		})
	}
}

func TestUserRulesStatusRefusesInvalidProviderHomesAndUnreadableInstructions(t *testing.T) {
	t.Run("relative home", func(t *testing.T) {
		_, _, _ = rulesTestHomes(t)
		t.Setenv("CODEX_HOME", "relative-codex-home")
		if code := runUserRules([]string{"status", "--target", "codex"}); code == 0 {
			t.Fatal("relative provider home accepted")
		}
		audit := captureStdout(t, func() { _ = runUserRules([]string{"audit"}) })
		if !strings.Contains(audit, "codex reference: inaccessible") {
			t.Fatalf("audit trusted relative provider home: %s", audit)
		}
	})
	t.Run("file home", func(t *testing.T) {
		_, _, _ = rulesTestHomes(t)
		file := filepath.Join(t.TempDir(), "home-file")
		if err := os.WriteFile(file, []byte("custom"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CODEX_HOME", file)
		if code := runUserRules([]string{"status", "--target", "codex"}); code == 0 {
			t.Fatal("non-directory provider home accepted")
		}
	})
	t.Run("unreadable instructions", func(t *testing.T) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("permission-restricted fixture requires a non-root Unix user")
		}
		_, _, codex := rulesTestHomes(t)
		if err := os.MkdirAll(codex, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(codex, "AGENTS.md")
		if err := os.WriteFile(path, []byte("custom"), 0o000); err != nil {
			t.Fatal(err)
		}
		if code := runUserRules([]string{"status", "--target", "codex"}); code == 0 {
			t.Fatal("unreadable provider instructions were trusted")
		}
	})
}

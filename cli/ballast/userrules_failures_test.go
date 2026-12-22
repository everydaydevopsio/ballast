package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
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

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestDoctorFixUsesOnlyConfiguredBackends(t *testing.T) {
	root := t.TempDir()
	if got := doctorFixBackends(root, ""); !slices.Equal(got, installableBackendLanguages) {
		t.Fatalf("unconfigured recovery backends = %v", got)
	}
	if err := os.WriteFile(filepath.Join(root, ".rulesrc.json"), []byte(`{"languages":["go","ansible"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := doctorFixBackends(root, ""); !slices.Equal(got, []language{langGo}) {
		t.Fatalf("Go project required unrelated backend downloads: %v", got)
	}
	if got := doctorFixBackends(root, langPython); !slices.Equal(got, []language{langPython}) {
		t.Fatalf("explicit backend selection lost: %v", got)
	}
}

func TestWriteSupportFileSafeReplacesOnlyRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AGENTS.md")
	if err := os.WriteFile(path, []byte("existing guidance"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeSupportFileSafe(path, "managed guidance"); err != nil {
		t.Fatalf("regular support file update failed: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "managed guidance" {
		t.Fatalf("regular support file update lost content: %q %v", data, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeSupportFileSafe(path, "replacement"); err == nil {
		t.Fatal("directory support path was replaced")
	}
}

func TestRunVersionSkipsLanguageDetection(t *testing.T) {
	t.Run("plain version flag", func(t *testing.T) {
		output := captureStdout(t, func() {
			exitCode := run([]string{"--version"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})

		if got := strings.TrimSpace(output); got != version {
			t.Fatalf("expected version output %q, got %q", version, got)
		}
	})

	t.Run("version with explicit language", func(t *testing.T) {
		output := captureStdout(t, func() {
			exitCode := run([]string{"--language", "go", "--version"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})

		if got := strings.TrimSpace(output); got != version {
			t.Fatalf("expected version output %q, got %q", version, got)
		}
	})
}

func TestRunWithoutArgsPrintsUsage(t *testing.T) {
	output := captureStdout(t, func() {
		exitCode := run(nil)
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if !strings.Contains(output, "Usage:\n  ballast [flags] <command> [command flags]") {
		t.Fatalf("expected usage output, got %q", output)
	}
	if !strings.Contains(output, "Commands:") {
		t.Fatalf("expected commands section, got %q", output)
	}
	if !strings.Contains(output, "Flags:") {
		t.Fatalf("expected flags section, got %q", output)
	}
	if !strings.Contains(output, "--all-skills        Install all skills") {
		t.Fatalf("expected all-skills install flag in usage output, got %q", output)
	}
	if strings.Contains(output, "Could not detect repository language") {
		t.Fatalf("expected no language detection error, got %q", output)
	}
}

func TestRunSetupDevEnablesCorepackAndInstallsDeclaredPnpm(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() { runCommandFunc = originalRun })

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	root := resolvedTempDir(t)
	makeGitBoundary(t, root)
	mustWriteFile(t, filepath.Join(root, "package.json"), `{"packageManager":"pnpm@10.27.0"}`)

	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"setup-dev"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})
	})

	want := [][]string{
		{"corepack", "enable"},
		{"pnpm", "install"},
	}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("expected setup commands %#v, got %#v", want, commands)
	}
	if !strings.Contains(output, "Detected package manager: pnpm") {
		t.Fatalf("expected detected package manager output, got %q", output)
	}
}

func TestRunSetupDevInstallsNpmWithoutCorepack(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() { runCommandFunc = originalRun })

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	root := resolvedTempDir(t)
	makeGitBoundary(t, root)
	mustWriteFile(t, filepath.Join(root, "package.json"), `{"packageManager":"npm@10.8.2"}`)

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"setup-dev"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	want := [][]string{{"npm", "install"}}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("expected setup commands %#v, got %#v", want, commands)
	}
}

func TestRunSetupDevDetectsNpmFromLockfile(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() { runCommandFunc = originalRun })

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	root := resolvedTempDir(t)
	makeGitBoundary(t, root)
	mustWriteFile(t, filepath.Join(root, "package-lock.json"), "{}")

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"setup-dev"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	want := [][]string{{"npm", "install"}}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("expected setup commands %#v, got %#v", want, commands)
	}
}

func TestRunSetupDevUsesConfiguredTypescriptToolWhenPackageManagerMissing(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() { runCommandFunc = originalRun })

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	root := resolvedTempDir(t)
	makeGitBoundary(t, root)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["codex"],
  "agents": ["local-dev"],
  "languages": ["typescript"],
  "tools": {
    "TypeScript": ["pnpm", "corepack"]
  }
}`)

	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"setup-dev"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})
	})

	want := [][]string{{"pnpm", "install"}}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("expected setup commands %#v, got %#v", want, commands)
	}
	if !strings.Contains(output, "Detected package manager: pnpm") {
		t.Fatalf("expected configured package manager output, got %q", output)
	}
}

func TestRunSetupDevIgnoresUnsafeDeclaredPackageManager(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() { runCommandFunc = originalRun })

	runCommandFunc = func(name string, args []string) error {
		t.Fatalf("expected no setup commands, got %s %v", name, args)
		return nil
	}

	root := resolvedTempDir(t)
	makeGitBoundary(t, root)
	mustWriteFile(t, filepath.Join(root, "package.json"), `{"packageManager":"./scripts/setup@1.0.0"}`)

	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"setup-dev"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})
	})

	if !strings.Contains(output, "No setup steps detected") {
		t.Fatalf("expected no-op setup output, got %q", output)
	}
}

func TestRunSetupDevNoopsWithoutRecognizedManifests(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() { runCommandFunc = originalRun })

	runCommandFunc = func(name string, args []string) error {
		t.Fatalf("expected no setup commands, got %s %v", name, args)
		return nil
	}

	root := resolvedTempDir(t)
	makeGitBoundary(t, root)

	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"setup-dev"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})
	})

	if !strings.Contains(output, "No setup steps detected") {
		t.Fatalf("expected no-op setup output, got %q", output)
	}
}

func TestRunSetupDevReportsActionableCommandFailure(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() { runCommandFunc = originalRun })

	runCommandFunc = func(name string, args []string) error {
		return errors.New("not found")
	}

	root := resolvedTempDir(t)
	makeGitBoundary(t, root)
	mustWriteFile(t, filepath.Join(root, "package.json"), `{"packageManager":"pnpm@10.27.0"}`)

	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"setup-dev"})
			if exitCode != 1 {
				t.Fatalf("expected exit code 1, got %d", exitCode)
			}
		})
	})

	if !strings.Contains(output, "setup command failed: corepack enable") {
		t.Fatalf("expected failed command in output, got %q", output)
	}
	if !strings.Contains(output, "Manual remediation: run `corepack enable`") {
		t.Fatalf("expected manual remediation in output, got %q", output)
	}
}

func TestRunHelpAndVersionCommands(t *testing.T) {
	t.Run("help command", func(t *testing.T) {
		output := captureStdout(t, func() {
			exitCode := run([]string{"help"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})

		if !strings.Contains(output, "Commands:") {
			t.Fatalf("expected help output, got %q", output)
		}
		if !strings.Contains(output, "doctor") {
			t.Fatalf("expected doctor in help output, got %q", output)
		}
		if !strings.Contains(output, "upgrade") {
			t.Fatalf("expected upgrade in help output, got %q", output)
		}
	})

	t.Run("version command", func(t *testing.T) {
		output := captureStdout(t, func() {
			exitCode := run([]string{"version"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})

		if got := strings.TrimSpace(output); got != version {
			t.Fatalf("expected version output %q, got %q", version, got)
		}
	})
}

func TestRunDoctorReportsConfiguredBackends(t *testing.T) {
	originalCollect := collectDoctorBackendsFunc
	t.Cleanup(func() {
		collectDoctorBackendsFunc = originalCollect
	})

	collectDoctorBackendsFunc = func(root string) []doctorBackendStatus {
		return []doctorBackendStatus{
			{Name: "ballast-typescript", Version: "5.0.2", Location: "/tmp/ts", Found: true},
			{Name: "ballast-go", Version: "5.0.2", Location: "/tmp/go", Found: true},
		}
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.2",
  "target":"claude",
  "agents":["local-dev"],
  "languages":["typescript","ansible"],
  "paths":{
    "typescript":["apps/web"],
    "ansible":["infra/ansible"]
  },
  "tools":{
    "typescript":["pnpm","corepack"],
    "ansible":["ansible-lint","molecule"]
  },
  "discovery":{
    "excludePaths":["examples","tmp"]
  },
	  "taskSystem":"jira",
	  "deploymentModel":"kubernetes",
	  "publishingProfiles":["APP"," library ","sdk","cli","cli","","unknown"]
	}`)

	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"doctor"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})
	})

	if !strings.Contains(output, "Ballast doctor") {
		t.Fatalf("expected wrapper doctor output, got %q", output)
	}
	for _, name := range []string{"ballast-typescript", "ballast-go"} {
		if !strings.Contains(output, name) {
			t.Fatalf("expected %s in doctor output, got %q", name, output)
		}
	}
	if strings.Contains(output, "ballast-python") {
		t.Fatalf("did not expect unconfigured python backend in doctor output, got %q", output)
	}
	if !strings.Contains(output, "ballastVersion: 5.0.2") {
		t.Fatalf("expected config version in doctor output, got %q", output)
	}
	if !strings.Contains(output, "languages: typescript, ansible") {
		t.Fatalf("expected config languages in doctor output, got %q", output)
	}
	if !strings.Contains(output, "paths: typescript=apps/web; ansible=infra/ansible") {
		t.Fatalf("expected config paths in doctor output, got %q", output)
	}
	if !strings.Contains(output, "tools: typescript=pnpm,corepack; ansible=ansible-lint,molecule") {
		t.Fatalf("expected config tools in doctor output, got %q", output)
	}
	if !strings.Contains(output, "discovery.excludePaths: examples,tmp") {
		t.Fatalf("expected discovery exclude paths in doctor output, got %q", output)
	}
	if !strings.Contains(output, "taskSystem: jira") {
		t.Fatalf("expected config task system in doctor output, got %q", output)
	}
	if !strings.Contains(output, "publishingProfiles: apps, libraries, sdks, cli") {
		t.Fatalf("expected publishing profiles in doctor output, got %q", output)
	}
	if !strings.Contains(output, "deploymentModel: kubernetes") {
		t.Fatalf("expected config deployment model in doctor output, got %q", output)
	}
}

func TestConfiguredDoctorBackendLanguagesUsesConfig(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "languages":["go","typescript","ansible","terraform","python","go"]
}`)

	got := configuredDoctorBackendLanguages(root)
	want := []language{langGo, langTypeScript, langPython}
	if !slices.Equal(got, want) {
		t.Fatalf("expected configured backend languages %#v, got %#v", want, got)
	}
}

func TestConfiguredDoctorBackendLanguagesFallsBackWithoutConfig(t *testing.T) {
	root := resolvedTempDir(t)

	got := configuredDoctorBackendLanguages(root)
	if !slices.Equal(got, installableBackendLanguages) {
		t.Fatalf("expected fallback backend languages %#v, got %#v", installableBackendLanguages, got)
	}
}

func TestConfiguredDoctorBackendLanguagesFallsBackForMalformedConfig(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "languages":["","javascript","ruby"]
}`)

	got := configuredDoctorBackendLanguages(root)
	if !slices.Equal(got, installableBackendLanguages) {
		t.Fatalf("expected fallback backend languages %#v, got %#v", installableBackendLanguages, got)
	}
}

func TestRunDoctorReportsConfigProfileDrift(t *testing.T) {
	originalCollect := collectDoctorBackendsFunc
	t.Cleanup(func() {
		collectDoctorBackendsFunc = originalCollect
	})

	collectDoctorBackendsFunc = func(root string) []doctorBackendStatus {
		return []doctorBackendStatus{
			{Name: "ballast-typescript", Version: "5.0.2", Location: "/tmp/ts", Found: true},
			{Name: "ballast-python", Version: "5.0.2", Location: "/tmp/py", Found: true},
			{Name: "ballast-go", Version: "5.0.2", Location: "/tmp/go", Found: true},
		}
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "examples", "web", "ui", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.2",
  "targets":["codex"],
  "agents":["linting"],
  "languages":["typescript"],
  "paths":{"typescript":["examples/chat-ts"]}
}`)

	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"doctor"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})
	})

	for _, expected := range []string{
		"Config drift:",
		"- missing configured path: typescript=examples/chat-ts",
		"- untracked detected profile: typescript=examples/web/ui",
		"- untracked detected language: python=services/api",
		"Run `ballast doctor --fix` to refresh saved languages and paths from current repository detection.",
	} {
		if !strings.Contains(output, expected) {
			t.Fatalf("expected %q in doctor output, got %q", expected, output)
		}
	}
}

func TestRunDoctorReportsStaleConfiguredProfile(t *testing.T) {
	originalCollect := collectDoctorBackendsFunc
	t.Cleanup(func() {
		collectDoctorBackendsFunc = originalCollect
	})

	collectDoctorBackendsFunc = func(root string) []doctorBackendStatus {
		return []doctorBackendStatus{{Name: "ballast-typescript", Version: "5.0.2", Location: "/tmp/ts", Found: true}}
	}

	root := resolvedTempDir(t)
	if err := os.MkdirAll(filepath.Join(root, "legacy", "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(root, "apps", "web", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.2",
  "targets":["codex"],
  "agents":["linting"],
  "languages":["typescript"],
  "paths":{"typescript":["legacy/web"]}
}`)

	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"doctor"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})
	})

	if !strings.Contains(output, "- stale configured profile: typescript=legacy/web") {
		t.Fatalf("expected stale configured profile in doctor output, got %q", output)
	}
	if !strings.Contains(output, "- untracked detected profile: typescript=apps/web") {
		t.Fatalf("expected untracked detected profile in doctor output, got %q", output)
	}
}

func TestRunDoctorReportsMisconfiguredJavaScriptProfile(t *testing.T) {
	originalCollect := collectDoctorBackendsFunc
	t.Cleanup(func() {
		collectDoctorBackendsFunc = originalCollect
	})

	collectDoctorBackendsFunc = func(root string) []doctorBackendStatus {
		return []doctorBackendStatus{{Name: "ballast-typescript", Version: "5.0.2", Location: "/tmp/ts", Found: true}}
	}

	root := resolvedTempDir(t)
	if err := os.MkdirAll(filepath.Join(root, ".ballast", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".ballast", "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(root, "castoff", "package.json"), `{
  "name": "castoff",
  "type": "module",
  "main": "index.js",
  "scripts": {
    "test": "jest"
  },
  "dependencies": {
    "@actions/core": "^3.0.1"
  }
}`)
	mustWriteFile(t, filepath.Join(root, "castoff", "index.js"), "export function main() {}\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.2",
  "targets":["codex"],
  "agents":["linting"],
  "languages":["typescript"],
  "paths":{"typescript":["castoff"]}
}`)

	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"doctor"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})
	})

	expected := "- misconfigured profile: typescript=castoff looks like a JavaScript package without tsconfig.json"
	if !strings.Contains(output, expected) {
		t.Fatalf("expected %q in doctor output, got %q", expected, output)
	}
	if strings.Contains(output, "- stale configured profile: typescript=castoff") {
		t.Fatalf("expected JavaScript package to be reported as misconfigured instead of stale, got %q", output)
	}
	if strings.Contains(output, "Run `ballast doctor --fix`") {
		t.Fatalf("expected doctor not to recommend doctor --fix for JavaScript package misconfiguration, got %q", output)
	}
	if !strings.Contains(output, "ballast install --remove-language typescript --yes") {
		t.Fatalf("expected removal guidance for JavaScript package misconfiguration, got %q", output)
	}
}

func TestConfiguredProfileIssueIgnoresValidOrUnrecognizedPackages(t *testing.T) {
	for _, tc := range []struct {
		name     string
		lang     language
		manifest string
		tsconfig bool
	}{
		{"typescript config", langTypeScript, `{"scripts":{"test":"jest"}}`, true},
		{"other language", langGo, `{"scripts":{"test":"jest"}}`, false},
		{"metadata only", langTypeScript, `{"name":"workspace"}`, false},
		{"malformed manifest", langTypeScript, `{`, false},
		{"missing manifest", langTypeScript, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := resolvedTempDir(t)
			if tc.manifest != "" {
				mustWriteFile(t, filepath.Join(root, "package.json"), tc.manifest)
			}
			if tc.tsconfig {
				mustWriteFile(t, filepath.Join(root, "tsconfig.json"), `{}`)
			}
			if issue := configuredProfileIssue(root, tc.lang, "."); issue != "" {
				t.Fatalf("unexpected misconfiguration: %s", issue)
			}
		})
	}
}

func TestConfiguredProfileIssueRecognizesMinimalJavaScriptPackages(t *testing.T) {
	for _, packageType := range []string{"module", "commonjs"} {
		t.Run(packageType, func(t *testing.T) {
			root := resolvedTempDir(t)
			mustWriteFile(t, filepath.Join(root, "package.json"), fmt.Sprintf(`{"name":"app","type":%q}`, packageType))
			mustWriteFile(t, filepath.Join(root, "index.js"), "// JavaScript entry point\n")
			if issue := configuredProfileIssue(root, langTypeScript, "."); issue == "" {
				t.Fatal("expected minimal JavaScript package to be misconfigured")
			}
		})
	}
}

func TestRunRemoveLastLanguageCleansConfigAndManagedRules(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"targets":["codex"],"agents":["linting"],"languages":["typescript"],"paths":{"typescript":["."]},"tools":{"typescript":["pnpm"],"go":["go"]}}`)
	mustWriteFile(t, filepath.Join(root, "package.json"), `{"main":"index.js"}`)
	managed := filepath.Join(root, ".codex", "rules", "typescript", "typescript-linting.md")
	custom := filepath.Join(root, ".codex", "rules", "typescript", "custom.md")
	mustWriteFile(t, managed, "<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast). Do not edit this section. -->\n")
	mustWriteFile(t, custom, "# My custom rule\n")
	originalEnsure, originalExec := ensureInstalledFunc, execToolFunc
	t.Cleanup(func() { ensureInstalledFunc, execToolFunc = originalEnsure, originalExec })
	ensureInstalledFunc = func(tool toolConfig) error { t.Error("cleanup must not install a backend"); return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		t.Error("cleanup must not invoke a backend")
		return 0, nil
	}
	withWorkingDir(t, root, func() {
		if code := run([]string{"install", "--remove-language", "typescript", "--yes"}); code != 0 {
			t.Fatalf("expected successful cleanup, got %d", code)
		}
	})
	config, err := loadDoctorConfig(root)
	if err != nil || config == nil {
		t.Fatalf("read saved config: %v", err)
	}
	if len(config.Languages) != 0 || len(config.Paths) != 0 || len(config.Tools) != 0 {
		t.Fatalf("expected no saved language profiles or tools, got %#v", config)
	}
	if _, err := os.Stat(managed); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected managed rule removed, got %v", err)
	}
	if content, err := os.ReadFile(custom); err != nil || string(content) != "# My custom rule\n" {
		t.Fatalf("expected custom rule preserved, got %q, %v", content, err)
	}
}

func TestDoctorMixedDriftRetainsBothRemediations(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "js", "package.json"), `{"main":"index.js"}`)
	config := &monorepoConfig{
		Languages: []string{"typescript"},
		Paths:     map[string][]string{"typescript": {"js", "missing"}},
	}
	output := captureStdout(t, func() { printDoctorConfigDrift(root, config) })
	for _, expected := range []string{"misconfigured profile: typescript=js", "missing configured path: typescript=missing", "ballast doctor --fix", "ballast install --remove-language typescript --yes"} {
		if !strings.Contains(output, expected) {
			t.Fatalf("expected %q in %q", expected, output)
		}
	}
}

func TestPrintDoctorConfigDriftReportsScanError(t *testing.T) {
	originalWalk := walkDirFunc
	t.Cleanup(func() {
		walkDirFunc = originalWalk
	})
	walkDirFunc = func(root string, fn fs.WalkDirFunc) error {
		return errors.New("scan failed")
	}

	root := resolvedTempDir(t)
	output := captureStdout(t, func() {
		printDoctorConfigDrift(root, &monorepoConfig{
			Languages: []string{"typescript"},
			Paths:     map[string][]string{"typescript": {"apps/web"}},
		})
	})

	if !strings.Contains(output, "Config drift:") {
		t.Fatalf("expected config drift heading, got %q", output)
	}
	if !strings.Contains(output, "- scan error: scan repo for language profiles: scan failed") {
		t.Fatalf("expected scan error in config drift output, got %q", output)
	}
}

func TestRunDoctorReportsMissingBallastState(t *testing.T) {
	originalCollect := collectDoctorBackendsFunc
	t.Cleanup(func() {
		collectDoctorBackendsFunc = originalCollect
	})
	collectDoctorBackendsFunc = func(root string) []doctorBackendStatus {
		return []doctorBackendStatus{
			{Name: "ballast-go", Found: false},
		}
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"target":"codex","agents":["local-dev"]}`)

	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"doctor"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})
	})

	if !strings.Contains(output, "Local state:") {
		t.Fatalf("expected local state section, got %q", output)
	}
	if !strings.Contains(output, "- .ballast: missing") {
		t.Fatalf("expected missing .ballast state, got %q", output)
	}
	if !strings.Contains(output, "Run `ballast doctor --fix` or `ballast install-cli` to recreate generated .ballast/ tool state.") {
		t.Fatalf("expected local state remediation, got %q", output)
	}
}

func TestRunDoctorReportsIncompleteBallastState(t *testing.T) {
	originalCollect := collectDoctorBackendsFunc
	t.Cleanup(func() {
		collectDoctorBackendsFunc = originalCollect
	})
	collectDoctorBackendsFunc = func(root string) []doctorBackendStatus {
		return nil
	}

	root := resolvedTempDir(t)
	if err := os.MkdirAll(filepath.Join(root, ".ballast", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"target":"codex","agents":["local-dev"]}`)

	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"doctor"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})
	})

	if !strings.Contains(output, "- .ballast: incomplete") {
		t.Fatalf("expected incomplete .ballast state, got %q", output)
	}
	if !strings.Contains(output, "- .ballast/tools: missing") {
		t.Fatalf("expected missing .ballast/tools state, got %q", output)
	}
}

func TestLocalStateStatusDistinguishesPermissionErrors(t *testing.T) {
	if got := localStateStatusFromStat(nil, os.ErrNotExist); got != localStateMissing {
		t.Fatalf("expected missing status, got %q", got)
	}
	if got := localStateStatusFromStat(nil, os.ErrPermission); got != localStateUnreadable {
		t.Fatalf("expected unreadable status, got %q", got)
	}
}

func TestLocalStatePathStatusRequiresDirectory(t *testing.T) {
	root := resolvedTempDir(t)
	dirPath := filepath.Join(root, "dir")
	filePath := filepath.Join(root, "file")
	if err := os.Mkdir(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, filePath, "not a directory")

	if got := localStatePathStatus(dirPath); got != localStatePresent {
		t.Fatalf("expected directory to be present, got %q", got)
	}
	if got := localStatePathStatus(filePath); got != localStateUnreadable {
		t.Fatalf("expected file path to be unreadable local state, got %q", got)
	}
}

func TestFindProjectRootUsesBallastConfigMarkers(t *testing.T) {
	tests := []struct {
		name   string
		marker string
	}{
		{name: "canonical rulesrc", marker: ".rulesrc.json"},
		{name: "legacy python rulesrc", marker: ".rulesrc.python.json"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := resolvedTempDir(t)
			makeGitBoundary(t, root)
			nested := filepath.Join(root, "apps", "child")
			if err := os.MkdirAll(nested, 0o755); err != nil {
				t.Fatalf("mkdir nested: %v", err)
			}
			mustWriteFile(t, filepath.Join(root, tt.marker), "{}")

			resolved := findProjectRoot(nested)
			if resolved != root {
				t.Fatalf("expected project root %q, got %q", root, resolved)
			}
		})
	}
}

func TestFindProjectRootReturnsUnmarkedCwdUnderNonGitParent(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), "{}")
	child := filepath.Join(root, "new-product")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatalf("mkdir child: %v", err)
	}

	resolved := findProjectRoot(child)
	if resolved != child {
		t.Fatalf("expected project root %q, got %q", child, resolved)
	}
}

func TestRunDoctorFixPrintsMode(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "5.0.2"
	runCommandFunc = func(name string, args []string) error { return nil }

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"doctor", "--fix"})
			if exitCode != 0 {
				t.Fatalf("expected exit code 0, got %d", exitCode)
			}
		})
	})
	if !strings.Contains(output, "Mode: fix") {
		t.Fatalf("expected fix mode in doctor output, got %q", output)
	}
}

func TestRunDoctorPatchRequiresFix(t *testing.T) {
	output := captureStdout(t, func() {
		exitCode := run([]string{"doctor", "--patch"})
		if exitCode != 1 {
			t.Fatalf("expected exit code 1, got %d", exitCode)
		}
	})

	if !strings.Contains(output, "--patch requires --fix") {
		t.Fatalf("expected doctor --patch guidance, got %q", output)
	}
}

func TestRunDoctorFixInstallsBackendsAndRefreshesConfig(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
	})
	version = "5.0.2"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	var invocation backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocation = backendInvocation{Binary: binary, Args: append([]string(nil), args...)}
		return 0, nil
	}

	binaryName, _, _ := serveReleaseForVersion(t, "5.0.2")

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"target":"claude","agents":["local-dev"]}`)

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"doctor", "--fix"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	// Only the TypeScript and Python backends spawn a package manager; the Go
	// backend installs in-process.
	if len(commands) != 2 {
		t.Fatalf("expected install commands for the package-manager backends, got %#v", commands)
	}
	if _, err := os.Stat(filepath.Join(root, ".ballast", "bin", binaryName)); err != nil {
		t.Fatalf("expected doctor fix to install the go backend: %v", err)
	}
	if got := strings.Join(invocation.Args, " "); !strings.Contains(got, "install --yes") {
		t.Fatalf("expected refresh-config install invocation, got %q", got)
	}
}

func TestRunDoctorFixRefreshesConfigProfilesBeforeInstall(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
	})
	version = "5.0.2"

	runCommandFunc = func(name string, args []string) error { return nil }
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "go.mod"), "module example.com/project\n\ngo 1.24\n")
	mustWriteFile(t, filepath.Join(root, "examples", "web", "ui", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.2",
  "targets":["codex"],
  "agents":["linting"],
  "languages":["typescript","go"],
  "paths":{
    "typescript":["examples/chat-ts","examples/chat-web"],
    "go":["."]
  }
}`)

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"doctor", "--fix"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	config, err := loadDoctorConfig(root)
	if err != nil {
		t.Fatalf("loadDoctorConfig returned error: %v", err)
	}
	if config == nil {
		t.Fatal("expected .rulesrc.json to remain present")
	}
	if !sameStringSet(config.Languages, []string{"typescript", "go"}) {
		t.Fatalf("expected languages to match detected profiles, got %#v", config.Languages)
	}
	if got := config.Paths["typescript"]; !sameStringSet(got, []string{"examples/web/ui"}) {
		t.Fatalf("expected doctor --fix to replace stale TypeScript paths, got %#v", got)
	}
	if got := config.Paths["go"]; !sameStringSet(got, []string{"."}) {
		t.Fatalf("expected doctor --fix to preserve detected Go path, got %#v", got)
	}
}

func TestRunDoctorFixRestoresConfigWhenRefreshInstallFails(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
	})
	version = "5.0.2"

	runCommandFunc = func(name string, args []string) error { return nil }
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 42, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "examples", "web", "ui", "tsconfig.json"), "{}")
	configPath := filepath.Join(root, ".rulesrc.json")
	originalConfig := `{
  "ballastVersion":"5.0.2",
  "targets":["codex"],
  "agents":["linting"],
  "languages":["typescript"],
  "paths":{"typescript":["examples/chat-ts"]}
}`
	mustWriteFile(t, configPath, originalConfig)

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"doctor", "--fix"})
		if exitCode != 42 {
			t.Fatalf("expected backend refresh exit code 42, got %d", exitCode)
		}
	})

	restoredConfig, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("ReadFile returned error: %v", err)
	}
	if string(restoredConfig) != originalConfig {
		t.Fatalf("expected failed doctor --fix to restore original config\nwant:\n%s\ngot:\n%s", originalConfig, restoredConfig)
	}
}

func TestRefreshDoctorConfigProfilesSelectedLanguageOnly(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "go.mod"), "module example.com/project\n\ngo 1.24\n")
	mustWriteFile(t, filepath.Join(root, "examples", "web", "ui", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.2",
  "targets":["codex"],
  "agents":["linting"],
  "languages":[" TypeScript ","Go"],
  "paths":{" TypeScript ":[" examples/chat-ts ","../outside"],"Go":["old-go"]}
}`)

	if err := refreshDoctorConfigProfiles(root, langGo); err != nil {
		t.Fatalf("refreshDoctorConfigProfiles returned error: %v", err)
	}

	config, err := loadDoctorConfig(root)
	if err != nil {
		t.Fatalf("loadDoctorConfig returned error: %v", err)
	}
	if config == nil {
		t.Fatal("expected .rulesrc.json to remain present")
	}
	if !sameStringSet(config.Languages, []string{"typescript", "go"}) {
		t.Fatalf("expected selected language to be added without dropping existing languages, got %#v", config.Languages)
	}
	if got := config.Paths["typescript"]; !sameStringSet(got, []string{"examples/chat-ts"}) {
		t.Fatalf("expected TypeScript paths to be left unchanged, got %#v", got)
	}
	if got := config.Paths["go"]; !sameStringSet(got, []string{"."}) {
		t.Fatalf("expected Go path to be refreshed, got %#v", got)
	}
	if _, ok := config.Paths["Go"]; ok {
		t.Fatalf("expected selected language refresh to normalize mixed-case path keys, got %#v", config.Paths)
	}
}

func TestRefreshDoctorConfigProfilesHandlesNoConfigNoProfilesAndScanErrors(t *testing.T) {
	root := resolvedTempDir(t)
	if err := refreshDoctorConfigProfiles(root, ""); err != nil {
		t.Fatalf("expected missing config to be ignored, got %v", err)
	}

	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.2",
  "targets":["codex"],
  "agents":["linting"],
  "languages":["typescript"],
  "paths":{"typescript":["apps/web"]}
}`)
	if err := refreshDoctorConfigProfiles(root, ""); err != nil {
		t.Fatalf("expected no detected profiles to be ignored, got %v", err)
	}
	config, err := loadDoctorConfig(root)
	if err != nil {
		t.Fatalf("loadDoctorConfig returned error: %v", err)
	}
	if config == nil || !sameStringSet(config.Paths["typescript"], []string{"apps/web"}) {
		t.Fatalf("expected config to remain unchanged when no profiles are detected, got %#v", config)
	}

	originalWalk := walkDirFunc
	t.Cleanup(func() {
		walkDirFunc = originalWalk
	})
	walkDirFunc = func(root string, fn fs.WalkDirFunc) error {
		return errors.New("scan failed")
	}
	if err := refreshDoctorConfigProfiles(root, ""); err == nil || !strings.Contains(err.Error(), "scan failed") {
		t.Fatalf("expected scan error from refreshDoctorConfigProfiles, got %v", err)
	}
}

func TestDoctorConfigDriftHelpersNormalizeAndOrderPaths(t *testing.T) {
	if got := normalizedConfigPathMap(nil); len(got) != 0 {
		t.Fatalf("expected nil config to produce no normalized paths, got %#v", got)
	}
	if got := configuredLanguageSet(nil); len(got) != 0 {
		t.Fatalf("expected nil config to produce no configured languages, got %#v", got)
	}
	if got := orderedConfigPathLanguages(nil); len(got) != 0 {
		t.Fatalf("expected nil config to produce no ordered path languages, got %#v", got)
	}

	config := &monorepoConfig{
		Languages: []string{"ruby", "typescript", "typescript"},
		Paths: map[string][]string{
			"go":         {"."},
			"ruby":       {"ignored"},
			"typescript": {"", "/tmp/outside", "../outside", "apps//web", "apps/web"},
		},
	}

	paths := normalizedConfigPathMap(config)
	if got := paths[langTypeScript]; !sameStringSet(got, []string{"apps/web"}) {
		t.Fatalf("expected TypeScript paths to be cleaned and deduplicated, got %#v", got)
	}
	if _, ok := paths[language("ruby")]; ok {
		t.Fatalf("expected unsupported language paths to be ignored, got %#v", paths)
	}

	languages := configuredLanguageSet(config)
	if !languages[langTypeScript] || !languages[langGo] || languages[language("ruby")] {
		t.Fatalf("expected supported languages from both language list and paths, got %#v", languages)
	}

	ordered := orderedConfigPathLanguages(config)
	if !reflect.DeepEqual(ordered, []language{langTypeScript, langGo}) {
		t.Fatalf("expected configured languages first with remaining sorted, got %#v", ordered)
	}
}

func TestRunDoctorFixUsesConfigVersionForBackendInstallsInsideSourceCheckout(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
	})
	version = "5.0.6"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.24\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.5",
  "target":"claude",
  "agents":["local-dev"],
  "languages":["typescript"],
  "paths":{"typescript":["."]}
}`)

	_, _, requestedPaths := serveReleaseForVersion(t, "5.0.5")

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"doctor", "--fix"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(commands) != 1 {
		t.Fatalf("expected only the configured TypeScript backend install, got %#v", commands)
	}
	if got := strings.Join(commands[0], " "); got != "npm install --prefix "+filepath.Join(root, ".ballast", "tools", "typescript")+" @everydaydevopsio/ballast@5.0.5" {
		t.Fatalf("expected doctor fix to pin typescript backend to config version, got %q", got)
	}
	got := strings.Join(requestedPaths(), " ")
	if got != "" {
		t.Fatalf("doctor fix fetched an unrelated Go backend: %q", got)
	}
	// A pinned release must come from the published archive even inside a
	// source checkout, never from a local source build.
	if slices.ContainsFunc(commands, func(command []string) bool {
		return strings.Contains(strings.Join(command, " "), filepath.Join(root, "packages", "ballast-go"))
	}) {
		t.Fatalf("expected doctor fix to avoid local source builds when config pins a release, got %#v", commands)
	}
	config, err := loadDoctorConfig(root)
	if err != nil {
		t.Fatalf("loadDoctorConfig returned error: %v", err)
	}
	if config == nil || config.BallastVersion != "5.0.5" {
		t.Fatalf("expected doctor fix to preserve pinned ballastVersion, got %#v", config)
	}
}

func TestEnsureLocalToolDirsAddsBallastToGitignore(t *testing.T) {
	root := resolvedTempDir(t)

	if err := ensureLocalToolDirs(root); err != nil {
		t.Fatalf("ensureLocalToolDirs failed: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), ".ballast/") {
		t.Fatalf("expected .ballast/ in .gitignore, got %q", string(content))
	}
}

func TestEnsureLocalToolDirsContinuesWhenGitignoreCannotBeUpdated(t *testing.T) {
	root := resolvedTempDir(t)
	if err := os.Mkdir(filepath.Join(root, ".gitignore"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := ensureLocalToolDirs(root); err != nil {
		t.Fatalf("expected directory creation to continue, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".ballast", "bin")); err != nil {
		t.Fatalf("expected .ballast/bin to exist, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".ballast", "tools")); err != nil {
		t.Fatalf("expected .ballast/tools to exist, got %v", err)
	}
}

func TestRunUpgradeUpdatesConfigVersionAndInstallsMatchingBackends(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
	})
	version = "5.0.6"

	var commands [][]string
	runCommandFunc = recordingTypeScriptBuild(t, &commands)
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	var invocation backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocation = backendInvocation{Binary: binary, Args: append([]string(nil), args...)}
		return 0, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	ballastContent(t, root)
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.24\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.5",
  "target":"claude",
  "agents":["local-dev"],
  "languages":["typescript"],
  "paths":{"typescript":["."]}
}`)

	gitInitForUpgrade(t, root)
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"upgrade"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	config, err := loadDoctorConfig(root)
	if err != nil {
		t.Fatalf("loadDoctorConfig returned error: %v", err)
	}
	if config == nil || config.BallastVersion != "5.0.6" {
		t.Fatalf("expected upgrade to rewrite ballastVersion to 5.0.6, got %#v", config)
	}
	commands = assertTypeScriptSourceBuild(t, commands, root, root)
	if len(commands) != 0 {
		t.Fatalf("upgrade installed unrelated backends, got %#v", commands)
	}
	if got := strings.Join(invocation.Args, " "); !strings.Contains(got, "install --yes") {
		t.Fatalf("expected upgrade to refresh config via install --yes, got %q", got)
	}
}

func TestRunUpgradePatchForwardsPatchToRefreshInstall(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
	})
	version = "5.0.6"

	runCommandFunc = recordingTypeScriptBuild(t, nil)
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	var invocation backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocation = backendInvocation{Binary: binary, Args: append([]string(nil), args...)}
		return 0, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	ballastContent(t, root)
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.24\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.5",
  "target":"claude",
  "agents":["local-dev"],
  "languages":["typescript"],
  "paths":{"typescript":["."]}
}`)

	gitInitForUpgrade(t, root)
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"upgrade", "--patch"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if got := strings.Join(invocation.Args, " "); !strings.Contains(got, "install --patch --yes") {
		t.Fatalf("expected upgrade --patch to refresh config via install --patch --yes, got %q", got)
	}
}

func TestRunUpgradeUsesLocalSourcesInsideSourceCheckout(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
		osExecutableFunc = originalExecutable
	})
	version = "5.0.6"

	sourceRoot := resolvedTempDir(t)
	projectRoot := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(sourceRoot, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.24\n")
	osExecutableFunc = func() (string, error) {
		return filepath.Join(sourceRoot, ".ci", "bin", "ballast"), nil
	}

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	var invocation backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocation = backendInvocation{Binary: binary, Args: append([]string(nil), args...)}
		return 0, nil
	}

	mustWriteFile(t, filepath.Join(projectRoot, "go.mod"), "module example.com/project\n\ngo 1.24\n")
	mustWriteFile(t, filepath.Join(projectRoot, ".rulesrc.json"), `{
  "ballastVersion":"0.0.1",
  "targets":["codex"],
  "agents":["linting"],
  "languages":["go"],
  "paths":{"go":["."]}
}`)

	gitInitForUpgrade(t, projectRoot)
	withWorkingDir(t, projectRoot, func() {
		exitCode := run([]string{"--language", "go", "upgrade"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(commands) != 1 {
		t.Fatalf("expected a single local go install command, got %#v", commands)
	}
	if got := strings.Join(commands[0], " "); got != "go build -C "+filepath.Join(sourceRoot, "packages", "ballast-go")+" -o "+filepath.Join(projectRoot, ".ballast", "bin", "ballast-go")+" ./cmd/ballast-go" {
		t.Fatalf("expected upgrade to build ballast-go from local sources, got %q", got)
	}
	if got := strings.Join(invocation.Args, " "); !strings.Contains(got, "install --yes") {
		t.Fatalf("expected upgrade to refresh config after local source install, got %q", got)
	}
	config, err := loadDoctorConfig(projectRoot)
	if err != nil {
		t.Fatalf("loadDoctorConfig returned error: %v", err)
	}
	if config == nil || config.BallastVersion != "5.0.6" {
		t.Fatalf("expected upgrade to rewrite ballastVersion to running wrapper version, got %#v", config)
	}
}

func TestRunUpgradeForceForwardsForceToRefreshInstall(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
	})
	version = "5.0.6"

	runCommandFunc = recordingTypeScriptBuild(t, nil)
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	var invocation backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocation = backendInvocation{Binary: binary, Args: append([]string(nil), args...)}
		return 0, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	ballastContent(t, root)
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.24\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.5",
  "target":"claude",
  "agents":["local-dev"],
  "languages":["typescript"],
  "paths":{"typescript":["."]}
}`)

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"upgrade", "--force"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if got := strings.Join(invocation.Args, " "); !strings.Contains(got, "install --force --yes") {
		t.Fatalf("expected upgrade --force to refresh config via install --force --yes, got %q", got)
	}
}

func TestRunDoctorFixForwardsSelectedLanguageToRefreshInstall(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
	})
	version = "5.0.6"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	refreshCount := 0
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		refreshCount++
		return 0, nil
	}

	binaryName, _, _ := serveReleaseForVersion(t, "5.0.5")

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "go.mod"), "module example.com/project\n\ngo 1.24\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.5",
  "target":"claude",
  "agents":["linting"],
  "languages":["go"],
  "paths":{"go":["."]}
}`)

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"--language", "go", "doctor", "--fix"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(commands) != 0 {
		t.Fatalf("expected the go backend install to run no external commands, got %#v", commands)
	}
	if _, err := os.Stat(filepath.Join(root, ".ballast", "bin", binaryName)); err != nil {
		t.Fatalf("expected doctor fix to install the go backend: %v", err)
	}
	if refreshCount != 1 {
		t.Fatalf("expected refresh install to run once for the selected language, got %d", refreshCount)
	}
}

func TestRunDoctorFixSkipsRefreshWhenConfigIsMissing(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
	})
	version = "5.0.6"

	runCommandFunc = func(name string, args []string) error { return nil }
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	refreshCount := 0
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		refreshCount++
		return 0, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")

	if exitCode := runDoctorFix(root, langGo, false, false); exitCode != 0 {
		t.Fatalf("expected exit code 0, got %d", exitCode)
	}
	if refreshCount != 0 {
		t.Fatalf("expected no refresh install when .rulesrc.json is missing, got %d", refreshCount)
	}
}

func TestRunUpgradeRefreshesSelectedBackendOnceOutsideSourceCheckout(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
		osExecutableFunc = originalExecutable
	})
	version = "5.0.6"

	runCommandFunc = func(name string, args []string) error { return nil }
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	osExecutableFunc = func() (string, error) {
		return filepath.Join(resolvedTempDir(t), "outside-ballast", "ballast"), nil
	}
	root := resolvedTempDir(t)
	refreshCount := 0
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		refreshCount++
		return 0, nil
	}

	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.24\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.5",
  "target":"claude",
  "agents":["linting"],
  "languages":["typescript","python","go"],
  "paths":{
    "typescript":["packages/ballast-typescript"],
    "python":["packages/ballast-python"],
    "go":["packages/ballast-go"]
  }
}`)

	gitInitForUpgrade(t, root)
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"--language", "go", "upgrade"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if refreshCount != 1 {
		t.Fatalf("expected a single refresh install for the selected backend, got %d", refreshCount)
	}
}

func TestRunUpgradeRejectsUnknownOption(t *testing.T) {
	output := captureStdout(t, func() {
		exitCode := run([]string{"upgrade", "--bogus"})
		if exitCode != 1 {
			t.Fatalf("expected exit code 1, got %d", exitCode)
		}
	})

	if !strings.Contains(output, "unknown upgrade option: --bogus") {
		t.Fatalf("expected upgrade option error, got %q", output)
	}
}

func TestRunUpgradeRequiresExistingConfig(t *testing.T) {
	root := resolvedTempDir(t)
	makeGitBoundary(t, root)
	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"upgrade"})
			if exitCode != 1 {
				t.Fatalf("expected exit code 1, got %d", exitCode)
			}
		})
	})

	if !strings.Contains(output, "upgrade requires an existing .rulesrc.json") {
		t.Fatalf("expected missing config error, got %q", output)
	}
}

func TestDetectBrewInstallReturnsFalseWhenBrewNotFound(t *testing.T) {
	originalLookPath := execLookPathFunc
	t.Cleanup(func() { execLookPathFunc = originalLookPath })

	execLookPathFunc = func(file string) (string, error) {
		return "", errors.New("not found")
	}

	if detectBrewInstall() {
		t.Fatal("expected detectBrewInstall to return false when brew is not on PATH")
	}
}

func TestDetectBrewInstallReturnsFalseWhenExeOutsidePrefix(t *testing.T) {
	originalLookPath := execLookPathFunc
	originalOutput := runCommandOutputFunc
	originalExe := osExecutableFunc
	t.Cleanup(func() {
		execLookPathFunc = originalLookPath
		runCommandOutputFunc = originalOutput
		osExecutableFunc = originalExe
	})

	execLookPathFunc = func(file string) (string, error) { return "/usr/local/bin/brew", nil }
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "/opt/homebrew", nil
	}
	osExecutableFunc = func() (string, error) { return "/usr/local/bin/ballast", nil }

	if detectBrewInstall() {
		t.Fatal("expected detectBrewInstall to return false when exe is outside brew prefix")
	}
}

func TestDetectBrewInstallReturnsTrueWhenExeUnderPrefix(t *testing.T) {
	originalLookPath := execLookPathFunc
	originalOutput := runCommandOutputFunc
	originalExe := osExecutableFunc
	t.Cleanup(func() {
		execLookPathFunc = originalLookPath
		runCommandOutputFunc = originalOutput
		osExecutableFunc = originalExe
	})

	execLookPathFunc = func(file string) (string, error) { return "/opt/homebrew/bin/brew", nil }
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "/opt/homebrew", nil
	}
	osExecutableFunc = func() (string, error) { return "/opt/homebrew/bin/ballast", nil }

	if !detectBrewInstall() {
		t.Fatal("expected detectBrewInstall to return true when exe is under brew prefix")
	}
}

func TestRunUpdateRunsBrewWhenBrewInstalled(t *testing.T) {
	originalRun := runCommandFunc
	originalLookPath := execLookPathFunc
	originalOutput := runCommandOutputFunc
	originalExe := osExecutableFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		execLookPathFunc = originalLookPath
		runCommandOutputFunc = originalOutput
		osExecutableFunc = originalExe
	})

	execLookPathFunc = func(file string) (string, error) { return "/opt/homebrew/bin/brew", nil }
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		if len(args) >= 3 && args[0] == "info" && args[1] == "--cask" {
			return "==> ballast\nFrom: https://github.com/everydaydevopsio/homebrew-ballast/blob/HEAD/Casks/ballast.rb", nil
		}
		return "/opt/homebrew", nil
	}
	osExecutableFunc = func() (string, error) { return "/opt/homebrew/bin/ballast", nil }

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	exitCode := run([]string{"update"})
	if exitCode != 0 {
		t.Fatalf("expected exit code 0, got %d", exitCode)
	}

	if len(commands) < 2 {
		t.Fatalf("expected at least 2 commands (brew update + brew upgrade), got %v", commands)
	}
	if got := strings.Join(commands[0], " "); got != "brew update" {
		t.Fatalf("expected first command to be 'brew update', got %q", got)
	}
	if got := commands[1][0]; got != "brew" {
		t.Fatalf("expected second command to start with 'brew', got %q", got)
	}
	if got := commands[1][1]; got != "upgrade" {
		t.Fatalf("expected second command to be 'brew upgrade ...', got %v", commands[1])
	}
	// Verify fully-qualified tap name is used on macOS
	if runtime.GOOS == "darwin" {
		upgradeArgs := strings.Join(commands[1], " ")
		if !strings.Contains(upgradeArgs, "everydaydevopsio/ballast/ballast") {
			t.Fatalf("expected fully-qualified cask name, got %q", upgradeArgs)
		}
	}
}

func TestRunUpdateFailsWhenNotBrewInstalled(t *testing.T) {
	originalLookPath := execLookPathFunc
	t.Cleanup(func() { execLookPathFunc = originalLookPath })

	execLookPathFunc = func(file string) (string, error) {
		return "", errors.New("not found")
	}

	output := captureStdout(t, func() {
		exitCode := run([]string{"update"})
		if exitCode != 1 {
			t.Fatalf("expected exit code 1, got %d", exitCode)
		}
	})

	if !strings.Contains(output, "only supported for Homebrew installations") {
		t.Fatalf("expected non-brew message, got %q", output)
	}
}

func TestRunUpdateRejectsUnknownOption(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() { runCommandFunc = originalRun })

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	output := captureStdout(t, func() {
		exitCode := run([]string{"update", "--bogus"})
		if exitCode != 1 {
			t.Fatalf("expected exit code 1, got %d", exitCode)
		}
	})

	if !strings.Contains(output, "unknown update option: --bogus") {
		t.Fatalf("expected update option error, got %q", output)
	}
	if len(commands) != 0 {
		t.Fatalf("expected no commands to run for invalid update args, got %v", commands)
	}
}

func TestRunUpdateFailsWhenBrewUpdateFails(t *testing.T) {
	originalRun := runCommandFunc
	originalLookPath := execLookPathFunc
	originalOutput := runCommandOutputFunc
	originalExe := osExecutableFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		execLookPathFunc = originalLookPath
		runCommandOutputFunc = originalOutput
		osExecutableFunc = originalExe
	})

	execLookPathFunc = func(file string) (string, error) { return "/opt/homebrew/bin/brew", nil }
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "/opt/homebrew", nil
	}
	osExecutableFunc = func() (string, error) { return "/opt/homebrew/bin/ballast", nil }
	runCommandFunc = func(name string, args []string) error {
		if name == "brew" && len(args) > 0 && args[0] == "update" {
			return errors.New("brew update error")
		}
		return nil
	}

	output := captureStdout(t, func() {
		exitCode := run([]string{"update"})
		if exitCode != 1 {
			t.Fatalf("expected exit code 1, got %d", exitCode)
		}
	})

	if !strings.Contains(output, "brew update failed") {
		t.Fatalf("expected brew update failure message, got %q", output)
	}
}

func TestRunUpdateFailsWhenBrewUpgradeFails(t *testing.T) {
	originalRun := runCommandFunc
	originalLookPath := execLookPathFunc
	originalOutput := runCommandOutputFunc
	originalExe := osExecutableFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		execLookPathFunc = originalLookPath
		runCommandOutputFunc = originalOutput
		osExecutableFunc = originalExe
	})

	execLookPathFunc = func(file string) (string, error) { return "/opt/homebrew/bin/brew", nil }
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "/opt/homebrew", nil
	}
	osExecutableFunc = func() (string, error) { return "/opt/homebrew/bin/ballast", nil }
	runCommandFunc = func(name string, args []string) error {
		if name == "brew" && len(args) > 0 && args[0] == "upgrade" {
			return errors.New("brew upgrade error")
		}
		return nil
	}

	output := captureStdout(t, func() {
		exitCode := run([]string{"update"})
		if exitCode != 1 {
			t.Fatalf("expected exit code 1, got %d", exitCode)
		}
	})

	if !strings.Contains(output, "brew upgrade failed") {
		t.Fatalf("expected brew upgrade failure message, got %q", output)
	}
}

func TestRunUpdateSuccessMessage(t *testing.T) {
	originalRun := runCommandFunc
	originalLookPath := execLookPathFunc
	originalOutput := runCommandOutputFunc
	originalExe := osExecutableFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		execLookPathFunc = originalLookPath
		runCommandOutputFunc = originalOutput
		osExecutableFunc = originalExe
	})

	execLookPathFunc = func(file string) (string, error) { return "/opt/homebrew/bin/brew", nil }
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		if len(args) >= 3 && args[0] == "info" && args[1] == "--cask" {
			return "==> ballast\nFrom: https://github.com/everydaydevopsio/homebrew-ballast/blob/HEAD/Casks/ballast.rb", nil
		}
		return "/opt/homebrew", nil
	}
	osExecutableFunc = func() (string, error) { return "/opt/homebrew/bin/ballast", nil }
	runCommandFunc = func(name string, args []string) error { return nil }

	output := captureStdout(t, func() {
		exitCode := run([]string{"update"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if !strings.Contains(output, "ballast upgrade") {
		t.Fatalf("expected post-update hint to run ballast upgrade, got %q", output)
	}
}

func TestRunUpgradeDoesNotRunBrew(t *testing.T) {
	originalRun := runCommandFunc
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalVersion := version
	originalLookPath := execLookPathFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		version = originalVersion
		execLookPathFunc = originalLookPath
	})
	version = "5.0.6"

	// Even when brew is on PATH, upgrade should not invoke brew
	execLookPathFunc = func(file string) (string, error) { return "/opt/homebrew/bin/brew", nil }

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "ballastVersion":"5.0.5",
  "target":"claude",
  "agents":["local-dev"],
  "languages":["typescript"],
  "paths":{"typescript":["."]}
}`)

	gitInitForUpgrade(t, root)
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"upgrade"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	for _, cmd := range commands {
		if cmd[0] == "brew" {
			t.Fatalf("expected no brew commands from upgrade, got %v", cmd)
		}
	}
}

func TestDetectBrewInstallReturnsFalseWhenPrefixError(t *testing.T) {
	originalLookPath := execLookPathFunc
	originalOutput := runCommandOutputFunc
	t.Cleanup(func() {
		execLookPathFunc = originalLookPath
		runCommandOutputFunc = originalOutput
	})

	execLookPathFunc = func(file string) (string, error) { return "/usr/local/bin/brew", nil }
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "", errors.New("brew --prefix failed")
	}

	if detectBrewInstall() {
		t.Fatal("expected detectBrewInstall to return false when brew --prefix fails")
	}
}

func TestDetectBrewInstallReturnsFalseWhenPrefixEmpty(t *testing.T) {
	originalLookPath := execLookPathFunc
	originalOutput := runCommandOutputFunc
	t.Cleanup(func() {
		execLookPathFunc = originalLookPath
		runCommandOutputFunc = originalOutput
	})

	execLookPathFunc = func(file string) (string, error) { return "/usr/local/bin/brew", nil }
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "", nil
	}

	if detectBrewInstall() {
		t.Fatal("expected detectBrewInstall to return false when brew --prefix returns empty")
	}
}

func TestDetectBrewInstallReturnsFalseWhenExecutableFails(t *testing.T) {
	originalLookPath := execLookPathFunc
	originalOutput := runCommandOutputFunc
	originalExe := osExecutableFunc
	t.Cleanup(func() {
		execLookPathFunc = originalLookPath
		runCommandOutputFunc = originalOutput
		osExecutableFunc = originalExe
	})

	execLookPathFunc = func(file string) (string, error) { return "/usr/local/bin/brew", nil }
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "/opt/homebrew", nil
	}
	osExecutableFunc = func() (string, error) { return "", errors.New("cannot determine executable") }

	if detectBrewInstall() {
		t.Fatal("expected detectBrewInstall to return false when os.Executable fails")
	}
}

func TestDetectBrewInstallSafePathPrefixCheck(t *testing.T) {
	originalLookPath := execLookPathFunc
	originalOutput := runCommandOutputFunc
	originalExe := osExecutableFunc
	t.Cleanup(func() {
		execLookPathFunc = originalLookPath
		runCommandOutputFunc = originalOutput
		osExecutableFunc = originalExe
	})

	execLookPathFunc = func(file string) (string, error) { return "/opt/homebrew/bin/brew", nil }
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "/opt/homebrew", nil
	}
	// Path starts with prefix string but is NOT under the directory
	osExecutableFunc = func() (string, error) { return "/opt/homebrew-old/bin/ballast", nil }

	if detectBrewInstall() {
		t.Fatal("expected detectBrewInstall to return false for path with shared string prefix but different directory")
	}
}

func TestBrewUpgradeArgsReturnsNonEmpty(t *testing.T) {
	args := brewUpgradeArgs()
	if len(args) == 0 {
		t.Fatal("expected brewUpgradeArgs to return non-empty args")
	}
	if args[0] != "upgrade" {
		t.Fatalf("expected first arg to be 'upgrade', got %q", args[0])
	}
}

func TestBrewUpgradeArgsUsesFullyQualifiedName(t *testing.T) {
	args := brewUpgradeArgs()
	// Both darwin and linux should use the fully-qualified tap name
	found := false
	for _, a := range args {
		if a == "everydaydevopsio/ballast/ballast" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected fully-qualified tap name in args, got %v", args)
	}
}

func TestBrewCaskCollisionWarning(t *testing.T) {
	warningLines := brewCaskCollisionWarning(true, func() bool { return true }, func() (bool, error) {
		return true, nil
	})

	tests := []struct {
		name          string
		isDarwin      bool
		brewInstalled bool
		wrongCask     bool
		wrongCaskErr  error
		wantWarning   bool
	}{
		{name: "hijacked token on brew-installed macOS warns", isDarwin: true, brewInstalled: true, wrongCask: true, wantWarning: true},
		{name: "correct tap cask stays quiet", isDarwin: true, brewInstalled: true, wrongCask: false},
		{name: "non-brew install stays quiet", isDarwin: true, brewInstalled: false, wrongCask: true},
		{name: "non-darwin stays quiet", isDarwin: false, brewInstalled: true, wrongCask: true},
		{name: "brew lookup failure stays quiet", isDarwin: true, brewInstalled: true, wrongCask: true, wrongCaskErr: errors.New("brew exploded")},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			got := brewCaskCollisionWarning(
				testCase.isDarwin,
				func() bool { return testCase.brewInstalled },
				func() (bool, error) { return testCase.wrongCask, testCase.wrongCaskErr },
			)
			if testCase.wantWarning {
				if len(got) == 0 {
					t.Fatal("expected a warning, got none")
				}
				return
			}
			if got != nil {
				t.Fatalf("expected no warning, got %#v", got)
			}
		})
	}

	joined := strings.Join(warningLines, "\n")
	if !strings.Contains(joined, "everydaydevopsio/ballast/ballast") {
		t.Fatalf("expected the fully-qualified remediation command, got %q", joined)
	}
	if !strings.Contains(joined, "ballast update") {
		t.Fatalf("expected the self-healing command in the remediation, got %q", joined)
	}
}

func TestRemoveManagedSkillPathLeavesDirectoryAtLegacyClaudePath(t *testing.T) {
	root := resolvedTempDir(t)
	// A directory sitting at the file-shaped legacy path is not the old
	// bundle. os.Remove returns EISDIR on it, which would abort a Claude
	// refresh or target removal; every backend leaves it alone.
	legacyDir := filepath.Join(root, ".claude", "skills", "owasp-security-scan.skill")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatalf("create legacy dir: %v", err)
	}

	if err := removeManagedSkillPath(root, "claude", legacyDir); err != nil {
		t.Fatalf("expected a directory at the legacy path to be tolerated, got %v", err)
	}
	if _, err := os.Stat(legacyDir); err != nil {
		t.Fatalf("expected directory preserved: %v", err)
	}

	// A missing legacy path is also a no-op, not an error.
	absent := filepath.Join(root, ".claude", "skills", "not-installed.skill")
	if err := removeManagedSkillPath(root, "claude", absent); err != nil {
		t.Fatalf("expected a missing legacy path to be tolerated, got %v", err)
	}

	// A real bundle is still removed.
	bundle := filepath.Join(root, ".claude", "skills", "github-health-check.skill")
	if err := os.WriteFile(bundle, []byte("PK\x03\x04"), 0o644); err != nil {
		t.Fatalf("seed bundle: %v", err)
	}
	if err := removeManagedSkillPath(root, "claude", bundle); err != nil {
		t.Fatalf("removeManagedSkillPath(bundle): %v", err)
	}
	if _, err := os.Stat(bundle); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected legacy bundle removed, got err=%v", err)
	}
}

func TestDetectWrongBrewCaskDetectsHijackedTokenWithOurPayload(t *testing.T) {
	originalOutput := runCommandOutputFunc
	t.Cleanup(func() { runCommandOutputFunc = originalOutput })

	// Real-world shape: our 5.20.0 is what is installed in the Caskroom, but
	// the bare token now resolves to the unrelated core cask, which brew
	// reports as an "upgrade" to 2.0.0 and refuses because it is disabled.
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return strings.Join([]string{
			"==> ballast (ballast): 5.20.0 → 2.0.0",
			"Status Bar app to keep the audio balance from drifting",
			"https://jamsinclair.nz/ballast",
			"Disabled because it does not pass the macOS Gatekeeper check! It was disabled on 2026-09-01.",
			"Installed (on request)",
			"/opt/homebrew/Caskroom/ballast/5.20.0 (3MB)",
			"  Installed on 2026-09-21 at 18:22:04",
			"From: https://github.com/Homebrew/homebrew-cask/blob/HEAD/Casks/b/ballast.rb",
		}, "\n"), nil
	}

	wrong, err := detectWrongBrewCask()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !wrong {
		t.Fatal("expected the hijacked bare cask token to be detected")
	}
}

func TestDetectWrongBrewCaskReturnsTrueForCoreCask(t *testing.T) {
	originalOutput := runCommandOutputFunc
	t.Cleanup(func() { runCommandOutputFunc = originalOutput })

	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "==> ballast (ballast): 2.0.0\nStatus Bar app\nhttps://jamsinclair.nz/ballast\nInstalled\n/opt/homebrew/Caskroom/ballast/2.0.0 (2.3MB)\nFrom: https://github.com/Homebrew/homebrew-cask/blob/HEAD/Casks/b/ballast.rb", nil
	}

	wrong, err := detectWrongBrewCask()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !wrong {
		t.Fatal("expected detectWrongBrewCask to return true for core cask")
	}
}

func TestDetectWrongBrewCaskReturnsFalseForTapCask(t *testing.T) {
	originalOutput := runCommandOutputFunc
	t.Cleanup(func() { runCommandOutputFunc = originalOutput })

	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "==> ballast (ballast): 5.10.3\nCLI that installs AI agent rules\nInstalled\n/opt/homebrew/Caskroom/ballast/5.10.3\nFrom: https://github.com/everydaydevopsio/homebrew-ballast/blob/HEAD/Casks/ballast.rb", nil
	}

	wrong, err := detectWrongBrewCask()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if wrong {
		t.Fatal("expected detectWrongBrewCask to return false for tap cask")
	}
}

func TestDetectWrongBrewCaskReturnsFalseWhenNotInstalled(t *testing.T) {
	originalOutput := runCommandOutputFunc
	t.Cleanup(func() { runCommandOutputFunc = originalOutput })

	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "==> ballast (ballast): 2.0.0\nStatus Bar app\nhttps://jamsinclair.nz/ballast\nNot installed\nFrom: https://github.com/Homebrew/homebrew-cask/blob/HEAD/Casks/b/ballast.rb", nil
	}

	wrong, err := detectWrongBrewCask()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if wrong {
		t.Fatal("expected detectWrongBrewCask to return false when core cask is not installed")
	}
}

func TestDetectWrongBrewCaskReturnsFalseOnError(t *testing.T) {
	originalOutput := runCommandOutputFunc
	t.Cleanup(func() { runCommandOutputFunc = originalOutput })

	runCommandOutputFunc = func(name string, args []string) (string, error) {
		return "", errors.New("not installed")
	}

	wrong, err := detectWrongBrewCask()
	if err == nil {
		t.Fatal("expected error")
	}
	if wrong {
		t.Fatal("expected false on error")
	}
}

func TestRunUpdateFixesWrongCaskOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only test")
	}

	originalRun := runCommandFunc
	originalLookPath := execLookPathFunc
	originalOutput := runCommandOutputFunc
	originalExe := osExecutableFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		execLookPathFunc = originalLookPath
		runCommandOutputFunc = originalOutput
		osExecutableFunc = originalExe
	})

	execLookPathFunc = func(file string) (string, error) { return "/opt/homebrew/bin/brew", nil }
	osExecutableFunc = func() (string, error) { return "/opt/homebrew/bin/ballast", nil }

	runCommandOutputFunc = func(name string, args []string) (string, error) {
		if len(args) >= 3 && args[0] == "info" && args[1] == "--cask" {
			return "==> ballast\nInstalled\n/opt/homebrew/Caskroom/ballast/2.0.0\nFrom: https://github.com/Homebrew/homebrew-cask/blob/HEAD/Casks/b/ballast.rb", nil
		}
		return "/opt/homebrew", nil
	}

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	output := captureStdout(t, func() {
		exitCode := run([]string{"update"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if !strings.Contains(output, "unrelated audio-balance app") {
		t.Fatalf("expected wrong-cask warning, got %q", output)
	}

	// Should uninstall wrong cask then install correct one
	foundUninstall := false
	foundInstall := false
	for _, cmd := range commands {
		joined := strings.Join(cmd, " ")
		if strings.Contains(joined, "uninstall --cask ballast") {
			foundUninstall = true
		}
		if strings.Contains(joined, "install --cask everydaydevopsio/ballast/ballast") {
			foundInstall = true
		}
	}
	if !foundUninstall {
		t.Fatalf("expected uninstall of wrong cask, commands: %v", commands)
	}
	if !foundInstall {
		t.Fatalf("expected install of correct cask, commands: %v", commands)
	}
}

func TestRunInstallRefreshConfigUsesSavedConfig(t *testing.T) {
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	var invocation backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocation = backendInvocation{Binary: binary, Args: append([]string(nil), args...), Env: cloneEnvMap(env)}
		return 0, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"target":"claude","agents":["local-dev"]}`)

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--refresh-config"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if got := strings.Join(invocation.Args, " "); got != "install --yes" {
		t.Fatalf("expected refresh-config to forward install --yes, got %q", got)
	}
	if invocation.Env["BALLAST_REFRESH_SKILLS"] != "1" {
		t.Fatalf("expected refresh-config to enable managed skill refresh, got %#v", invocation.Env)
	}
	if invocation.Env["BALLAST_REFRESH_TASK_RULES"] != "1" {
		t.Fatalf("expected refresh-config to enable task rule refresh, got %#v", invocation.Env)
	}
}

func TestRunInstallRefreshConfigPreservesDiscoveryExcludePaths(t *testing.T) {
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "packages", "web", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "packages", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, "examples", "terraform", "main.tf"), "terraform {}\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude", "codex"],
  "agents": ["linting"],
  "skills": [],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["packages/web"],
    "python": ["packages/api"]
  },
  "discovery": {"excludePaths": ["examples"]}
}`)

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--refresh-config"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	config, err := loadMonorepoConfig(root)
	if err != nil {
		t.Fatalf("loadMonorepoConfig returned error: %v", err)
	}
	if config.Discovery == nil || !reflect.DeepEqual(config.Discovery.ExcludePaths, []string{"examples"}) {
		t.Fatalf("expected discovery exclude paths to be preserved, got %#v", config.Discovery)
	}
	if slices.Contains(config.Languages, "terraform") {
		t.Fatalf("expected excluded example terraform profile to stay out of languages, got %#v", config.Languages)
	}
}

func TestRunInstallRefreshConfigCleansUpSingleLanguageStaleSelections(t *testing.T) {
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"target":"opencode","agents":["linting"],"skills":[]}`)
	staleSkill := filepath.Join(root, ".opencode", "skills", "owasp-security-scan.md")
	mustWriteFile(t, staleSkill, "# Skill\n\n<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast). Do not edit this section. -->\n")

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--refresh-config"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if _, err := os.Stat(staleSkill); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale single-language managed skill to be removed, stat err=%v", err)
	}
}

func TestRunInstallRefreshConfigCleansUpLegacyAndNativeCodexSkills(t *testing.T) {
	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"target":"codex","agents":["linting"],"skills":[]}`)
	legacySkill := filepath.Join(root, ".codex", "rules", "owasp-security-scan.md")
	nativeSkill := filepath.Join(root, ".codex", "skills", "github-health-check", "SKILL.md")
	nativeReference := filepath.Join(root, ".codex", "skills", "github-health-check", "references", "details.md")
	mustWriteFile(t, legacySkill, "<!-- Created by Ballast. Do not edit this section. -->\n")
	mustWriteFile(t, nativeSkill, "---\nname: github-health-check\n---\n\n<!-- Created by Ballast. Do not edit this section. -->\n")
	mustWriteFile(t, nativeReference, "managed reference\n")

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--refresh-config"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if _, err := os.Stat(legacySkill); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected legacy codex skill to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Dir(nativeSkill)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected native codex skill directory to be removed, stat err=%v", err)
	}
}

func TestRunInstallCLICommand(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
	})

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "pyproject.toml"), "[project]\nname='api'\n")
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install-cli", "--language", "python", "--version", "5.0.2"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(commands) != 1 {
		t.Fatalf("expected 1 install command, got %#v", commands)
	}
	if got := strings.Join(commands[0], " "); got != `env UV_TOOL_DIR=`+filepath.Join(root, ".ballast", "tools", "python")+` UV_TOOL_BIN_DIR=`+filepath.Join(root, ".ballast", "bin")+` uv tool install --reinstall --from https://github.com/everydaydevopsio/ballast/releases/download/v5.0.2/ballast_python-5.0.2-py3-none-any.whl ballast-python` {
		t.Fatalf("unexpected install-cli command: %q", got)
	}
}

func TestRunInstallCLIGoUsesReleaseArchiveForPinnedVersion(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
	})

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	binaryName, payload, requestedPaths := serveReleaseForVersion(t, "5.0.2")

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "go.mod"), "module example.com/test\n\ngo 1.24\n")
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install-cli", "--language", "go", "--version", "5.0.2"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	// The release install runs in-process. Spawning anything here would
	// reintroduce the dependency on sh, curl, tar, openssl, or PowerShell.
	if len(commands) != 0 {
		t.Fatalf("expected the release install to run no external commands, got %#v", commands)
	}

	requested := strings.Join(requestedPaths(), " ")
	if !strings.Contains(requested, "/v5.0.2/ballast-go_5.0.2_") {
		t.Fatalf("expected installer to fetch the pinned release archive, got %q", requested)
	}
	if !strings.Contains(requested, "/v5.0.2/ballast-go_checksums.txt") {
		t.Fatalf("expected installer to fetch the published checksum asset, got %q", requested)
	}

	installed, err := os.ReadFile(filepath.Join(root, ".ballast", "bin", binaryName))
	if err != nil {
		t.Fatalf("read installed backend: %v", err)
	}
	if !bytes.Equal(installed, payload) {
		t.Fatalf("expected the released payload to be installed, got %q", installed)
	}
}

func TestRunInstallCLICommandInstallsAllLanguagesByDefault(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "5.0.2"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	binaryName, _, requestedPaths := serveReleaseForVersion(t, "5.0.2")

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install-cli"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	// TypeScript and Python install through external package managers; the Go
	// backend installs in-process, so only two commands are spawned.
	if len(commands) != 2 {
		t.Fatalf("expected 2 install commands, got %#v", commands)
	}
	if got := strings.Join(commands[1], " "); got != `env UV_TOOL_DIR=`+filepath.Join(root, ".ballast", "tools", "python")+` UV_TOOL_BIN_DIR=`+filepath.Join(root, ".ballast", "bin")+` uv tool install --reinstall --from https://github.com/everydaydevopsio/ballast/releases/download/v5.0.2/ballast_python-5.0.2-py3-none-any.whl ballast-python` {
		t.Fatalf("unexpected default python install command: %q", got)
	}
	if requested := strings.Join(requestedPaths(), " "); !strings.Contains(requested, "/v5.0.2/ballast-go_5.0.2_") {
		t.Fatalf("expected the default install to fetch the go backend release, got %q", requested)
	}
	if _, err := os.Stat(filepath.Join(root, ".ballast", "bin", binaryName)); err != nil {
		t.Fatalf("expected the go backend to be installed: %v", err)
	}
}

func TestRunInstallCLIUsesRulesrcVersionByDefault(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "5.0.6"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"ballastVersion":"5.0.5","languages":["python"]}`)
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install-cli", "--language", "python"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(commands) != 1 {
		t.Fatalf("expected 1 install command, got %#v", commands)
	}
	got := strings.Join(commands[0], " ")
	if !strings.Contains(got, "releases/download/v5.0.5/ballast_python-5.0.5-py3-none-any.whl") {
		t.Fatalf("expected install-cli to use .rulesrc.json version 5.0.5, got %q", got)
	}
	if strings.Contains(got, "5.0.6") {
		t.Fatalf("expected install-cli not to use running wrapper version, got %q", got)
	}
}

func TestRunInstallCLIRequiresWrapperAtLeastRulesrcVersion(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "5.0.4"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"ballastVersion":"5.0.5","languages":["python"]}`)
	output := captureStdout(t, func() {
		withWorkingDir(t, root, func() {
			exitCode := run([]string{"install-cli", "--language", "python"})
			if exitCode != 1 {
				t.Fatalf("expected exit code 1, got %d", exitCode)
			}
		})
	})

	if len(commands) != 0 {
		t.Fatalf("expected no install commands, got %#v", commands)
	}
	if !strings.Contains(output, ".rulesrc.json requires Ballast 5.0.5 but this ballast is 5.0.4") {
		t.Fatalf("expected update guidance, got %q", output)
	}
}

func TestResolveInstallCLIVersion(t *testing.T) {
	originalVersion := version
	t.Cleanup(func() {
		version = originalVersion
	})

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"ballastVersion":"v5.0.5"}`)

	version = "5.0.6"
	got, err := resolveInstallCLIVersion(root, "5.0.4")
	if err != nil {
		t.Fatalf("explicit version returned error: %v", err)
	}
	if got != "5.0.4" {
		t.Fatalf("expected explicit version to win, got %q", got)
	}

	got, err = resolveInstallCLIVersion(root, "")
	if err != nil {
		t.Fatalf("rulesrc version returned error: %v", err)
	}
	if got != "5.0.5" {
		t.Fatalf("expected rulesrc version, got %q", got)
	}

	version = "dev"
	got, err = resolveInstallCLIVersion(root, "")
	if err != nil {
		t.Fatalf("dev wrapper should allow rulesrc release target: %v", err)
	}
	if got != "5.0.5" {
		t.Fatalf("expected rulesrc version for dev wrapper, got %q", got)
	}

	emptyRoot := resolvedTempDir(t)
	got, err = resolveInstallCLIVersion(emptyRoot, "")
	if err != nil {
		t.Fatalf("missing config returned error: %v", err)
	}
	if got != "" {
		t.Fatalf("expected no default version without config, got %q", got)
	}

	missingVersionRoot := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(missingVersionRoot, ".rulesrc.json"), `{"languages":["python"]}`)
	got, err = resolveInstallCLIVersion(missingVersionRoot, "")
	if err != nil {
		t.Fatalf("missing rulesrc version returned error: %v", err)
	}
	if got != "" {
		t.Fatalf("expected no default version without ballastVersion, got %q", got)
	}
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		name  string
		left  string
		right string
		want  int
	}{
		{name: "equal", left: "5.0.5", right: "5.0.5", want: 0},
		{name: "left older", left: "5.0.4", right: "5.0.5", want: -1},
		{name: "left newer", left: "5.0.6", right: "5.0.5", want: 1},
		{name: "missing patch equals zero", left: "5.0", right: "5.0.0", want: 0},
		{name: "numeric not lexical", left: "5.10.0", right: "5.9.9", want: 1},
		{name: "parseable beats unparseable", left: "5.0.0", right: "dev", want: 1},
		{name: "unparseable loses to parseable", left: "dev", right: "5.0.0", want: -1},
		{name: "partial numeric part is unparseable", left: "5-rc1.0.0", right: "5.0.0", want: -1},
		{name: "lexical fallback older", left: "alpha", right: "beta", want: -1},
		{name: "lexical fallback newer", left: "beta", right: "alpha", want: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := compareVersions(tt.left, tt.right)
			if got != tt.want {
				t.Fatalf("compareVersions(%q, %q) = %d, want %d", tt.left, tt.right, got, tt.want)
			}
		})
	}
}

func TestRunInstallCLICommandInstallsGoBackendForAnsibleLanguage(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "5.0.2"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	binaryName, _, requestedPaths := serveReleaseForVersion(t, "5.0.2")

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "ansible.cfg"), "[defaults]\n")
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install-cli", "--language", "ansible", "--version", "5.0.2"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(commands) != 0 {
		t.Fatalf("expected the release install to run no external commands, got %#v", commands)
	}
	if requested := strings.Join(requestedPaths(), " "); !strings.Contains(requested, "ballast-go_5.0.2_") {
		t.Fatalf("expected ansible install-cli to reuse ballast-go backend, got %q", requested)
	}
	if _, err := os.Stat(filepath.Join(root, ".ballast", "bin", binaryName)); err != nil {
		t.Fatalf("expected the go backend to be installed for ansible: %v", err)
	}
}

func TestRunInstallCLICommandInstallsGoBackendForTerraformLanguage(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "5.0.2"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	binaryName, _, requestedPaths := serveReleaseForVersion(t, "5.0.2")

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".terraform-version"), "1.8.5\n")
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install-cli", "--language", "terraform", "--version", "5.0.2"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(commands) != 0 {
		t.Fatalf("expected the release install to run no external commands, got %#v", commands)
	}
	if requested := strings.Join(requestedPaths(), " "); !strings.Contains(requested, "ballast-go_5.0.2_") {
		t.Fatalf("expected terraform install-cli to reuse ballast-go backend, got %q", requested)
	}
	if _, err := os.Stat(filepath.Join(root, ".ballast", "bin", binaryName)); err != nil {
		t.Fatalf("expected the go backend to be installed for terraform: %v", err)
	}
}

func TestRunInstallCLICommandInstallsGoBackendForDartLanguage(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "5.0.2"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	binaryName, _, requestedPaths := serveReleaseForVersion(t, "5.0.2")

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "pubspec.yaml"), "name: mobile\ndependencies:\n  flutter:\n    sdk: flutter\n")
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install-cli", "--language", "dart", "--version", "5.0.2"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(commands) != 0 {
		t.Fatalf("expected the release install to run no external commands, got %#v", commands)
	}
	if requested := strings.Join(requestedPaths(), " "); !strings.Contains(requested, "ballast-go_5.0.2_") {
		t.Fatalf("expected dart install-cli to reuse ballast-go backend, got %q", requested)
	}
	if _, err := os.Stat(filepath.Join(root, ".ballast", "bin", binaryName)); err != nil {
		t.Fatalf("expected the go backend to be installed for dart: %v", err)
	}
}

func TestRunInstallCLICreatesLocalBallastDirectories(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
	})

	runCommandFunc = func(name string, args []string) error { return nil }

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install-cli", "--language", "go", "--version", "5.0.2"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if _, err := os.Stat(filepath.Join(root, ".ballast", "bin")); err != nil {
		t.Fatalf("expected .ballast/bin to exist, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".ballast", "tools")); err != nil {
		t.Fatalf("expected .ballast/tools to exist, got %v", err)
	}
}

func TestPythonInstallCommandErrorsForDevVersionOutsideSourceTree(t *testing.T) {
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "dev"
	osExecutableFunc = func() (string, error) {
		return filepath.Join(resolvedTempDir(t), "outside-ballast", "ballast"), nil
	}

	root := resolvedTempDir(t)
	command, err := toolsByLanguage[langPython].installCommand("", root)
	if err == nil {
		t.Fatalf("expected dev version outside source tree to error, got command %#v", command)
	}
	if !strings.Contains(err.Error(), "requires a release version or a ballast source checkout") {
		t.Fatalf("unexpected install error: %v", err)
	}
}

func TestRunInstallCLIUsesLocalSourcesForDevWrapper(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "dev"
	sourceRoot := resolvedTempDir(t)
	projectRoot := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	ballastContent(t, sourceRoot)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.24\n")
	osExecutableFunc = func() (string, error) {
		return filepath.Join(sourceRoot, "cli", "ballast", "ballast"), nil
	}

	var commands [][]string
	runCommandFunc = recordingTypeScriptBuild(t, &commands)

	mustWriteFile(t, filepath.Join(projectRoot, "package.json"), "{}")
	withWorkingDir(t, projectRoot, func() {
		exitCode := run([]string{"install-cli"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	commands = assertTypeScriptSourceBuild(t, commands, sourceRoot, projectRoot)
	if len(commands) != 2 {
		t.Fatalf("expected 2 more install commands, got %#v", commands)
	}
	if got := strings.Join(commands[0], " "); got != "env UV_TOOL_DIR="+filepath.Join(projectRoot, ".ballast", "tools", "python")+" UV_TOOL_BIN_DIR="+filepath.Join(projectRoot, ".ballast", "bin")+" uv tool install --reinstall "+filepath.Join(sourceRoot, "packages", "ballast-python") {
		t.Fatalf("unexpected local python install command: %q", got)
	}
	if got := strings.Join(commands[1], " "); got != "go build -C "+filepath.Join(sourceRoot, "packages", "ballast-go")+" -o "+filepath.Join(projectRoot, ".ballast", "bin", "ballast-go")+" ./cmd/ballast-go" {
		t.Fatalf("unexpected local go install command: %q", got)
	}
}

func TestRunInstallCLIUsesLocalSourcesInsideSourceCheckoutForReleaseWrapper(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "5.0.4"
	sourceRoot := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(sourceRoot, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	ballastContent(t, sourceRoot)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.24\n")
	osExecutableFunc = func() (string, error) {
		return filepath.Join(resolvedTempDir(t), "bin", "ballast"), nil
	}

	var commands [][]string
	runCommandFunc = recordingTypeScriptBuild(t, &commands)

	withWorkingDir(t, sourceRoot, func() {
		exitCode := run([]string{"install-cli"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	commands = assertTypeScriptSourceBuild(t, commands, sourceRoot, sourceRoot)
	if len(commands) != 2 {
		t.Fatalf("expected 2 more install commands, got %#v", commands)
	}
	if got := strings.Join(commands[0], " "); got != "env UV_TOOL_DIR="+filepath.Join(sourceRoot, ".ballast", "tools", "python")+" UV_TOOL_BIN_DIR="+filepath.Join(sourceRoot, ".ballast", "bin")+" uv tool install --reinstall "+filepath.Join(sourceRoot, "packages", "ballast-python") {
		t.Fatalf("unexpected local python install command: %q", got)
	}
	if got := strings.Join(commands[1], " "); got != "go build -C "+filepath.Join(sourceRoot, "packages", "ballast-go")+" -o "+filepath.Join(sourceRoot, ".ballast", "bin", "ballast-go")+" ./cmd/ballast-go" {
		t.Fatalf("unexpected local go install command: %q", got)
	}
}

func TestResolveLocalBackendCommandUsesGoBinaryForTerraform(t *testing.T) {
	repoRoot := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(repoRoot, "packages", "ballast-go", "ballast-go"), "")

	resolved := resolveLocalBackendCommand(repoRoot, langTerraform)
	if resolved.Binary != filepath.Join(repoRoot, "packages", "ballast-go", "ballast-go") {
		t.Fatalf("expected terraform local backend to reuse ballast-go binary, got %#v", resolved)
	}
}

func TestProjectLocalBackendCommandUsesGoBinaryForTerraform(t *testing.T) {
	projectRoot := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(projectRoot, ".ballast", "bin", "ballast-go"), "")

	resolved := projectLocalBackendCommand(projectRoot, langTerraform)
	if resolved.Binary != filepath.Join(projectRoot, ".ballast", "bin", "ballast-go") {
		t.Fatalf("expected terraform project-local backend to reuse ballast-go binary, got %#v", resolved)
	}
}

func TestSiblingBackendBinaryUsesGoBinaryForTerraform(t *testing.T) {
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		osExecutableFunc = originalExecutable
	})

	binDir := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(binDir, "ballast-go"), "")
	osExecutableFunc = func() (string, error) {
		return filepath.Join(binDir, "ballast"), nil
	}

	got, ok := siblingBackendBinary(langTerraform)
	if !ok {
		t.Fatal("expected terraform sibling backend binary to be found")
	}
	if got != filepath.Join(binDir, "ballast-go") {
		t.Fatalf("expected terraform sibling backend to reuse ballast-go binary, got %q", got)
	}
}

func TestRunInstallCLIUsesPinnedReleaseVersionsInsideSourceCheckout(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "5.0.6"
	sourceRoot := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(sourceRoot, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.24\n")
	osExecutableFunc = func() (string, error) {
		return filepath.Join(resolvedTempDir(t), "bin", "ballast"), nil
	}

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	binaryName, _, requestedPaths := serveReleaseForVersion(t, "5.0.5")

	withWorkingDir(t, sourceRoot, func() {
		exitCode := run([]string{"install-cli", "--version", "5.0.5"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(commands) != 2 {
		t.Fatalf("expected 2 install commands, got %#v", commands)
	}
	if got := strings.Join(commands[0], " "); got != "npm install --prefix "+filepath.Join(sourceRoot, ".ballast", "tools", "typescript")+" @everydaydevopsio/ballast@5.0.5" {
		t.Fatalf("expected pinned typescript release install, got %q", got)
	}
	if got := strings.Join(commands[1], " "); got != "env UV_TOOL_DIR="+filepath.Join(sourceRoot, ".ballast", "tools", "python")+" UV_TOOL_BIN_DIR="+filepath.Join(sourceRoot, ".ballast", "bin")+" uv tool install --reinstall --from https://github.com/everydaydevopsio/ballast/releases/download/v5.0.5/ballast_python-5.0.5-py3-none-any.whl ballast-python" {
		t.Fatalf("expected pinned python release install, got %q", got)
	}
	if requested := strings.Join(requestedPaths(), " "); !strings.Contains(requested, "/v5.0.5/ballast-go_5.0.5_") {
		t.Fatalf("expected pinned go release install, got %q", requested)
	}
	if _, err := os.Stat(filepath.Join(sourceRoot, ".ballast", "bin", binaryName)); err != nil {
		t.Fatalf("expected the pinned go backend to be installed: %v", err)
	}
}

func TestRunInstallCLIUsesLocalSourcesFromNestedPackageDirForReleaseWrapper(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "5.0.4"
	sourceRoot := resolvedTempDir(t)
	nestedRoot := filepath.Join(sourceRoot, "packages", "ballast-python")
	mustWriteFile(t, filepath.Join(sourceRoot, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	ballastContent(t, sourceRoot)
	mustWriteFile(t, filepath.Join(nestedRoot, "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.24\n")
	osExecutableFunc = func() (string, error) {
		return filepath.Join(resolvedTempDir(t), "bin", "ballast"), nil
	}

	var commands [][]string
	runCommandFunc = recordingTypeScriptBuild(t, &commands)

	withWorkingDir(t, nestedRoot, func() {
		exitCode := run([]string{"install-cli"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	commands = assertTypeScriptSourceBuild(t, commands, sourceRoot, nestedRoot)
	if len(commands) != 2 {
		t.Fatalf("expected 2 more install commands, got %#v", commands)
	}
	if got := strings.Join(commands[0], " "); got != "env UV_TOOL_DIR="+filepath.Join(nestedRoot, ".ballast", "tools", "python")+" UV_TOOL_BIN_DIR="+filepath.Join(nestedRoot, ".ballast", "bin")+" uv tool install --reinstall "+filepath.Join(sourceRoot, "packages", "ballast-python") {
		t.Fatalf("unexpected local python install command: %q", got)
	}
	if got := strings.Join(commands[1], " "); got != "go build -C "+filepath.Join(sourceRoot, "packages", "ballast-go")+" -o "+filepath.Join(nestedRoot, ".ballast", "bin", "ballast-go")+" ./cmd/ballast-go" {
		t.Fatalf("unexpected local go install command: %q", got)
	}
}

func TestDetectRepoProfilesFindsMultiLanguageMonorepo(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, "tools", "worker", "go.mod"), "module example.com/worker\n\ngo 1.24\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("detectRepoProfiles returned error: %v", err)
	}

	if len(profiles) != 3 {
		t.Fatalf("expected 3 profiles, got %d: %#v", len(profiles), profiles)
	}

	want := []repoProfile{
		{Language: langTypeScript, Paths: []string{filepath.Join(root, "apps", "frontend")}},
		{Language: langPython, Paths: []string{filepath.Join(root, "services", "api")}},
		{Language: langGo, Paths: []string{filepath.Join(root, "tools", "worker")}},
	}
	if !reflect.DeepEqual(profiles, want) {
		t.Fatalf("expected profiles %#v, got %#v", want, profiles)
	}
}

func TestDetectRepoProfilesHonorsConfigExcludePaths(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "packages", "web", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "examples", "web", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "examples", "ansible", "playbook.yml"), "---\n")
	mustWriteFile(t, filepath.Join(root, "examples", "terraform", "main.tf"), "terraform {}\n")

	profiles, err := detectRepoProfilesWithConfig(root, &monorepoConfig{
		Discovery: &discoveryConfig{ExcludePaths: []string{"examples/"}},
	})
	if err != nil {
		t.Fatalf("detectRepoProfilesWithConfig returned error: %v", err)
	}

	want := []repoProfile{
		{Language: langTypeScript, Paths: []string{filepath.Join(root, "packages", "web")}},
	}
	if !reflect.DeepEqual(profiles, want) {
		t.Fatalf("expected excluded examples to be skipped; want %#v, got %#v", want, profiles)
	}
}

func TestDiscoveryConfigFromConfigNormalizesExcludePaths(t *testing.T) {
	config := &monorepoConfig{
		Discovery: &discoveryConfig{ExcludePaths: []string{
			" examples/ ",
			"examples",
			".",
			"/tmp/outside",
			"../outside",
		}},
	}

	discovery := discoveryConfigFromConfig(config)
	if discovery == nil {
		t.Fatal("expected normalized discovery config")
	}
	want := []string{"examples"}
	if !reflect.DeepEqual(discovery.ExcludePaths, want) {
		t.Fatalf("expected normalized exclude paths %#v, got %#v", want, discovery.ExcludePaths)
	}
	if got := discoveryConfigFromConfig(nil); got != nil {
		t.Fatalf("expected nil config to produce nil discovery config, got %#v", got)
	}
	if got := discoveryConfigFromConfig(&monorepoConfig{}); got != nil {
		t.Fatalf("expected missing discovery config to produce nil, got %#v", got)
	}
	if got := discoveryConfigFromConfig(&monorepoConfig{Discovery: &discoveryConfig{ExcludePaths: []string{"."}}}); got != nil {
		t.Fatalf("expected empty normalized discovery config to produce nil, got %#v", got)
	}
}

func TestDetectRepoProfilesFindsAnsibleProfile(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "infra", "ansible", "ansible.cfg"), "[defaults]\n")
	mustWriteFile(t, filepath.Join(root, "infra", "ansible", "playbook.yml"), "---\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("detectRepoProfiles returned error: %v", err)
	}

	want := []repoProfile{
		{Language: langAnsible, Paths: []string{filepath.Join(root, "infra", "ansible")}},
	}
	if !reflect.DeepEqual(profiles, want) {
		t.Fatalf("expected ansible profile %#v, got %#v", want, profiles)
	}
}

func TestDetectRepoProfilesFindsAnsibleProfileFromRequirementsYaml(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "infra", "ansible", "requirements.yaml"), "---\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("detectRepoProfiles returned error: %v", err)
	}

	want := []repoProfile{
		{Language: langAnsible, Paths: []string{filepath.Join(root, "infra", "ansible")}},
	}
	if !reflect.DeepEqual(profiles, want) {
		t.Fatalf("expected ansible profile %#v, got %#v", want, profiles)
	}
}

func TestDetectRepoProfilesFindsTerraformProfile(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "infra", "terraform", ".terraform-version"), "1.8.5\n")
	mustWriteFile(t, filepath.Join(root, "infra", "terraform", "versions.tf"), "terraform {}\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("detectRepoProfiles returned error: %v", err)
	}

	want := []repoProfile{
		{Language: langTerraform, Paths: []string{filepath.Join(root, "infra", "terraform")}},
	}
	if !reflect.DeepEqual(profiles, want) {
		t.Fatalf("expected terraform profile %#v, got %#v", want, profiles)
	}
}

func TestDetectRepoProfilesFindsDartFlutterProfile(t *testing.T) {
	root := resolvedTempDir(t)
	app := filepath.Join(root, "apps", "mobile")
	mustWriteFile(t, filepath.Join(app, "pubspec.yaml"), "name: mobile\ndependencies:\n  flutter:\n    sdk: flutter\n")
	mustWriteFile(t, filepath.Join(app, "analysis_options.yaml"), "include: package:flutter_lints/flutter.yaml\n")
	mustWriteFile(t, filepath.Join(app, ".metadata"), "project_type: app\n")
	mustWriteFile(t, filepath.Join(app, "lib", "main.dart"), "void main() {}\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("detectRepoProfiles returned error: %v", err)
	}

	want := []repoProfile{
		{Language: langDart, Paths: []string{app}},
	}
	if !reflect.DeepEqual(profiles, want) {
		t.Fatalf("expected dart profile %#v, got %#v", want, profiles)
	}
}

func TestDetectRepoProfilesFindsDockerProfile(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "Dockerfile"), "FROM alpine\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("detectRepoProfiles returned error: %v", err)
	}

	want := []repoProfile{
		{Language: langDocker, Paths: []string{root}},
	}
	if !reflect.DeepEqual(profiles, want) {
		t.Fatalf("expected docker profile %#v, got %#v", want, profiles)
	}
}

func TestDetectRepoProfilesFindsDockerfileVariantProfile(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "docker", "Dockerfile.prod"), "FROM alpine\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("detectRepoProfiles returned error: %v", err)
	}

	want := []repoProfile{
		{Language: langDocker, Paths: []string{filepath.Join(root, "docker")}},
	}
	if !reflect.DeepEqual(profiles, want) {
		t.Fatalf("expected docker profile %#v, got %#v", want, profiles)
	}
}

func TestDetectRepoProfilesIgnoresNonFlutterDartPackage(t *testing.T) {
	root := resolvedTempDir(t)
	pkg := filepath.Join(root, "packages", "cli")
	mustWriteFile(t, filepath.Join(pkg, "pubspec.yaml"), "name: cli\n")
	mustWriteFile(t, filepath.Join(pkg, "lib", "main.dart"), "void main() {}\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("detectRepoProfiles returned error: %v", err)
	}
	if len(profiles) != 0 {
		t.Fatalf("expected non-flutter dart package to be ignored, got %#v", profiles)
	}
}

func TestDetectRepoProfilesSkipsTerraformCaches(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "infra", "terraform", ".terraform-version"), "1.8.5\n")
	mustWriteFile(t, filepath.Join(root, "infra", "terraform", "versions.tf"), "terraform {}\n")
	mustWriteFile(t, filepath.Join(root, "infra", "terraform", ".terraform", "modules", "cached", "main.tf"), "terraform {}\n")
	mustWriteFile(t, filepath.Join(root, "infra", "terraform", ".terragrunt-cache", "cached", "main.tf"), "terraform {}\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("detectRepoProfiles returned error: %v", err)
	}

	want := []repoProfile{
		{Language: langTerraform, Paths: []string{filepath.Join(root, "infra", "terraform")}},
	}
	if !reflect.DeepEqual(profiles, want) {
		t.Fatalf("expected cached terraform directories to be skipped; want %#v, got %#v", want, profiles)
	}
}

func TestDetectRepoProfilesSkipsDotPrefixedDirectories(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".codex", "hidden-app", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("detectRepoProfiles returned error: %v", err)
	}

	want := []repoProfile{
		{Language: langTypeScript, Paths: []string{filepath.Join(root, "apps", "frontend")}},
	}
	if !reflect.DeepEqual(profiles, want) {
		t.Fatalf("expected dot-prefixed directories to be skipped; want %#v, got %#v", want, profiles)
	}
}

func TestDetectLanguageSupportsAnsibleRequirementsYaml(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "requirements.yaml"), "---\n")

	got := detectLanguage(root)
	if got != langAnsible {
		t.Fatalf("expected ansible detection, got %q", got)
	}
}

func TestDetectLanguagePrefersAnsibleMarkers(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "ansible.cfg"), "[defaults]\n")
	mustWriteFile(t, filepath.Join(root, "playbook.yml"), "---\n")

	got := detectLanguage(root)
	if got != langAnsible {
		t.Fatalf("expected ansible detection, got %q", got)
	}
}

func TestDetectLanguageSupportsTerraformMarkers(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".terraform-version"), "1.8.5\n")
	mustWriteFile(t, filepath.Join(root, "versions.tf"), "terraform {}\n")

	got := detectLanguage(root)
	if got != langTerraform {
		t.Fatalf("expected terraform detection, got %q", got)
	}
}

func TestDetectLanguageSupportsTerraformRulesConfig(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.terraform.json"), `{"target":"cursor","agents":["linting"]}`)

	got := detectLanguage(root)
	if got != langTerraform {
		t.Fatalf("expected terraform detection from legacy config, got %q", got)
	}
}

func TestDetectLanguageSupportsDartFlutterMarkers(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "pubspec.yaml"), "name: mobile\ndependencies:\n  flutter:\n    sdk: flutter\n")
	mustWriteFile(t, filepath.Join(root, "analysis_options.yaml"), "include: package:flutter_lints/flutter.yaml\n")
	mustWriteFile(t, filepath.Join(root, ".metadata"), "project_type: app\n")

	got := detectLanguage(root)
	if got != langDart {
		t.Fatalf("expected dart detection, got %q", got)
	}
}

func TestDetectLanguageSupportsDartRulesConfig(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.dart.json"), `{"target":"codex","agents":["linting"]}`)

	got := detectLanguage(root)
	if got != langDart {
		t.Fatalf("expected dart detection from legacy config, got %q", got)
	}
}

func TestDetectLanguageSupportsDockerfile(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "Dockerfile"), "FROM alpine\n")

	got := detectLanguage(root)
	if got != langDocker {
		t.Fatalf("expected docker detection, got %q", got)
	}
}

func TestDetectLanguageSupportsDockerfileVariant(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "Dockerfile.dev"), "FROM alpine\n")

	got := detectLanguage(root)
	if got != langDocker {
		t.Fatalf("expected docker variant detection, got %q", got)
	}
}

func TestDetectLanguageSupportsDockerCompose(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "compose.yaml"), "services: {}\n")

	got := detectLanguage(root)
	if got != langDocker {
		t.Fatalf("expected docker compose detection, got %q", got)
	}
}

func TestDetectLanguageTreatsComposeAsAuxiliaryWhenLanguageMarkersExist(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), `{"scripts":{}}`)
	mustWriteFile(t, filepath.Join(root, "compose.yaml"), "services: {}\n")

	got := detectLanguage(root)
	if got != langTypeScript {
		t.Fatalf("expected typescript detection for package.json with auxiliary compose file, got %q", got)
	}
}

func TestDetectLanguageSupportsDockerRulesConfig(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.docker.json"), `{"target":"codex","agents":["linting"]}`)

	got := detectLanguage(root)
	if got != langDocker {
		t.Fatalf("expected docker detection from legacy config, got %q", got)
	}
}

func TestDetectLanguageWarnsForJavaScriptPackageWithoutTsconfig(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), `{
  "name": "novnc-desktop",
  "private": true,
  "scripts": {
    "test": "playwright test"
  },
  "devDependencies": {
    "@playwright/test": "^1.45.0"
  }
}`)

	stderr := captureStderr(t, func() {
		got := detectLanguage(root)
		if got != langTypeScript {
			t.Fatalf("expected typescript detection from package.json, got %q", got)
		}
	})

	if !strings.Contains(stderr, "JavaScript package.json-based component or app") {
		t.Fatalf("expected JavaScript conversion warning, got %q", stderr)
	}
}

func TestResolveMonorepoPlanWarnsForJavaScriptRootWithoutTypeScriptProfile(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), `{
  "name": "novnc-desktop",
  "private": true,
  "scripts": {
    "test": "playwright test"
  },
  "devDependencies": {
    "@playwright/test": "^1.45.0"
  }
}`)
	mustWriteFile(t, filepath.Join(root, "ansible.cfg"), "[defaults]\n")
	mustWriteFile(t, filepath.Join(root, "infra", "terraform", "versions.tf"), "terraform {}\n")
	mustWriteFile(t, filepath.Join(root, "infra", "terraform", ".terraform-version"), "1.8.5\n")

	stderr := captureStderr(t, func() {
		plan, err := resolveMonorepoPlan(root, []string{"install", "--target", "cursor", "--all"})
		if err != nil {
			t.Fatalf("resolveMonorepoPlan returned error: %v", err)
		}
		if plan == nil {
			t.Fatal("expected monorepo plan, got nil")
		}
	})

	if !strings.Contains(stderr, "JavaScript package.json-based component or app") {
		t.Fatalf("expected JavaScript conversion warning, got %q", stderr)
	}
}

func TestResolveBackendCommandAddsAnsibleLanguageFlag(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "ansible.cfg"), "[defaults]\n")
	mustWriteFile(t, filepath.Join(root, ".ballast", "bin", "ballast-go"), "")

	withWorkingDir(t, root, func() {
		resolved := resolveBackendCommand(langAnsible, toolsByLanguage[langAnsible], []string{"install", "--target", "cursor", "--all"}, nil)
		if resolved.Binary != filepath.Join(root, ".ballast", "bin", "ballast-go") {
			t.Fatalf("expected project-local ballast-go backend, got %#v", resolved)
		}
		got := strings.Join(resolved.Args, " ")
		if !strings.Contains(got, "install --language ansible --target cursor --all") {
			t.Fatalf("expected ansible language forwarding, got %q", got)
		}
	})
}

func TestResolveBackendCommandAddsTerraformLanguageFlag(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".terraform-version"), "1.8.5\n")
	mustWriteFile(t, filepath.Join(root, ".ballast", "bin", "ballast-go"), "")

	withWorkingDir(t, root, func() {
		resolved := resolveBackendCommand(langTerraform, toolsByLanguage[langTerraform], []string{"install", "--target", "cursor", "--all"}, nil)
		if resolved.Binary != filepath.Join(root, ".ballast", "bin", "ballast-go") {
			t.Fatalf("expected project-local ballast-go backend, got %#v", resolved)
		}
		got := strings.Join(resolved.Args, " ")
		if !strings.Contains(got, "install --language terraform --target cursor --all") {
			t.Fatalf("expected terraform language forwarding, got %q", got)
		}
	})
}

func TestResolveBackendCommandAddsDockerLanguageFlag(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "Dockerfile"), "FROM alpine\n")
	mustWriteFile(t, filepath.Join(root, ".ballast", "bin", "ballast-go"), "")

	withWorkingDir(t, root, func() {
		resolved := resolveBackendCommand(langDocker, toolsByLanguage[langDocker], []string{"install", "--target", "cursor", "--all"}, nil)
		if resolved.Binary != filepath.Join(root, ".ballast", "bin", "ballast-go") {
			t.Fatalf("expected project-local ballast-go backend, got %#v", resolved)
		}
		got := strings.Join(resolved.Args, " ")
		if !strings.Contains(got, "install --language docker --target cursor --all") {
			t.Fatalf("expected docker language forwarding, got %q", got)
		}
	})
}

func TestResolveMonorepoPlanUsesConfigAndSplitsCommonFromLanguageAgents(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "target": "cursor",
  "agents": ["local-dev", "linting", "testing"],
  "languages": ["typescript", "python", "go"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"],
    "go": ["tools/worker"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{"install"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}

	if len(plan.Invocations) != 4 {
		t.Fatalf("expected 4 backend invocations, got %d: %#v", len(plan.Invocations), plan.Invocations)
	}

	if plan.Invocations[0].Language != langTypeScript || plan.Invocations[0].Dir != root {
		t.Fatalf("expected common install at repo root via TypeScript backend, got %#v", plan.Invocations[0])
	}
	if got := strings.Join(plan.Invocations[0].Args, " "); !strings.Contains(got, "--agent local-dev") {
		t.Fatalf("expected common agent selection, got %q", got)
	}

	wantDirs := []string{
		root,
		root,
		root,
	}
	for i, wantDir := range wantDirs {
		if plan.Invocations[i+1].Dir != wantDir {
			t.Fatalf("expected plan[%d] dir %q, got %#v", i+1, wantDir, plan.Invocations[i+1])
		}
		if got := strings.Join(plan.Invocations[i+1].Args, " "); strings.Contains(got, "local-dev") {
			t.Fatalf("expected language-only agent selection for %q, got %q", wantDir, got)
		}
		if got := strings.Join(plan.Invocations[i+1].Args, " "); !strings.Contains(got, "--agent linting,testing") {
			t.Fatalf("expected language agent selection for %q, got %q", wantDir, got)
		}
		if plan.Invocations[i+1].Env["BALLAST_RULE_SUBDIR"] == "" {
			t.Fatalf("expected monorepo rule subdir env for invocation %#v", plan.Invocations[i+1])
		}
	}
}

func TestResolveMonorepoPlanInvokesOncePerLanguage(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend-a", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "apps", "frontend-b", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")

	plan, err := resolveMonorepoPlan(root, []string{"install", "--target", "cursor", "--all"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	if len(plan.Invocations) != 3 {
		t.Fatalf("expected 3 invocations (common + typescript + python), got %d: %#v", len(plan.Invocations), plan.Invocations)
	}
}

func TestResolveMonorepoPlanAllIncludesExpectedCommonAgents(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")

	plan, err := resolveMonorepoPlan(root, []string{"install", "--target", "cursor", "--all"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	if len(plan.Invocations) == 0 {
		t.Fatal("expected at least one backend invocation")
	}
	got := strings.Join(plan.Invocations[0].Args, " ")
	if !strings.Contains(got, "--agent local-dev,docs,cicd,observability,publishing,git-hooks") {
		t.Fatalf("expected common invocation to include normalized common agents, got %q", got)
	}

	for _, expectedAgent := range []string{"docs", "publishing"} {
		if !slices.Contains(plan.Config.Agents, expectedAgent) {
			t.Fatalf("expected saved config agents to include %s, got %#v", expectedAgent, plan.Config.Agents)
		}
	}
}

func TestParseInstallSelectionIncludesSkills(t *testing.T) {
	agents, allAgents, skills, allSkills := parseInstallSelection([]string{
		"install",
		"--agent", "linting,testing",
		"--skill=owasp-security-scan",
		"--all-skills",
	})

	if allAgents {
		t.Fatal("expected --all to be false")
	}
	if !reflect.DeepEqual(agents, []string{"linting", "testing"}) {
		t.Fatalf("expected parsed agents, got %#v", agents)
	}
	if !reflect.DeepEqual(skills, []string{"owasp-security-scan"}) {
		t.Fatalf("expected parsed skills, got %#v", skills)
	}
	if !allSkills {
		t.Fatal("expected --all-skills to be true")
	}
}

func TestWithSkillSelectionReplacesExistingFlags(t *testing.T) {
	args := withSkillSelection(
		[]string{"install", "--target", "claude", "--skill", "old-skill", "--all-skills"},
		[]string{"owasp-security-scan"},
	)

	got := strings.Join(args, " ")
	if strings.Contains(got, "old-skill") {
		t.Fatalf("expected old skill selection to be removed, got %q", got)
	}
	if strings.Contains(got, "--all-skills") {
		t.Fatalf("expected --all-skills to be removed, got %q", got)
	}
	if !strings.Contains(got, "--skill owasp-security-scan") {
		t.Fatalf("expected normalized skill selection, got %q", got)
	}
}

func TestMergeManagedSupportSectionsUsesSingleFinalNewline(t *testing.T) {
	existing := "# CLAUDE.md\n\n## Installed skills\n\nCreated by Ballast. Do not edit this section.\n\n- old\n"
	canonical := "# CLAUDE.md\n\n## Installed skills\n\nCreated by Ballast. Do not edit this section.\n\n- new\n"

	merged := mergeManagedSupportSections(existing, canonical, false)

	if !strings.HasSuffix(merged, "\n") {
		t.Fatalf("expected merged content to end with a newline, got %q", merged)
	}
	if strings.HasSuffix(merged, "\n\n") {
		t.Fatalf("expected merged content not to end with a blank line, got %q", merged)
	}
	if !strings.Contains(merged, "- new\n") {
		t.Fatalf("expected canonical skill section, got %q", merged)
	}
}

func TestResolveMonorepoPlanSupportsSkillOnlyConfig(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "target": "claude",
  "skills": ["owasp-security-scan"],
  "languages": ["typescript", "python"],
	  "paths": {
	    "typescript": ["apps/frontend"],
	    "python": ["services/api"]
	  },
	  "tools": {
	    "typescript": ["pnpm", "corepack"],
	    "python": ["uv", "pyenv"]
	  }
	}`)

	plan, err := resolveMonorepoPlan(root, []string{"install"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	if len(plan.Invocations) != 1 {
		t.Fatalf("expected a single common invocation for skill-only installs, got %#v", plan.Invocations)
	}
	got := strings.Join(plan.Invocations[0].Args, " ")
	if !strings.Contains(got, "--skill owasp-security-scan") {
		t.Fatalf("expected skill selection in common invocation, got %q", got)
	}
	if strings.Contains(got, "--agent") {
		t.Fatalf("expected no agent flags in skill-only invocation, got %q", got)
	}
	if !reflect.DeepEqual(plan.Config.Skills, []string{"owasp-security-scan", "ballast-audit"}) {
		t.Fatalf("expected saved config skills, got %#v", plan.Config.Skills)
	}
}

func TestResolveMonorepoPlanSkillOnlyInstallPreservesConfigAgents(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "target": "claude",
  "agents": ["local-dev", "linting"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{
		"install",
		"--target", "codex",
		"--skill", "owasp-security-scan",
	})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	if len(plan.Invocations) != 3 {
		t.Fatalf("expected common and per-language invocations, got %#v", plan.Invocations)
	}
	commonArgs := strings.Join(plan.Invocations[0].Args, " ")
	if !strings.Contains(commonArgs, "--agent local-dev") || !strings.Contains(commonArgs, "--skill owasp-security-scan") {
		t.Fatalf("expected common invocation to keep configured common agents and requested skill, got %q", commonArgs)
	}
	languageArgs := []string{
		strings.Join(plan.Invocations[1].Args, " "),
		strings.Join(plan.Invocations[2].Args, " "),
	}
	for _, got := range languageArgs {
		if !strings.Contains(got, "--agent linting") {
			t.Fatalf("expected language invocation to keep configured language agents, got %q", got)
		}
		if strings.Contains(got, "--skill") {
			t.Fatalf("expected language invocation to omit skill flags, got %q", got)
		}
	}
	if !reflect.DeepEqual(plan.Config.Agents, []string{"local-dev", "linting", "sdlc-tools"}) {
		t.Fatalf("expected saved config to preserve existing agents, got %#v", plan.Config.Agents)
	}
	if !reflect.DeepEqual(plan.Config.Skills, []string{"owasp-security-scan", "ballast-audit"}) {
		t.Fatalf("expected saved config skills, got %#v", plan.Config.Skills)
	}
}

func TestResolveMonorepoPlanAgentOnlyInstallPreservesConfigSkills(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "target": "claude",
  "skills": ["owasp-security-scan"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{
		"install",
		"--target", "codex",
		"--agent", "local-dev",
	})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	got := strings.Join(plan.Invocations[0].Args, " ")
	if strings.Contains(got, "owasp-security-scan") {
		t.Fatalf("expected configured skills not to be inherited, got %q", got)
	}
	if !strings.Contains(got, "--skill ballast-audit") {
		t.Fatalf("expected default-install skill in agent-only invocation, got %q", got)
	}
	if !strings.Contains(got, "--agent local-dev") {
		t.Fatalf("expected explicit agent selection, got %q", got)
	}
	if !reflect.DeepEqual(plan.Config.Skills, []string{"owasp-security-scan", "ballast-audit"}) {
		t.Fatalf("expected saved config to preserve existing skills and add the default, got %#v", plan.Config.Skills)
	}
}

func TestDefaultSkillIDsIncludesBallastAudit(t *testing.T) {
	got := defaultSkillIDs()
	if !slices.Contains(got, "ballast-audit") {
		t.Fatalf("expected ballast-audit to be default-installed, got %#v", got)
	}
	for _, id := range got {
		if !isValidSkill(id) {
			t.Fatalf("default skill %q is not a supported skill", id)
		}
	}
}

func TestResolveMonorepoPlanInstallsDefaultSkillWhenNoneSelected(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude"],
  "agents": ["local-dev"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{"install"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	got := strings.Join(plan.Invocations[0].Args, " ")
	if !strings.Contains(got, "--skill ballast-audit") {
		t.Fatalf("expected default skill in invocation with no skill selection, got %q", got)
	}
	if !reflect.DeepEqual(plan.Config.Skills, []string{"ballast-audit"}) {
		t.Fatalf("expected default skill persisted to config, got %#v", plan.Config.Skills)
	}
}

func TestResolveMonorepoPlanCleanupOnlyDoesNotAddDefaultSkill(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["codex"],
  "agents": ["local-dev"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{"install", "--remove-target", "codex", "--yes"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	if len(plan.Config.Skills) != 0 {
		t.Fatalf("expected cleanup-only plan to leave skills untouched, got %#v", plan.Config.Skills)
	}
}

func TestResolveMonorepoPlanSkillOnlyInstallRejectsInvalidPersistedAgents(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "target": "claude",
  "agents": ["not-an-agent"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{
		"install",
		"--target", "codex",
		"--skill", "owasp-security-scan",
	})
	if err == nil {
		t.Fatalf("expected unsupported agent error, got plan %#v", plan)
	}
	if !strings.Contains(err.Error(), "unsupported agent selection") {
		t.Fatalf("expected unsupported agent error, got %v", err)
	}
}

func TestResolveMonorepoPlanAgentOnlyInstallRejectsInvalidPersistedSkills(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "target": "claude",
  "skills": ["not-a-skill"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{
		"install",
		"--target", "codex",
		"--agent", "local-dev",
	})
	if err == nil {
		t.Fatalf("expected unsupported skill error, got plan %#v", plan)
	}
	if !strings.Contains(err.Error(), "unsupported skill selection") {
		t.Fatalf("expected unsupported skill error, got %v", err)
	}
}

func TestResolveMonorepoPlanSkillOnlyInstallRetainsConfiguredAgents(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude", "codex"],
  "agents": ["local-dev", "linting"],
  "skills": ["owasp-security-scan"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{
		"install",
		"--target", "claude,codex",
		"--skill", "github-health-check",
		"--patch",
		"--yes",
	})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	if len(plan.Invocations) == 0 {
		t.Fatal("expected backend invocations")
	}
	combinedArgs := make([]string, 0, len(plan.Invocations))
	for _, invocation := range plan.Invocations {
		combinedArgs = append(combinedArgs, strings.Join(invocation.Args, " "))
	}
	joined := strings.Join(combinedArgs, "\n")
	if !strings.Contains(joined, "--agent local-dev") || !strings.Contains(joined, "--agent linting") {
		t.Fatalf("expected configured agents in skill-only invocations, got %q", joined)
	}
	if !strings.Contains(joined, "--skill github-health-check") {
		t.Fatalf("expected requested skill in invocation, got %q", joined)
	}
}

func TestResolveMonorepoPlanRemoveLastTargetCleanupOnly(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["codex"],
  "agents": ["local-dev", "linting"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{"install", "--remove-target", "codex", "--yes"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	if len(plan.Invocations) != 0 {
		t.Fatalf("expected cleanup-only plan with no backend invocations, got %#v", plan.Invocations)
	}
	if len(plan.Config.Targets) != 0 {
		t.Fatalf("expected saved config targets to be empty after removing last target, got %#v", plan.Config.Targets)
	}
	if !reflect.DeepEqual(plan.Removed, []string{"codex"}) {
		t.Fatalf("expected removed codex target, got %#v", plan.Removed)
	}
}

func TestResolveMonorepoPlanRemoveLanguageCleanupOnly(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["codex"],
  "agents": ["local-dev", "linting"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{"install", "--remove-language", "python", "--yes"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	if len(plan.Invocations) != 0 {
		t.Fatalf("expected cleanup-only plan with no backend invocations, got %#v", plan.Invocations)
	}
	if !reflect.DeepEqual(plan.Config.Languages, []string{"typescript"}) {
		t.Fatalf("expected python to be removed from languages, got %#v", plan.Config.Languages)
	}
	if _, ok := plan.Config.Paths["python"]; ok {
		t.Fatalf("expected python paths to be removed, got %#v", plan.Config.Paths)
	}
	if got := plan.Config.Paths["typescript"]; !reflect.DeepEqual(got, []string{"apps/frontend"}) {
		t.Fatalf("expected typescript path to remain, got %#v", plan.Config.Paths)
	}
	if _, ok := plan.Config.Tools["python"]; ok {
		t.Fatalf("expected python tools to be removed, got %#v", plan.Config.Tools)
	}
	if got := plan.Config.Tools["typescript"]; !reflect.DeepEqual(got, []string{"pnpm", "corepack"}) {
		t.Fatalf("expected typescript tools to remain, got %#v", plan.Config.Tools)
	}
	// Removal-only runs write no rules, so they must not adopt the implicit
	// sdlc-tools agent: the manifest would then reference a rule file that was
	// never installed.
	if !reflect.DeepEqual(plan.Common, []string{"local-dev"}) {
		t.Fatalf("expected cleanup-only plan to keep the saved common rule selection only, got %#v", plan.Common)
	}
	if slices.Contains(plan.Config.Agents, "sdlc-tools") {
		t.Fatalf("expected cleanup-only plan not to add sdlc-tools to saved agents, got %#v", plan.Config.Agents)
	}
	if !reflect.DeepEqual(plan.Language, []string{"linting"}) {
		t.Fatalf("expected cleanup-only plan to keep language rule selection, got %#v", plan.Language)
	}
}

func TestLanguageCleanupUsesOnlySavedProfiles(t *testing.T) {
	for _, tc := range []struct {
		name    string
		removed string
		paths   string
		want    []string
	}{
		{"new Go profile is not adopted", "typescript", `{"typescript":["."]}`, nil},
		{"unrelated removal preserves empty path", "python", `{"typescript":[]}`, []string{"typescript"}},
		{"unrelated removal preserves mismatched path", "python", `{"typescript":["missing"]}`, []string{"typescript"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := resolvedTempDir(t)
			mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), fmt.Sprintf(`{"targets":["codex"],"agents":["linting"],"languages":["typescript"],"paths":%s,"tools":{"typescript":["pnpm"]}}`, tc.paths))
			mustWriteFile(t, filepath.Join(root, "package.json"), `{"main":"index.js"}`)
			mustWriteFile(t, filepath.Join(root, "go.mod"), "module example.com/app\n\ngo 1.24\n")
			before, err := loadMonorepoConfig(root)
			if err != nil || before == nil {
				t.Fatalf("load fixture: %v", err)
			}
			plan, err := resolveMonorepoPlan(root, []string{"install", "--remove-language", tc.removed, "--yes"})
			if err != nil || plan == nil {
				t.Fatalf("expected cleanup plan, got %v, %v", plan, err)
			}
			if len(plan.Invocations) != 0 || !slices.Equal(plan.Config.Languages, tc.want) {
				t.Fatalf("unexpected cleanup plan: %#v", plan)
			}
			if tc.removed != "typescript" && (!reflect.DeepEqual(plan.Config.Paths, before.Paths) || !reflect.DeepEqual(plan.Config.Tools, before.Tools)) {
				t.Fatalf("unrelated removal changed saved paths or tools: %#v", plan.Config)
			}
			if _, ok := plan.Config.Paths["go"]; ok {
				t.Fatal("cleanup adopted an uninstalled Go profile")
			}
		})
	}
}

func TestResolveMonorepoPlanRemoveLanguageWithTargetRunsInstallPath(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude"],
  "agents": ["linting"],
  "skills": [],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(
		root,
		[]string{"install", "--target", "codex", "--remove-language", "python", "--yes"},
	)
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	if len(plan.Invocations) == 0 {
		t.Fatalf("expected non-cleanup install plan with backend invocations, got %#v", plan.Invocations)
	}
	if !slices.Contains(plan.Config.Targets, "codex") {
		t.Fatalf("expected saved config targets to include codex, got %#v", plan.Config.Targets)
	}
	if slices.Contains(plan.Config.Languages, "python") {
		t.Fatalf("expected python removed from languages, got %#v", plan.Config.Languages)
	}
	if _, ok := plan.Config.Paths["python"]; ok {
		t.Fatalf("expected python removed from paths, got %#v", plan.Config.Paths)
	}
}

func TestParseRemoveLanguageValues(t *testing.T) {
	values := parseRemoveLanguageValues([]string{
		"install",
		"--remove-language=python",
	})
	if !reflect.DeepEqual(values, []string{"python"}) {
		t.Fatalf("expected remove-language values, got %#v", values)
	}
}

func TestParseRemoveLanguageValuesNormalizesCase(t *testing.T) {
	values := parseRemoveLanguageValues([]string{
		"install",
		"--remove-language=Python,GO",
		"--remove-language",
		"TypeScript",
	})
	if !reflect.DeepEqual(values, []string{"python", "go", "typescript"}) {
		t.Fatalf("expected normalized remove-language values, got %#v", values)
	}
}

func TestResolveMonorepoPlanRejectsInvalidRemoveLanguage(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["codex"],
  "agents": ["linting"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{"install", "--remove-language", "ruby", "--yes"})
	if err == nil {
		t.Fatalf("expected invalid remove-language error, got plan %#v", plan)
	}
	if !strings.Contains(err.Error(), "invalid --remove-language: ruby") {
		t.Fatalf("expected invalid remove-language error, got %v", err)
	}
}

func TestResolveMonorepoPlanRejectsInvalidConfiguredTargets(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["cursor", "bogus"],
  "agents": ["local-dev", "linting"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{"install"})
	if err == nil {
		t.Fatalf("expected invalid target error, got plan %#v", plan)
	}
	if !strings.Contains(err.Error(), "unsupported target selection") {
		t.Fatalf("expected unsupported target error, got %v", err)
	}
}

func TestResolveMonorepoPlanIgnoresStaleRulesrcProfiles(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, "tools", "worker", "go.mod"), "module example.com/worker\n\ngo 1.24\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "target": "cursor",
  "agents": ["local-dev", "cicd", "observability", "linting", "logging", "testing"],
  "languages": ["typescript"],
  "paths": {
    "typescript": ["."]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{"install", "--target", "cursor", "--all"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected monorepo plan, got nil")
	}
	if len(plan.Invocations) != 4 {
		t.Fatalf("expected 4 invocations (common + typescript + python + go), got %d: %#v", len(plan.Invocations), plan.Invocations)
	}

	langs := []language{
		plan.Invocations[1].Language,
		plan.Invocations[2].Language,
		plan.Invocations[3].Language,
	}
	if !reflect.DeepEqual(langs, []language{langTypeScript, langPython, langGo}) {
		t.Fatalf("expected language invocations for detected repo profiles, got %#v", langs)
	}
	if !strings.Contains(strings.Join(plan.Config.Languages, ","), "python") || !strings.Contains(strings.Join(plan.Config.Languages, ","), "go") {
		t.Fatalf("expected saved config to include detected languages, got %#v", plan.Config)
	}
}

func TestRunMonorepoInstallExecutesEachBackendAtRepoRoot(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, "tools", "worker", "go.mod"), "module example.com/worker\n\ngo 1.24\n")

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	var invocations []backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocations = append(invocations, backendInvocation{
			Binary: binary,
			Args:   append([]string(nil), args...),
			Dir:    dir,
			Env:    env,
		})
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--target", "cursor", "--all", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(invocations) != 4 {
		t.Fatalf("expected 4 invocations, got %d: %#v", len(invocations), invocations)
	}

	if invocations[0].Dir != root {
		t.Fatalf("expected root common install, got %#v", invocations[0])
	}
	if got := strings.Join(invocations[0].Args, " "); !strings.Contains(got, "--agent local-dev,docs,cicd,observability,publishing,git-hooks") {
		t.Fatalf("expected common agents in first invocation, got %q", got)
	}

	for _, invocation := range invocations[1:] {
		if invocation.Dir != root {
			t.Fatalf("unexpected invocation dir: %#v", invocation)
		}
		got := strings.Join(invocation.Args, " ")
		if !strings.Contains(got, "--agent linting,logging,testing") {
			t.Fatalf("expected language agents for scoped install, got %q", got)
		}
		if invocation.Env["BALLAST_DISABLE_SUPPORT_FILES"] != "1" {
			t.Fatalf("expected support files to be disabled for monorepo backend invocation: %#v", invocation)
		}
		if invocation.Env["BALLAST_RULE_SUBDIR"] == "" {
			t.Fatalf("expected language subdir env on monorepo invocation: %#v", invocation)
		}
	}

	config, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		t.Fatalf("read saved monorepo config: %v", err)
	}
	configText := string(config)
	if strings.Contains(configText, root) {
		t.Fatalf("expected saved monorepo config to use relative paths, got %q", configText)
	}
	if !strings.Contains(configText, `"apps/frontend"`) {
		t.Fatalf("expected saved monorepo config to include relative TypeScript path, got %q", configText)
	}
}

func TestRunMonorepoInstallMergesRequestedTargetsIntoSavedConfig(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["cursor"],
  "agents": ["local-dev", "linting"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--target", "codex", "--all", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	content, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	text := string(content)
	if !strings.Contains(text, `"cursor"`) || !strings.Contains(text, `"codex"`) {
		t.Fatalf("expected saved targets to retain existing entries and add codex, got %q", text)
	}
}

func TestRunMonorepoInstallPrefersRepoLocalBackends(t *testing.T) {
	sourceRoot := resolvedTempDir(t)
	projectRoot := resolvedTempDir(t)
	makeGitBoundary(t, projectRoot)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "dist", "cli.js"), "console.log('ts')")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), "{\"name\":\"ballast-typescript\"}")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "ballast", "__main__.py"), "print('py')")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "ballast-go"), "#!/bin/sh\n")
	mustWriteFile(t, filepath.Join(projectRoot, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(projectRoot, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(projectRoot, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(projectRoot, "tools", "worker", "go.mod"), "module example.com/worker\n\ngo 1.24\n")

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		osExecutableFunc = originalExecutable
	})

	osExecutableFunc = func() (string, error) {
		return filepath.Join(sourceRoot, "cli", "ballast", "ballast"), nil
	}
	ensureInstalledFunc = func(tool toolConfig) error { return nil }

	var invocations []backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocations = append(invocations, backendInvocation{
			Binary: binary,
			Args:   append([]string(nil), args...),
			Dir:    dir,
			Env:    env,
		})
		return 0, nil
	}

	withWorkingDir(t, filepath.Join(projectRoot, "apps", "frontend"), func() {
		exitCode := run([]string{"install", "--target", "claude", "--all", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(invocations) != 4 {
		t.Fatalf("expected 4 invocations, got %d: %#v", len(invocations), invocations)
	}

	if invocations[0].Binary != "node" {
		t.Fatalf("expected TypeScript backend to use node local entrypoint, got %#v", invocations[0])
	}
	if len(invocations[0].Args) < 2 || invocations[0].Args[0] != filepath.Join(sourceRoot, "packages", "ballast-typescript", "dist", "cli.js") {
		t.Fatalf("expected local TypeScript CLI path, got %#v", invocations[0])
	}
	if invocations[0].Env["BALLAST_REPO_ROOT"] != sourceRoot {
		t.Fatalf("expected BALLAST_REPO_ROOT on local TypeScript invocation, got %#v", invocations[0])
	}

	if invocations[1].Binary != "node" {
		t.Fatalf("expected language TypeScript backend to use node local entrypoint, got %#v", invocations[1])
	}
	if invocations[2].Binary != "python3" {
		t.Fatalf("expected Python backend to use python3 local module entrypoint, got %#v", invocations[2])
	}
	if got := strings.Join(invocations[2].Args, " "); got != "-m ballast install --yes --target claude --agent linting,logging,testing" {
		t.Fatalf("unexpected Python invocation args: %q", got)
	}
	if invocations[2].Env["BALLAST_REPO_ROOT"] != sourceRoot {
		t.Fatalf("expected BALLAST_REPO_ROOT on local Python invocation, got %#v", invocations[2])
	}
	if invocations[2].Env["PYTHONPATH"] != filepath.Join(sourceRoot, "packages", "ballast-python") {
		t.Fatalf("expected PYTHONPATH for local Python invocation, got %#v", invocations[2])
	}

	if invocations[3].Binary != filepath.Join(sourceRoot, "packages", "ballast-go", "ballast-go") {
		t.Fatalf("expected Go backend to use local binary, got %#v", invocations[3])
	}
	if invocations[3].Env["BALLAST_REPO_ROOT"] != sourceRoot {
		t.Fatalf("expected BALLAST_REPO_ROOT on local Go invocation, got %#v", invocations[3])
	}
}

func TestRunMonorepoInstallSupportsEnvProvidedSourceRoot(t *testing.T) {
	sourceRoot := resolvedTempDir(t)
	projectRoot := resolvedTempDir(t)
	makeGitBoundary(t, projectRoot)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "dist", "cli.js"), "console.log('ts')")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), "{\"name\":\"ballast-typescript\"}")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "ballast", "__main__.py"), "print('py')")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "ballast-go"), "#!/bin/sh\n")
	mustWriteFile(t, filepath.Join(projectRoot, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(projectRoot, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(projectRoot, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalExecutable := osExecutableFunc
	originalEnv := os.Getenv("BALLAST_REPO_ROOT")
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		osExecutableFunc = originalExecutable
		_ = os.Setenv("BALLAST_REPO_ROOT", originalEnv)
	})

	if err := os.Setenv("BALLAST_REPO_ROOT", sourceRoot); err != nil {
		t.Fatalf("set BALLAST_REPO_ROOT: %v", err)
	}
	osExecutableFunc = func() (string, error) {
		return filepath.Join(resolvedTempDir(t), "bin", "ballast"), nil
	}
	ensureInstalledFunc = func(tool toolConfig) error { return nil }

	var invocations []backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocations = append(invocations, backendInvocation{
			Binary: binary,
			Args:   append([]string(nil), args...),
			Dir:    dir,
			Env:    env,
		})
		return 0, nil
	}

	withWorkingDir(t, filepath.Join(projectRoot, "apps", "frontend"), func() {
		exitCode := run([]string{"install", "--target", "claude", "--all", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(invocations) == 0 {
		t.Fatal("expected backend invocations")
	}
	if invocations[0].Env["BALLAST_REPO_ROOT"] != sourceRoot {
		t.Fatalf("expected BALLAST_REPO_ROOT from environment to flow to local backends, got %#v", invocations[0])
	}
	if invocations[0].Binary != "node" {
		t.Fatalf("expected TypeScript backend to use local source via env override, got %#v", invocations[0])
	}
}

func TestRunMonorepoInstallPrefersSiblingBackendsNextToWrapper(t *testing.T) {
	sourceRoot := resolvedTempDir(t)
	projectRoot := resolvedTempDir(t)
	makeGitBoundary(t, projectRoot)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "dist", "cli.js"), "console.log('ts')")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), "{\"name\":\"ballast-typescript\"}")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "ballast", "__main__.py"), "print('py')")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "ballast-go"), "#!/bin/sh\n")
	mustWriteFile(t, filepath.Join(sourceRoot, ".ci", "bin", "ballast-typescript"), "#!/bin/sh\n")
	mustWriteFile(t, filepath.Join(sourceRoot, ".ci", "bin", "ballast-python"), "#!/bin/sh\n")
	mustWriteFile(t, filepath.Join(sourceRoot, ".ci", "bin", "ballast-go"), "#!/bin/sh\n")
	mustWriteFile(t, filepath.Join(projectRoot, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(projectRoot, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(projectRoot, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(projectRoot, "tools", "worker", "go.mod"), "module example.com/worker\n\ngo 1.24\n")

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		osExecutableFunc = originalExecutable
	})

	osExecutableFunc = func() (string, error) {
		return filepath.Join(sourceRoot, ".ci", "bin", "ballast"), nil
	}
	ensureInstalledFunc = func(tool toolConfig) error { return nil }

	var invocations []backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocations = append(invocations, backendInvocation{
			Binary: binary,
			Args:   append([]string(nil), args...),
			Dir:    dir,
			Env:    env,
		})
		return 0, nil
	}

	withWorkingDir(t, filepath.Join(projectRoot, "apps", "frontend"), func() {
		exitCode := run([]string{"install", "--target", "cursor", "--all", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(invocations) != 4 {
		t.Fatalf("expected 4 invocations, got %d: %#v", len(invocations), invocations)
	}
	if invocations[0].Binary != filepath.Join(sourceRoot, ".ci", "bin", "ballast-typescript") {
		t.Fatalf("expected sibling TypeScript backend binary, got %#v", invocations[0])
	}
	if invocations[2].Binary != filepath.Join(sourceRoot, ".ci", "bin", "ballast-python") {
		t.Fatalf("expected sibling Python backend binary, got %#v", invocations[2])
	}
	if invocations[3].Binary != filepath.Join(sourceRoot, ".ci", "bin", "ballast-go") {
		t.Fatalf("expected sibling Go backend binary, got %#v", invocations[3])
	}
}

func TestRunSingleLanguageInstallChecksPinnedProjectBackendVersion(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "tsconfig.json"), "{}")
	// A pinned project-local backend already exists. It may be older than the
	// wrapper, so its version must still be verified before it is used.
	backend := filepath.Join(root, ".ballast", "tools", "typescript", "node_modules", ".bin", "ballast-typescript")
	mustWriteFile(t, backend, "#!/bin/sh\necho 5.0.0\n")
	if err := os.Chmod(backend, 0o755); err != nil {
		t.Fatalf("chmod backend: %v", err)
	}

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureCalled := 0
	ensureInstalledFunc = func(tool toolConfig) error {
		ensureCalled++
		return nil
	}
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		if exitCode := run([]string{"install", "--target", "codex", "--all", "--yes"}); exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if ensureCalled == 0 {
		t.Fatal("expected ensureInstalled to run for a pinned project-local backend")
	}
}

func TestRunSingleLanguageInstallPrefersLocalBackendWithoutNilEnvPanic(t *testing.T) {
	sourceRoot := resolvedTempDir(t)
	projectRoot := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "dist", "cli.js"), "console.log('ts')")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), "{\"name\":\"ballast-typescript\"}")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n")
	mustWriteFile(t, filepath.Join(projectRoot, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(projectRoot, "tsconfig.json"), "{}")

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		osExecutableFunc = originalExecutable
	})

	osExecutableFunc = func() (string, error) {
		return filepath.Join(sourceRoot, "cli", "ballast", "ballast"), nil
	}

	ensureCalled := false
	ensureInstalledFunc = func(tool toolConfig) error {
		ensureCalled = true
		return nil
	}

	var invocation backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocation = backendInvocation{
			Binary: binary,
			Args:   append([]string(nil), args...),
			Dir:    dir,
			Env:    env,
		}
		return 0, nil
	}

	withWorkingDir(t, projectRoot, func() {
		exitCode := run([]string{"install", "--target", "codex", "--all", "--patch"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if ensureCalled {
		t.Fatal("expected local backend resolution to skip ensureInstalled")
	}
	if invocation.Binary != "node" {
		t.Fatalf("expected local TypeScript backend to run via node, got %#v", invocation)
	}
	if invocation.Env["BALLAST_REPO_ROOT"] != sourceRoot {
		t.Fatalf("expected BALLAST_REPO_ROOT in local invocation env, got %#v", invocation)
	}
}

func TestRunSingleLanguageInstallReinstallsBackendWhenVersionMismatches(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "tsconfig.json"), "{}")

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
		runCommandFunc = originalRun
		version = originalVersion
	})

	version = "5.0.0"

	var installCommands [][]string
	runCommandFunc = func(name string, args []string) error {
		installCommands = append(installCommands, append([]string{name}, args...))
		localBinary := filepath.Join(root, ".ballast", "tools", "typescript", "node_modules", ".bin", "ballast-typescript")
		mustWriteFile(t, localBinary, "#!/usr/bin/env bash\necho 5.0.0\n")
		if err := os.Chmod(localBinary, 0o755); err != nil {
			t.Fatalf("chmod %s: %v", localBinary, err)
		}
		return nil
	}

	var invocation backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocation = backendInvocation{
			Binary: binary,
			Args:   append([]string(nil), args...),
			Dir:    dir,
			Env:    env,
		}
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--target", "cursor", "--all", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(installCommands) != 1 {
		t.Fatalf("expected exactly one reinstall command, got %d", len(installCommands))
	}
	if got := strings.Join(installCommands[0], " "); got != "npm install --prefix "+filepath.Join(root, ".ballast", "tools", "typescript")+" @everydaydevopsio/ballast@5.0.0" {
		t.Fatalf("unexpected reinstall command: %q", got)
	}
	if invocation.Binary != filepath.Join(root, ".ballast", "tools", "typescript", "node_modules", ".bin", "ballast-typescript") {
		t.Fatalf("expected installed TypeScript backend to be executed, got %#v", invocation)
	}
}

func TestEnsureInstalledUsesPinnedVersionWhenBackendVersionDiffers(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})

	version = "5.0.0"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "go.mod"), "module example.com/test\n\ngo 1.24\n")
	localBinary := filepath.Join(root, ".ballast", "bin", "ballast-go")
	mustWriteFile(t, localBinary, "#!/usr/bin/env bash\necho 4.1.7\n")
	if err := os.Chmod(localBinary, 0o755); err != nil {
		t.Fatalf("chmod %s: %v", localBinary, err)
	}
	withWorkingDir(t, root, func() {
		err := ensureInstalled(toolConfig{
			binary: "ballast-go",
			installCommand: func(version string, projectRoot string) ([]string, error) {
				return []string{"go", "install", "example.com/ballast-go@" + version, projectRoot}, nil
			},
		})
		if err != nil {
			t.Fatalf("ensureInstalled returned error: %v", err)
		}
	})

	if len(commands) != 1 {
		t.Fatalf("expected one reinstall command, got %d", len(commands))
	}
	if got := strings.Join(commands[0], " "); got != "go install example.com/ballast-go@5.0.0 "+root {
		t.Fatalf("unexpected install command: %q", got)
	}
}

func TestEnsureInstalledSkipsVersionCheckForDevWrapperBuilds(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})

	version = "dev"

	runCommandFunc = func(name string, args []string) error {
		t.Fatalf("expected dev builds to skip backend reinstalls, got %s %s", name, strings.Join(args, " "))
		return nil
	}

	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "go.mod"), "module example.com/test\n\ngo 1.24\n")
	localBinary := filepath.Join(root, ".ballast", "bin", "ballast-go")
	mustWriteFile(t, localBinary, "#!/usr/bin/env bash\necho 4.1.7\n")
	if err := os.Chmod(localBinary, 0o755); err != nil {
		t.Fatalf("chmod %s: %v", localBinary, err)
	}
	withWorkingDir(t, root, func() {
		err := ensureInstalled(toolConfig{
			binary: "ballast-go",
			installCommand: func(version string, projectRoot string) ([]string, error) {
				return []string{"go", "install", "example.com/ballast-go@" + version, projectRoot}, nil
			},
		})
		if err != nil {
			t.Fatalf("ensureInstalled returned error: %v", err)
		}
	})
}

func TestResolveMonorepoPlanRejectsEscapingPathsFromConfig(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "target": "cursor",
  "agents": ["linting"],
  "languages": ["python", "go"],
  "paths": {
    "python": ["../escape"],
    "go": ["tools/worker"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{"install"})
	if err == nil {
		t.Fatalf("expected path validation error, got plan %#v", plan)
	}
	if !strings.Contains(err.Error(), "escapes repository root") {
		t.Fatalf("expected escape error, got %v", err)
	}
}

func TestResolveMonorepoPlanRejectsUnsupportedAgents(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "target": "cursor",
  "agents": ["not-an-agent"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	plan, err := resolveMonorepoPlan(root, []string{"install"})
	if err == nil {
		t.Fatalf("expected unsupported agent error, got plan %#v", plan)
	}
	if !strings.Contains(err.Error(), "unsupported agent selection") {
		t.Fatalf("expected unsupported agent error, got %v", err)
	}
}

func TestRunMonorepoInstallDoesNotPersistConfigOnFailure(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "package.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	callCount := 0
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		callCount++
		if callCount == 2 {
			return 1, nil
		}
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--target", "cursor", "--all", "--yes"})
		if exitCode == 0 {
			t.Fatal("expected failing monorepo install")
		}
	})

	if _, err := os.Stat(filepath.Join(root, ".rulesrc.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no persisted monorepo config after failure, got err=%v", err)
	}
}

func TestDetectRepoProfilesPropagatesWalkErrors(t *testing.T) {
	originalWalk := walkDirFunc
	t.Cleanup(func() {
		walkDirFunc = originalWalk
	})

	walkDirFunc = func(root string, fn fs.WalkDirFunc) error {
		return errors.New("walk failed")
	}

	profiles, err := detectRepoProfiles(resolvedTempDir(t))
	if err == nil {
		t.Fatalf("expected walk error, got profiles %#v", profiles)
	}
	if !strings.Contains(err.Error(), "scan repo for language profiles") {
		t.Fatalf("expected wrapped walk error, got %v", err)
	}
}

func TestUpdateMonorepoSupportFilesCreatesClaudeMdAtRoot(t *testing.T) {
	root := resolvedTempDir(t)
	plan := &monorepoPlan{
		Targets:  []string{"claude"},
		Common:   []string{"local-dev"},
		Language: []string{"linting"},
		Config: monorepoConfig{
			Languages: []string{"typescript", "python", "go"},
		},
	}

	if err := updateMonorepoSupportFiles(root, plan, []string{"install", "--target", "claude", "--all", "--yes"}); err != nil {
		t.Fatalf("updateMonorepoSupportFiles returned error: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(root, "CLAUDE.md"))
	if err != nil {
		t.Fatalf("read CLAUDE.md: %v", err)
	}
	text := string(content)
	if !strings.Contains(text, "`.claude/rules/common/local-dev-env.md`") {
		t.Fatalf("expected common rules entry in CLAUDE.md, got %q", text)
	}
	if !strings.Contains(text, "`.claude/rules/typescript/typescript-linting.md`") {
		t.Fatalf("expected language rules entry in CLAUDE.md, got %q", text)
	}
	if !strings.Contains(text, "`.claude/rules/python/python-linting.md`") {
		t.Fatalf("expected python rules entry in CLAUDE.md, got %q", text)
	}
}

func TestUpdateMonorepoSupportFilesPreservesUnmanagedSectionsWithoutPatch(t *testing.T) {
	root := resolvedTempDir(t)
	plan := &monorepoPlan{
		Targets:  []string{"claude"},
		Common:   []string{"local-dev"},
		Language: []string{"linting"},
		Config: monorepoConfig{
			Languages: []string{"typescript"},
			Skills:    []string{"owasp-security-scan"},
		},
	}
	mustWriteFile(t, filepath.Join(root, "CLAUDE.md"), "# CLAUDE.md\n\n## Team Notes\n\nKeep this section.\n\n## Installed agent rules\n\nCustom unmanaged rules section.\n\n## Installed skills\n\nCustom unmanaged skills section.\n")

	if err := updateMonorepoSupportFiles(root, plan, []string{"install", "--target", "claude", "--all", "--yes"}); err != nil {
		t.Fatalf("updateMonorepoSupportFiles returned error: %v", err)
	}

	content, err := os.ReadFile(filepath.Join(root, "CLAUDE.md"))
	if err != nil {
		t.Fatalf("read CLAUDE.md: %v", err)
	}
	text := string(content)
	if !strings.Contains(text, "Custom unmanaged rules section.") {
		t.Fatalf("expected unmanaged rules section to remain, got %q", text)
	}
	if !strings.Contains(text, "Custom unmanaged skills section.") {
		t.Fatalf("expected unmanaged skills section to remain, got %q", text)
	}
	if strings.Contains(text, "`.claude/rules/common/local-dev-env.md`") {
		t.Fatalf("expected unmanaged support file sections to avoid silent replacement, got %q", text)
	}
}

func TestUpdateMonorepoSupportFilesDoesNotPromptInCI(t *testing.T) {
	t.Setenv("CI", "true")
	root := resolvedTempDir(t)
	plan := &monorepoPlan{
		Targets:  []string{"claude"},
		Common:   []string{"local-dev"},
		Language: []string{"linting"},
		Config: monorepoConfig{
			Languages: []string{"typescript"},
		},
	}
	mustWriteFile(t, filepath.Join(root, "CLAUDE.md"), "# CLAUDE.md\n\n## Installed agent rules\n\nCustom unmanaged rules section.\n")

	output := captureStdout(t, func() {
		if err := updateMonorepoSupportFiles(root, plan, []string{"install", "--target", "claude", "--all"}); err != nil {
			t.Fatalf("updateMonorepoSupportFiles returned error: %v", err)
		}
	})
	if strings.Contains(output, "Patch the Installed agent rules section") {
		t.Fatalf("expected CI mode to avoid support-file prompt, got %q", output)
	}
}

func TestRemoveStaleManagedFilesSkipsUnmanagedCanonicalFiles(t *testing.T) {
	root := resolvedTempDir(t)
	rulePath := filepath.Join(root, ".codex", "rules", "common", "docs.md")
	skillPath := filepath.Join(root, ".claude", "skills", "github-health-check.skill")
	mustWriteFile(t, rulePath, "user-authored file at canonical path\n")
	mustWriteFile(t, skillPath, "not-a-ballast-skill\n")

	next := &monorepoConfig{
		Targets:    []string{"codex", "claude"},
		Agents:     []string{"local-dev"},
		Skills:     []string{"owasp-security-scan"},
		Languages:  []string{"typescript"},
		TaskSystem: "",
	}
	previous := &monorepoConfig{
		Targets:   []string{"codex", "claude"},
		Agents:    []string{"local-dev", "docs"},
		Skills:    []string{"owasp-security-scan", "github-health-check"},
		Languages: []string{"typescript"},
	}

	if err := removeStaleManagedFiles(root, "codex", previous, next); err != nil {
		t.Fatalf("removeStaleManagedFiles(codex): %v", err)
	}
	if err := removeStaleManagedFiles(root, "claude", previous, next); err != nil {
		t.Fatalf("removeStaleManagedFiles(claude): %v", err)
	}

	if _, err := os.Stat(rulePath); err != nil {
		t.Fatalf("expected unmanaged rule file to remain, got %v", err)
	}
	// The claude archive sits at the canonical legacy path for a skill that was
	// in the previous config and is no longer selected, so it is config-backed
	// removable like the other directory-format targets.
	if _, err := os.Stat(skillPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected deselected claude skill archive to be removed, got err=%v", err)
	}
}

func TestRemoveStaleManagedFilesPreservesCursorSkillsUnderRules(t *testing.T) {
	root := resolvedTempDir(t)
	skillPath := filepath.Join(root, ".cursor", "rules", "owasp-security-scan.mdc")
	mustWriteFile(t, skillPath, "<!-- Created by Ballast. Do not edit this section. -->\n")

	next := &monorepoConfig{
		Targets:   []string{"cursor"},
		Agents:    []string{"local-dev"},
		Skills:    []string{"owasp-security-scan"},
		Languages: []string{"typescript"},
	}

	if err := removeStaleManagedFiles(root, "cursor", nil, next); err != nil {
		t.Fatalf("removeStaleManagedFiles(cursor): %v", err)
	}
	if _, err := os.Stat(skillPath); err != nil {
		t.Fatalf("expected cursor skill under rules root to remain, got %v", err)
	}
}

func TestRemoveStaleManagedFilesOnlyOwnsLiteralRuleMarkerPrefix(t *testing.T) {
	root := resolvedTempDir(t)
	mentioned := filepath.Join(root, ".codex", "rules", "common", "docs.md")
	marked := filepath.Join(root, ".codex", "rules", "common", "observability.md")
	legacy := filepath.Join(root, ".codex", "rules", "common", "cicd.md")
	mustWriteFile(t, mentioned, "# Docs\n\nThis example mentions ballast:rule but is user-authored.\n")
	mustWriteFile(t, marked, "<!-- ballast:rule id=\"common/observability\" version=\"dev\" checksum=\"0123456789abcdef\" -->\n# Observability\n")
	mustWriteFile(t, legacy, "<!-- Created by Ballast. Do not edit this section. -->\n# CI/CD\n")

	previous := &monorepoConfig{
		Targets:   []string{"codex"},
		Agents:    []string{"docs", "observability", "cicd"},
		Languages: []string{"typescript"},
	}
	next := &monorepoConfig{
		Targets:   []string{"codex"},
		Agents:    []string{"local-dev"},
		Languages: []string{"typescript"},
	}

	if err := removeStaleManagedFiles(root, "codex", previous, next); err != nil {
		t.Fatalf("removeStaleManagedFiles(codex): %v", err)
	}
	if _, err := os.Stat(mentioned); err != nil {
		t.Fatalf("expected user-authored ballast:rule mention to remain, got %v", err)
	}
	if fileExists(marked) {
		t.Fatalf("expected literal generated rule marker file to be removed: %s", marked)
	}
	if fileExists(legacy) {
		t.Fatalf("expected legacy Ballast notice file to be removed: %s", legacy)
	}
}

func TestRemoveStaleManagedFilesDeletesConfigBackedOpencodeSkill(t *testing.T) {
	root := resolvedTempDir(t)
	skillPath := filepath.Join(root, ".opencode", "skills", "github-health-check.md")
	mustWriteFile(t, skillPath, "legacy managed skill without explicit marker\n")

	previous := &monorepoConfig{
		Targets:   []string{"opencode"},
		Agents:    []string{"local-dev"},
		Skills:    []string{"owasp-security-scan", "github-health-check"},
		Languages: []string{"typescript"},
	}
	next := &monorepoConfig{
		Targets:   []string{"opencode"},
		Agents:    []string{"local-dev"},
		Skills:    []string{"owasp-security-scan"},
		Languages: []string{"typescript"},
	}

	if err := removeStaleManagedFiles(root, "opencode", previous, next); err != nil {
		t.Fatalf("removeStaleManagedFiles(opencode): %v", err)
	}
	if _, err := os.Stat(skillPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected config-backed stale opencode skill to be removed, got %v", err)
	}
}

func TestRemoveStaleManagedFilesPreservesUnmanagedOpencodeSkillNotInPreviousConfig(t *testing.T) {
	root := resolvedTempDir(t)
	skillPath := filepath.Join(root, ".opencode", "skills", "github-health-check.md")
	mustWriteFile(t, skillPath, "user-authored skill at canonical path\n")

	previous := &monorepoConfig{
		Targets:   []string{"opencode"},
		Agents:    []string{"local-dev"},
		Skills:    []string{"owasp-security-scan"},
		Languages: []string{"typescript"},
	}
	next := &monorepoConfig{
		Targets:   []string{"opencode"},
		Agents:    []string{"local-dev"},
		Skills:    []string{"owasp-security-scan"},
		Languages: []string{"typescript"},
	}

	if err := removeStaleManagedFiles(root, "opencode", previous, next); err != nil {
		t.Fatalf("removeStaleManagedFiles(opencode): %v", err)
	}
	if _, err := os.Stat(skillPath); err != nil {
		t.Fatalf("expected unmanaged opencode skill to remain, got %v", err)
	}
}

func TestRunMonorepoRemoveTargetCleansManagedRulesAndSupportFiles(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude", "codex"],
  "agents": ["local-dev", "linting"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	mustWriteFile(t, filepath.Join(root, ".codex", "rules", "common", "local-dev-env.md"), "managed")
	mustWriteFile(t, filepath.Join(root, ".codex", "rules", "typescript", "typescript-linting.md"), "managed")
	mustWriteFile(t, filepath.Join(root, ".claude", "rules", "common", "local-dev-env.md"), "managed")
	mustWriteFile(t, filepath.Join(root, ".claude", "rules", "typescript", "typescript-linting.md"), "managed")
	mustWriteFile(t, filepath.Join(root, "AGENTS.md"), "# AGENTS.md\n\n## Team Notes\n\nKeep this section.\n\n## Installed agent rules\n\nCreated by Ballast. Do not edit this section.\n\n- `.codex/rules/common/local-dev-env.md` — Rules for common/local-dev-env\n- `.codex/rules/typescript/typescript-linting.md` — Rules for typescript/linting\n")
	mustWriteFile(t, filepath.Join(root, "CLAUDE.md"), "# CLAUDE.md\n\n## Team Notes\n\nKeep this section.\n\n## Installed agent rules\n\nCreated by Ballast. Do not edit this section.\n\n- `.claude/rules/common/local-dev-env.md` — Rules for common/local-dev-env\n- `.claude/rules/typescript/typescript-linting.md` — Rules for typescript/linting\n")

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--remove-target", "codex", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if _, err := os.Stat(filepath.Join(root, ".codex", "rules", "common", "local-dev-env.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected codex common rule to be removed, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".codex", "rules", "typescript", "typescript-linting.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected codex language rule to be removed, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".claude", "rules", "common", "local-dev-env.md")); err != nil {
		t.Fatalf("expected claude rules to remain, got %v", err)
	}

	agentsMD, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	if strings.Contains(string(agentsMD), ".codex/rules/") {
		t.Fatalf("expected codex installed-rules references to be removed, got %q", string(agentsMD))
	}
	if !strings.Contains(string(agentsMD), "## Team Notes") {
		t.Fatalf("expected AGENTS.md team notes to remain, got %q", string(agentsMD))
	}

	claudeMD, err := os.ReadFile(filepath.Join(root, "CLAUDE.md"))
	if err != nil {
		t.Fatalf("read CLAUDE.md: %v", err)
	}
	if !strings.Contains(string(claudeMD), ".claude/rules/") {
		t.Fatalf("expected claude installed-rules references to remain, got %q", string(claudeMD))
	}

	config, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	text := string(config)
	if strings.Contains(text, `"codex"`) || !strings.Contains(text, `"claude"`) {
		t.Fatalf("expected saved config targets to drop codex and keep claude, got %q", text)
	}
}

func TestRunMonorepoRemoveTargetCleansOpencodeManagedRulesAndSkills(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, "tools", "worker", "go.mod"), "module example.com/worker\n\ngo 1.24\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude", "opencode"],
  "agents": ["linting"],
  "skills": ["owasp-security-scan"],
  "languages": ["python", "go"],
  "paths": {
    "python": ["services/api"],
    "go": ["tools/worker"]
  }
}`)

	mustWriteFile(t, filepath.Join(root, ".opencode", "python", "python-linting.md"), "managed")
	mustWriteFile(t, filepath.Join(root, ".opencode", "go", "go-linting.md"), "managed")
	mustWriteFile(t, filepath.Join(root, ".opencode", "rules", "python", "python-linting.md"), "legacy managed")
	mustWriteFile(t, filepath.Join(root, ".opencode", "rules", "go", "go-linting.md"), "legacy managed")
	mustWriteFile(t, filepath.Join(root, ".opencode", "rules", "go", "manual.md"), "manual opencode rule")
	mustWriteFile(t, filepath.Join(root, ".opencode", "skills", "owasp-security-scan.md"), "managed")
	mustWriteFile(t, filepath.Join(root, ".claude", "rules", "python", "python-linting.md"), "managed")
	mustWriteFile(t, filepath.Join(root, ".claude", "skills", "owasp-security-scan.skill"), "managed")

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--remove-target", "opencode", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if _, err := os.Stat(filepath.Join(root, ".opencode", "python", "python-linting.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected opencode python rule to be removed, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".opencode", "go", "go-linting.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected opencode go rule to be removed, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".opencode", "rules", "python", "python-linting.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected legacy opencode python rule to be removed, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".opencode", "rules", "go", "go-linting.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected legacy opencode go rule to be removed, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".opencode", "rules", "go", "manual.md")); err != nil {
		t.Fatalf("expected manual legacy opencode rule to remain, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".opencode", "skills", "owasp-security-scan.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected opencode skill to be removed, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".claude", "rules", "python", "python-linting.md")); err != nil {
		t.Fatalf("expected claude rule to remain, got %v", err)
	}
	// The legacy .claude/skills/<name>.skill bundle is migrated away whenever
	// the claude target is refreshed, even by an unrelated target removal.
	if _, err := os.Stat(filepath.Join(root, ".claude", "skills", "owasp-security-scan.skill")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected legacy claude skill archive to be migrated away, got err=%v", err)
	}

	config, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	text := string(config)
	if strings.Contains(text, `"opencode"`) || !strings.Contains(text, `"claude"`) {
		t.Fatalf("expected saved config targets to drop opencode and keep claude, got %q", text)
	}
}

func TestRunMonorepoRemoveTargetDoesNotPersistConfigWhenCleanupFails(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude", "codex"],
  "agents": ["local-dev", "linting"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)

	blockingDir := filepath.Join(root, ".codex", "rules", "common", "local-dev-env.md")
	if err := os.MkdirAll(blockingDir, 0o755); err != nil {
		t.Fatalf("create blocking dir: %v", err)
	}
	mustWriteFile(t, filepath.Join(blockingDir, "child.txt"), "keep")

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--remove-target", "codex", "--yes"})
		if exitCode == 0 {
			t.Fatal("expected cleanup failure")
		}
	})

	config, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	text := string(config)
	if !strings.Contains(text, `"codex"`) || !strings.Contains(text, `"claude"`) {
		t.Fatalf("expected config to remain unchanged after cleanup failure, got %q", text)
	}
}

func TestRunMonorepoRemoveLanguageCleansManagedRulesAndConfig(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["codex", "claude"],
  "agents": ["linting"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)
	mustWriteFile(
		t,
		filepath.Join(root, ".codex", "rules", "python", "python-linting.md"),
		"# rule\n\n<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast). Do not edit this section. -->\n",
	)
	mustWriteFile(
		t,
		filepath.Join(root, ".codex", "rules", "typescript", "typescript-linting.md"),
		"# rule\n\n<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast). Do not edit this section. -->\n",
	)
	mustWriteFile(
		t,
		filepath.Join(root, ".claude", "rules", "python", "python-linting.md"),
		"# rule\n\n<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast). Do not edit this section. -->\n",
	)
	mustWriteFile(
		t,
		filepath.Join(root, ".claude", "rules", "typescript", "typescript-linting.md"),
		"# rule\n\n<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast). Do not edit this section. -->\n",
	)
	mustWriteFile(
		t,
		filepath.Join(root, "AGENTS.md"),
		"# AGENTS.md\n\n## Installed agent rules\n\nCreated by Ballast. Do not edit this section.\n\nRead and follow these rule files in `.codex/rules/` when they apply:\n\n- `.codex/rules/typescript/typescript-linting.md` — Rules for typescript/linting\n- `.codex/rules/python/python-linting.md` — Rules for python/linting\n",
	)
	mustWriteFile(
		t,
		filepath.Join(root, "CLAUDE.md"),
		"# CLAUDE.md\n\n## Installed agent rules\n\nCreated by Ballast. Do not edit this section.\n\nRead and follow these rule files in `.claude/rules/` when they apply:\n\n- `.claude/rules/typescript/typescript-linting.md` — Rules for typescript/linting\n- `.claude/rules/python/python-linting.md` — Rules for python/linting\n",
	)

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--remove-language", "python", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if _, err := os.Stat(filepath.Join(root, ".codex", "rules", "python", "python-linting.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected python rule to be removed, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".codex", "rules", "typescript", "typescript-linting.md")); err != nil {
		t.Fatalf("expected typescript rule to remain, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".claude", "rules", "python", "python-linting.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected claude python rule to be removed, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".claude", "rules", "typescript", "typescript-linting.md")); err != nil {
		t.Fatalf("expected claude typescript rule to remain, got %v", err)
	}

	config, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	text := string(config)
	if strings.Contains(text, `"python"`) || !strings.Contains(text, `"typescript"`) {
		t.Fatalf("expected python removed and typescript retained in config, got %q", text)
	}
	agentsContent, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	agentsText := string(agentsContent)
	if !strings.Contains(agentsText, "`.codex/rules/typescript/typescript-linting.md`") {
		t.Fatalf("expected AGENTS.md to keep remaining typescript rule, got %s", agentsText)
	}
	if strings.Contains(agentsText, "`.codex/rules/python/python-linting.md`") {
		t.Fatalf("expected AGENTS.md to remove python rule, got %s", agentsText)
	}
	claudeContent, err := os.ReadFile(filepath.Join(root, "CLAUDE.md"))
	if err != nil {
		t.Fatalf("read CLAUDE.md: %v", err)
	}
	claudeText := string(claudeContent)
	if !strings.Contains(claudeText, "`.claude/rules/typescript/typescript-linting.md`") {
		t.Fatalf("expected CLAUDE.md to keep remaining typescript rule, got %s", claudeText)
	}
	if strings.Contains(claudeText, "`.claude/rules/python/python-linting.md`") {
		t.Fatalf("expected CLAUDE.md to remove python rule, got %s", claudeText)
	}
}

func TestRunMonorepoRemoveLanguagePreservesConfigBackedRuleWithoutMarker(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["codex"],
  "agents": ["linting"],
  "languages": ["typescript", "python"],
  "paths": {
    "typescript": ["apps/frontend"],
    "python": ["services/api"]
  }
}`)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname = \"api\"\n")
	mustWriteFile(
		t,
		filepath.Join(root, ".codex", "rules", "typescript", "typescript-linting.md"),
		"# TypeScript Linting Rules\n\nlegacy generated content without marker\n",
	)

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--remove-language", "typescript", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if _, err := os.Stat(filepath.Join(root, ".codex", "rules", "typescript", "typescript-linting.md")); err != nil {
		t.Fatalf("expected config-backed markerless typescript rule to be preserved, got err=%v", err)
	}
}

// TestRunMonorepoInstallPreservesTaskSystemWrittenByBackend asserts that a
// taskSystem value written to .rulesrc.json by a backend invocation (simulating
// what ballast-typescript does after prompting the user) is not clobbered by
// the final saveMonorepoConfig call.
func TestRunMonorepoInstallPreservesTaskSystemWrittenByBackend(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["cursor"],
  "agents": ["tasks", "linting"],
  "languages": ["typescript"],
  "paths": {"typescript": ["apps/frontend"]}
}`)

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	callCount := 0
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		callCount++
		// Simulate the common backend invocation writing taskSystem to .rulesrc.json
		// after prompting the user (as ballast-typescript does).
		if callCount == 1 {
			mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["cursor"],
  "agents": ["tasks", "linting"],
  "taskSystem": "github",
  "languages": ["typescript"],
  "paths": {"typescript": ["apps/frontend"]}
}`)
		}
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--target", "cursor", "--all", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	config, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	if !strings.Contains(string(config), `"taskSystem": "github"`) {
		t.Fatalf("expected taskSystem to be preserved in final .rulesrc.json, got %q", string(config))
	}
}

// TestRunMonorepoInstallPreservesDeploymentModelWrittenByBackend asserts that a
// deploymentModel value written to .rulesrc.json by a backend invocation is not
// clobbered by the final saveMonorepoConfig call.
func TestRunMonorepoInstallPreservesDeploymentModelWrittenByBackend(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["cursor"],
  "agents": ["publishing", "linting"],
  "languages": ["typescript"],
  "paths": {"typescript": ["apps/frontend"]}
}`)

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	callCount := 0
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		callCount++
		// Simulate the common backend invocation writing deploymentModel after
		// prompting/defaulting the user.
		if callCount == 1 {
			mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["cursor"],
  "agents": ["publishing", "linting"],
  "deploymentModel": "hosted",
  "languages": ["typescript"],
  "paths": {"typescript": ["apps/frontend"]}
}`)
		}
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--target", "cursor", "--all", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	config, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	if !strings.Contains(string(config), `"deploymentModel": "hosted"`) {
		t.Fatalf("expected deploymentModel to be preserved in final .rulesrc.json, got %q", string(config))
	}
}

// TestRunMonorepoInstallPreservesTaskSystemFromExistingConfig asserts that a
// taskSystem already present in .rulesrc.json before the install runs is
// carried through into the final saved config.
func TestRunMonorepoInstallPreservesTaskSystemFromExistingConfig(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["cursor"],
  "agents": ["tasks", "linting"],
  "taskSystem": "linear",
  "languages": ["typescript"],
  "paths": {"typescript": ["apps/frontend"]}
}`)

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--target", "cursor", "--all", "--yes"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	config, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	if !strings.Contains(string(config), `"taskSystem": "linear"`) {
		t.Fatalf("expected taskSystem to be preserved from existing config, got %q", string(config))
	}
}

func TestSingleLanguageRefreshKeepsConfiguredGoBackend(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "go.mod"), "module example.com/fixture\n\ngo 1.26\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"targets":["codex"],"agents":["linting"],"languages":["go"],"paths":{"go":["."]},"taskSystem":"none"}`)
	originalEnsure, originalExec := ensureInstalledFunc, execToolFunc
	t.Cleanup(func() { ensureInstalledFunc, execToolFunc = originalEnsure, originalExec })
	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	var binary string
	execToolFunc = func(name string, args []string, dir string, env map[string]string) (int, error) {
		binary = name
		return 0, nil
	}
	withWorkingDir(t, root, func() {
		if code := run([]string{"install", "--refresh-config"}); code != 0 {
			t.Fatalf("refresh exit code %d", code)
		}
	})
	if !strings.Contains(binary, "ballast-go") {
		t.Fatalf("refresh used %q instead of the saved Go backend", binary)
	}
	config, err := loadMonorepoConfig(root)
	if err != nil || config == nil || !slices.Equal(config.Languages, []string{"go"}) {
		t.Fatalf("refresh changed the saved language: %#v, %v", config, err)
	}
}

func TestRunMonorepoRefreshConfigEnablesTaskAndSkillRefresh(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["codex"],
  "agents": ["tasks", "linting"],
  "skills": ["owasp-security-scan"],
  "languages": ["typescript", "python"],
  "paths": {"typescript": ["apps/frontend"], "python": ["services/api"]},
  "taskSystem": "linear"
}`)

	originalEnsure := ensureInstalledFunc
	originalExec := execToolFunc
	t.Cleanup(func() {
		ensureInstalledFunc = originalEnsure
		execToolFunc = originalExec
	})

	ensureInstalledFunc = func(tool toolConfig) error { return nil }
	var invocations []backendInvocation
	execToolFunc = func(binary string, args []string, dir string, env map[string]string) (int, error) {
		invocations = append(invocations, backendInvocation{
			Binary: binary,
			Args:   append([]string(nil), args...),
			Dir:    dir,
			Env:    cloneEnvMap(env),
		})
		return 0, nil
	}

	withWorkingDir(t, root, func() {
		exitCode := run([]string{"install", "--refresh-config"})
		if exitCode != 0 {
			t.Fatalf("expected exit code 0, got %d", exitCode)
		}
	})

	if len(invocations) == 0 {
		t.Fatal("expected backend invocations")
	}
	if invocations[0].Env["BALLAST_REFRESH_SKILLS"] != "1" {
		t.Fatalf("expected refresh-config to enable skill refresh in common invocation, got %#v", invocations[0].Env)
	}
	if invocations[0].Env["BALLAST_REFRESH_TASK_RULES"] != "1" {
		t.Fatalf("expected refresh-config to enable task refresh in common invocation, got %#v", invocations[0].Env)
	}
}

func TestResolveMonorepoPlanNormalizesTaskSystemFlagForBackend(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")

	plan, err := resolveMonorepoPlan(root, []string{"install", "--target", "cursor", "--agent", "tasks", "--task-system=linear", "--yes"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil || len(plan.Invocations) != 1 {
		t.Fatalf("expected one common invocation, got %#v", plan)
	}
	got := strings.Join(plan.Invocations[0].Args, " ")
	if strings.Contains(got, "--task-system=linear") {
		t.Fatalf("expected normalized task-system flag, got %q", got)
	}
	if !strings.Contains(got, "--task-system linear") {
		t.Fatalf("expected spaced task-system flag for backend, got %q", got)
	}
	if strings.Contains(got, "--force") {
		t.Fatalf("expected task-system forwarding to avoid synthetic force, got %q", got)
	}
	if plan.Invocations[0].Env["BALLAST_REFRESH_TASK_RULES"] != "1" {
		t.Fatalf("expected task-system updates to refresh existing task rules, got %#v", plan.Invocations[0].Env)
	}
}

func TestResolveMonorepoPlanPromptsForRequiredFirstRunOptions(t *testing.T) {
	clearCIEnv(t)
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")

	originalStdin := os.Stdin
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = reader
	t.Cleanup(func() {
		os.Stdin = originalStdin
		_ = reader.Close()
	})
	if _, err := writer.WriteString("linear\nserverless\n"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	plan, err := resolveMonorepoPlan(root, []string{"install", "--target", "codex", "--all"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil || len(plan.Invocations) == 0 {
		t.Fatalf("expected monorepo plan, got %#v", plan)
	}
	if plan.Config.TaskSystem != "linear" {
		t.Fatalf("expected prompted taskSystem in saved config, got %#v", plan.Config)
	}
	if plan.Config.DeploymentModel != "serverless" {
		t.Fatalf("expected prompted deploymentModel in saved config, got %#v", plan.Config)
	}
	got := strings.Join(plan.Invocations[0].Args, " ")
	if !strings.Contains(got, "--task-system linear") {
		t.Fatalf("expected prompted task-system forwarded to backend, got %q", got)
	}
	if !strings.Contains(got, "--deployment-model serverless") {
		t.Fatalf("expected prompted deployment-model forwarded to backend, got %q", got)
	}
}

func TestResolveMonorepoPlanDefaultsRequiredOptionsInCI(t *testing.T) {
	t.Setenv("CI", "true")
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")

	plan, err := resolveMonorepoPlan(root, []string{"install", "--target", "codex", "--all"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil || len(plan.Invocations) == 0 {
		t.Fatalf("expected monorepo plan, got %#v", plan)
	}
	if plan.Config.TaskSystem != "github" {
		t.Fatalf("expected default taskSystem in CI, got %#v", plan.Config)
	}
	if plan.Config.DeploymentModel != "none" {
		t.Fatalf("expected default deploymentModel in CI, got %#v", plan.Config)
	}
}

func TestResolveMonorepoPlanNormalizesDeploymentModelFlagForBackend(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")

	plan, err := resolveMonorepoPlan(root, []string{"install", "--target", "cursor", "--agent", "publishing", "--deployment-model=kubernetes", "--yes"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil || len(plan.Invocations) != 1 {
		t.Fatalf("expected one common invocation, got %#v", plan)
	}
	got := strings.Join(plan.Invocations[0].Args, " ")
	if strings.Contains(got, "--deployment-model=kubernetes") {
		t.Fatalf("expected normalized deployment-model flag, got %q", got)
	}
	if !strings.Contains(got, "--deployment-model kubernetes") {
		t.Fatalf("expected spaced deployment-model flag for backend, got %q", got)
	}
	if plan.Config.DeploymentModel != "kubernetes" {
		t.Fatalf("expected deploymentModel in saved config, got %#v", plan.Config)
	}
}

func TestResolveMonorepoPlanRejectsMissingTaskSystemValue(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")

	_, err := resolveMonorepoPlan(root, []string{"install", "--target", "cursor", "--agent", "tasks", "--task-system", "--yes"})
	if err == nil || !strings.Contains(err.Error(), "missing value for --task-system") {
		t.Fatalf("expected missing-value error, got %v", err)
	}
}

func TestResolveMonorepoPlanRejectsInvalidDeploymentModelValue(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")

	_, err := resolveMonorepoPlan(root, []string{"install", "--target", "cursor", "--agent", "publishing", "--deployment-model=kuberntes", "--yes"})
	if err == nil || !strings.Contains(err.Error(), "invalid --deployment-model") {
		t.Fatalf("expected invalid deployment-model error, got %v", err)
	}
}

func TestResolveMonorepoPlanRejectsInvalidTaskSystemValue(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "apps", "frontend", "tsconfig.json"), "{}")
	mustWriteFile(t, filepath.Join(root, "services", "api", "pyproject.toml"), "[project]\nname='api'\n")

	_, err := resolveMonorepoPlan(root, []string{"install", "--target", "cursor", "--agent", "tasks", "--task-system=notion", "--yes"})
	if err == nil || !strings.Contains(err.Error(), "invalid --task-system") {
		t.Fatalf("expected invalid task-system error, got %v", err)
	}
}

func TestPatchInstalledRulesSectionIgnoresHeadingInsideCodeFence(t *testing.T) {
	existing := "# CLAUDE.md\n\n```md\n## Installed agent rules\n```\n\n## Installed agent rules\n\n- `.claude/rules/old.md` — Old rule\n"
	canonical := "# CLAUDE.md\n\n## Installed agent rules\n\nCreated by Ballast. Do not edit this section.\n\n- `.claude/rules/typescript-linting.md` — Rules for typescript/linting\n"

	merged := patchInstalledRulesSection(existing, canonical)
	if !strings.Contains(merged, "```md\n## Installed agent rules\n```") {
		t.Fatalf("expected fenced code block to remain untouched, got %q", merged)
	}
	if !strings.Contains(merged, "`.claude/rules/typescript-linting.md`") {
		t.Fatalf("expected installed rules section to be updated, got %q", merged)
	}
	if strings.Contains(merged, "`.claude/rules/old.md`") {
		t.Fatalf("expected old installed-rules entry to be replaced, got %q", merged)
	}
}

func TestPatchManagedSupportSectionsUpdatesInstalledSkills(t *testing.T) {
	existing := "# AGENTS.md\n\n## Team Notes\n\nKeep this section.\n\n## Installed agent rules\n\nCreated by Ballast. Do not edit this section.\n\n- `.codex/rules/typescript-linting.md` — Rules for typescript/linting\n\n## Installed skills\n\nCreated by Ballast. Do not edit this section.\n\n- `.codex/skills/old-skill/SKILL.md` — Old skill\n"
	canonical := "# AGENTS.md\n\n## Installed agent rules\n\nCreated by Ballast. Do not edit this section.\n\n- `.codex/rules/typescript-linting.md` — Rules for typescript/linting\n\n## Installed skills\n\nCreated by Ballast. Do not edit this section.\n\n- `.codex/skills/owasp-security-scan/SKILL.md` — run an OWASP-aligned security audit across Go, TypeScript, and Python projects\n"

	merged := patchManagedSupportSections(existing, canonical)
	if !strings.Contains(merged, "## Team Notes") {
		t.Fatalf("expected non-managed content to remain, got %q", merged)
	}
	if !strings.Contains(merged, "`.codex/skills/owasp-security-scan/SKILL.md`") {
		t.Fatalf("expected installed skills section to be updated, got %q", merged)
	}
	if strings.Contains(merged, "`.codex/skills/old-skill/SKILL.md`") {
		t.Fatalf("expected old installed skill entry to be replaced, got %q", merged)
	}
}

func TestBuildMonorepoSupportFileIncludesPublishingAndSkillsForCodex(t *testing.T) {
	originalOutput := runCommandOutputFunc
	t.Cleanup(func() { runCommandOutputFunc = originalOutput })
	runCommandOutputFunc = func(name string, args []string) (string, error) {
		if name == "git" {
			return "", errors.New("git unavailable in isolated test")
		}
		return originalOutput(name, args)
	}

	plan := &monorepoPlan{
		Common:   []string{"local-dev", "publishing"},
		Language: []string{"linting"},
		Config: monorepoConfig{
			Languages: []string{"typescript"},
			Skills:    []string{"owasp-security-scan"},
		},
	}

	root := resolvedTempDir(t)
	content := buildMonorepoSupportFile(root, plan, "codex")

	if !strings.Contains(content, "## Repository Facts") {
		t.Fatalf("expected repository facts section in codex support file, got %q", content)
	}
	if !strings.Contains(content, "Canonical GitHub repo: `<OWNER/REPO>`") {
		t.Fatalf("expected repository facts scaffold in codex support file, got %q", content)
	}
	if !strings.Contains(content, "`.codex/rules/common/publishing-libraries.md`") {
		t.Fatalf("expected publishing libraries rule in codex support file, got %q", content)
	}
	if !strings.Contains(content, "`.codex/rules/common/publishing-sdks.md`") {
		t.Fatalf("expected publishing sdks rule in codex support file, got %q", content)
	}
	if !strings.Contains(content, "`.codex/rules/common/publishing-apps.md`") {
		t.Fatalf("expected publishing apps rule in codex support file, got %q", content)
	}
	if !strings.Contains(content, "## Installed skills") {
		t.Fatalf("expected installed skills section in codex support file, got %q", content)
	}
	if !strings.Contains(content, "`.codex/skills/owasp-security-scan/SKILL.md`") {
		t.Fatalf("expected codex skill entry in support file, got %q", content)
	}
}

func TestBuildMonorepoSupportFileIncludesSkillsForClaude(t *testing.T) {
	plan := &monorepoPlan{
		Common:   []string{"local-dev", "publishing"},
		Language: []string{"linting"},
		Config: monorepoConfig{
			Languages: []string{"typescript"},
			Skills:    []string{"owasp-security-scan"},
		},
	}

	root := resolvedTempDir(t)
	content := buildMonorepoSupportFile(root, plan, "claude")

	if !strings.Contains(content, "## Installed skills") {
		t.Fatalf("expected installed skills section in claude support file, got %q", content)
	}
	// Claude Code registers directory-format skills as slash commands, so the
	// manifest names the invocation rather than a path to read.
	if !strings.Contains(content, "`/owasp-security-scan`") {
		t.Fatalf("expected claude skill invocation in support file, got %q", content)
	}
	if strings.Contains(content, ".skill`") {
		t.Fatalf("expected no legacy .skill entry in support file, got %q", content)
	}
}

func TestMergeManagedSupportSectionsFillsPlaceholderRepositoryFacts(t *testing.T) {
	existing := strings.Join([]string{
		"# CLAUDE.md",
		"",
		"Intro.",
		"",
		"## Repository Facts",
		"",
		"Suggested facts to record:",
		"",
		"- Canonical GitHub repo: `<OWNER/REPO>`",
		"- Default branch: `<main>`",
		"- Primary package manager: `bun`",
		"- Coverage threshold: `<value>`",
		"",
		"## Installed agent rules",
		"",
		"Created by Ballast. Do not edit this section.",
		"",
		"- `.claude/rules/common/docs.md` — Rules for common/docs",
		"",
	}, "\n")
	canonical := strings.Join([]string{
		"# CLAUDE.md",
		"",
		"Intro.",
		"",
		"## Repository Facts",
		"",
		"Suggested facts to record:",
		"",
		"- Canonical GitHub repo: `acme/widgets`",
		"- Default branch: `main`",
		"- Primary package manager: `pnpm`",
		"- Coverage threshold: `<value>`",
		"",
		"## Installed agent rules",
		"",
		"Created by Ballast. Do not edit this section.",
		"",
		"- `.claude/rules/common/docs.md` — Rules for common/docs",
		"",
	}, "\n")

	merged := mergeManagedSupportSections(existing, canonical, false)

	if !strings.Contains(merged, "- Canonical GitHub repo: `acme/widgets`") {
		t.Fatalf("expected placeholder repo fact filled from canonical, got %q", merged)
	}
	if !strings.Contains(merged, "- Default branch: `main`") {
		t.Fatalf("expected placeholder branch fact filled from canonical, got %q", merged)
	}
	if !strings.Contains(merged, "- Primary package manager: `bun`") {
		t.Fatalf("expected user-edited fact preserved, got %q", merged)
	}
	if !strings.Contains(merged, "- Coverage threshold: `<value>`") {
		t.Fatalf("expected placeholder to stay when canonical has no real value, got %q", merged)
	}
}

func TestMinimalProfileSupportFileAndManagedPaths(t *testing.T) {
	plan := &monorepoPlan{
		Common: []string{"core"},
		Config: monorepoConfig{
			Languages:   []string{"typescript"},
			RuleProfile: "minimal",
		},
	}

	root := resolvedTempDir(t)
	content := buildMonorepoSupportFile(root, plan, "claude")

	if !strings.Contains(content, "`.claude/rules/common/core.md`") {
		t.Fatalf("expected core rule listed in minimal support file, got %q", content)
	}
	if strings.Contains(content, "typescript-linting.md") || strings.Contains(content, "publishing-cli.md") {
		t.Fatalf("expected no other rules listed in minimal support file, got %q", content)
	}

	config := &monorepoConfig{
		Agents:      []string{"linting", "testing", "docs", "publishing"},
		Languages:   []string{"typescript"},
		RuleProfile: "minimal",
	}
	paths := managedRulePaths(root, "claude", config)
	want := filepath.Join(root, ".claude", "rules", "common", "core.md")
	if len(paths) != 1 || paths[0] != want {
		t.Fatalf("expected minimal managed paths to be only the core rule, got %v", paths)
	}
}

func TestBuildMonorepoSupportFileExcludesOptInAndRemovedRulesByDefault(t *testing.T) {
	plan := &monorepoPlan{
		Common: []string{"local-dev", "publishing"},
		Config: monorepoConfig{
			Languages: []string{"typescript"},
		},
	}

	root := resolvedTempDir(t)
	content := buildMonorepoSupportFile(root, plan, "claude")

	if strings.Contains(content, "publishing-apt.md") || strings.Contains(content, "publishing-brew.md") {
		t.Fatalf("did not expect opt-in publishing variants in support file, got %q", content)
	}
	if strings.Contains(content, "local-dev-mcp.md") {
		t.Fatalf("did not expect removed local-dev mcp rule in support file, got %q", content)
	}
	if !strings.Contains(content, "publishing-cli.md") {
		t.Fatalf("expected default publishing rules in support file, got %q", content)
	}
}

func TestBuildMonorepoSupportFileIncludesRepositoryToolPolicyOnce(t *testing.T) {
	plan := &monorepoPlan{
		Common: []string{"local-dev"},
		Config: monorepoConfig{
			Languages: []string{"python"},
			Tools:     map[string][]string{"python": {"UV", " pyenv "}},
		},
	}

	root := resolvedTempDir(t)
	content := buildMonorepoSupportFile(root, plan, "claude")

	if !strings.Contains(content, "### Repository Tool Policy") {
		t.Fatalf("expected repository tool policy in claude support file, got %q", content)
	}
	if !strings.Contains(content, "python=uv,pyenv") {
		t.Fatalf("expected configured tools in claude support file, got %q", content)
	}
	if !strings.Contains(content, "uv run <command>") {
		t.Fatalf("expected uv guidance in claude support file, got %q", content)
	}
	if strings.Count(content, "Repository Tool Policy") != 1 {
		t.Fatalf("expected exactly one repository tool policy, got %q", content)
	}
	if strings.Index(content, "### Repository Tool Policy") < strings.Index(content, "## Installed agent rules") {
		t.Fatalf("expected tool policy inside installed agent rules section, got %q", content)
	}
}

func TestBuildMonorepoSupportFileUsesDefaultToolsWhenUnconfigured(t *testing.T) {
	plan := &monorepoPlan{
		Common: []string{"local-dev"},
		Config: monorepoConfig{
			Languages: []string{"typescript"},
		},
	}

	root := resolvedTempDir(t)
	content := buildMonorepoSupportFile(root, plan, "codex")

	if !strings.Contains(content, "### Repository Tool Policy") {
		t.Fatalf("expected repository tool policy in codex support file, got %q", content)
	}
	if !strings.Contains(content, "typescript=pnpm,corepack") {
		t.Fatalf("expected default typescript tools in codex support file, got %q", content)
	}
}

func TestBuildMonorepoSupportFileIncludesDocsForCodex(t *testing.T) {
	plan := &monorepoPlan{
		Common:   []string{"docs"},
		Language: []string{"linting"},
		Config: monorepoConfig{
			Languages: []string{"typescript"},
		},
	}

	root := resolvedTempDir(t)
	content := buildMonorepoSupportFile(root, plan, "codex")

	if !strings.Contains(content, "`.codex/rules/common/docs.md`") {
		t.Fatalf("expected docs rule entry in codex support file, got %q", content)
	}
}

func TestBuildMonorepoSupportFileIncludesSplitTaskRules(t *testing.T) {
	plan := &monorepoPlan{
		Common: []string{"tasks"},
		Config: monorepoConfig{
			Languages: []string{"typescript"},
		},
	}

	root := resolvedTempDir(t)
	content := buildMonorepoSupportFile(root, plan, "claude")

	if !strings.Contains(content, "`.claude/rules/common/tasks-task-system.md`") {
		t.Fatalf("expected task-system rule entry in claude support file, got %q", content)
	}
	if !strings.Contains(content, "`.claude/rules/common/tasks-todo.md`") {
		t.Fatalf("expected todo rule entry in claude support file, got %q", content)
	}
	if strings.Contains(content, "`.claude/rules/common/tasks.md`") {
		t.Fatalf("did not expect unsplit tasks rule entry in claude support file, got %q", content)
	}
}

func TestManagedRulePathsExcludeOptInPublishingVariantsByDefault(t *testing.T) {
	root := resolvedTempDir(t)
	config := &monorepoConfig{
		Agents:    []string{"publishing"},
		Languages: []string{"typescript"},
	}

	paths := managedRulePaths(root, "claude", config)
	for _, suffix := range []string{"api", "apps", "cli", "libraries", "sdks", "web"} {
		want := filepath.Join(root, ".claude", "rules", "common", "publishing-"+suffix+".md")
		if !slices.Contains(paths, want) {
			t.Fatalf("expected publishing variant %q in managed paths: %#v", want, paths)
		}
	}
	for _, suffix := range []string{"apt", "brew"} {
		unwanted := filepath.Join(root, ".claude", "rules", "common", "publishing-"+suffix+".md")
		if slices.Contains(paths, unwanted) {
			t.Fatalf("did not expect opt-in variant %q in managed paths: %#v", unwanted, paths)
		}
	}
	mcp := filepath.Join(root, ".claude", "rules", "common", "local-dev-mcp.md")
	if slices.Contains(paths, mcp) {
		t.Fatalf("did not expect removed local-dev mcp rule in managed paths: %#v", paths)
	}
}

func TestManagedRulePathsHonorConfiguredPublishingProfiles(t *testing.T) {
	root := resolvedTempDir(t)
	config := &monorepoConfig{
		Agents:             []string{"publishing"},
		Languages:          []string{"typescript"},
		PublishingProfiles: []string{"cli", "apt", "brew"},
	}

	paths := managedRulePaths(root, "claude", config)
	for _, suffix := range []string{"cli", "apt", "brew"} {
		want := filepath.Join(root, ".claude", "rules", "common", "publishing-"+suffix+".md")
		if !slices.Contains(paths, want) {
			t.Fatalf("expected configured profile %q in managed paths: %#v", want, paths)
		}
	}
	unwanted := filepath.Join(root, ".claude", "rules", "common", "publishing-web.md")
	if slices.Contains(paths, unwanted) {
		t.Fatalf("did not expect unselected profile %q in managed paths: %#v", unwanted, paths)
	}
}

func TestAllManagedRulePathsIncludeOptInAndRemovedVariantsForCleanup(t *testing.T) {
	root := resolvedTempDir(t)

	paths := allManagedRulePaths(root, "claude")
	for _, base := range []string{"publishing-apt", "publishing-brew", "local-dev-mcp"} {
		want := filepath.Join(root, ".claude", "rules", "common", base+".md")
		if !slices.Contains(paths, want) {
			t.Fatalf("expected cleanup universe to include %q: too narrow", want)
		}
	}
}

func TestRemoveStaleManagedFilesRemovesLegacyRootRules(t *testing.T) {
	root := resolvedTempDir(t)
	legacy := filepath.Join(root, ".claude", "rules", "publishing-web.md")
	removedLanguageGitHooks := filepath.Join(root, ".claude", "rules", "ansible", "ansible-git-hooks.md")
	crossLanguageRule := filepath.Join(root, ".claude", "rules", "go", "go-typescript-testing.md")
	commonLanguageRule := filepath.Join(root, ".claude", "rules", "common", "go-testing.md")
	languageLocalDevRule := filepath.Join(root, ".claude", "rules", "go", "go-local-dev-badges.md")
	current := filepath.Join(root, ".claude", "rules", "common", "publishing-web.md")
	legacyNotice := "<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast) v1.0.0. Do not edit this section. -->\n"
	mustWriteFile(t, legacy, legacyNotice+"---\n# Publishing Rules\n\nThese rules are intended for Claude Code.\n\n---\n")
	mustWriteFile(t, removedLanguageGitHooks, legacyNotice+"# Git Hooks Rules\n\nThese rules are intended for Claude Code.\n\n---\n")
	mustWriteFile(t, crossLanguageRule, legacyNotice+"# Testing Rules\n\nThese rules are intended for Claude Code.\n\n---\n")
	mustWriteFile(t, commonLanguageRule, legacyNotice+"# Go Testing Rules\n\nThese rules are intended for Claude Code.\n\n---\n")
	mustWriteFile(t, languageLocalDevRule, legacyNotice+"# Local Development: README Badges\n\nThese rules are intended for Claude Code.\n\n---\n")
	mustWriteFile(t, current, "<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast) v1.0.0. Do not edit this section. -->\n")

	next := &monorepoConfig{
		Agents:    []string{"publishing", "git-hooks"},
		Languages: []string{"typescript"},
	}

	if err := removeStaleManagedFiles(root, "claude", nil, next); err != nil {
		t.Fatalf("removeStaleManagedFiles returned error: %v", err)
	}
	if fileExists(legacy) {
		t.Fatalf("expected stale legacy root rule to be removed: %s", legacy)
	}
	if fileExists(removedLanguageGitHooks) {
		t.Fatalf("expected stale removed-language git-hooks rule to be removed: %s", removedLanguageGitHooks)
	}
	if fileExists(crossLanguageRule) {
		t.Fatalf("expected stale cross-language rule to be removed: %s", crossLanguageRule)
	}
	if fileExists(commonLanguageRule) {
		t.Fatalf("expected stale common language rule to be removed: %s", commonLanguageRule)
	}
	if fileExists(languageLocalDevRule) {
		t.Fatalf("expected stale language local-dev rule to be removed: %s", languageLocalDevRule)
	}
	if !fileExists(current) {
		t.Fatalf("expected current common rule to remain: %s", current)
	}
}

func TestRemoveStaleManagedFilesPreservesUnownedGeneratedLookingRules(t *testing.T) {
	root := resolvedTempDir(t)
	unowned := filepath.Join(root, ".claude", "rules", "publishing-web.md")
	mustWriteFile(t, unowned, "---\n# Publishing Rules\n\nThese rules are intended for Claude Code.\n\n---\n")

	next := &monorepoConfig{
		Agents:    []string{"linting"},
		Languages: []string{"typescript"},
	}

	if err := removeStaleManagedFiles(root, "claude", nil, next); err != nil {
		t.Fatalf("removeStaleManagedFiles returned error: %v", err)
	}
	if !fileExists(unowned) {
		t.Fatalf("expected unowned generated-looking rule to remain: %s", unowned)
	}
}

func TestContainsBallastManagedMarkerRequiresLiteralRuleMarkerPrefix(t *testing.T) {
	if !containsBallastManagedMarker(`<!-- ballast:rule id="typescript/linting" version="5.0.0" checksum="abc123" -->`) {
		t.Fatal("expected literal rule marker prefix to be treated as managed")
	}
	if !containsBallastManagedMarker("---\ntitle: Rule\n---\n<!-- ballast:rule id=\"typescript/linting\" version=\"5.0.0\" checksum=\"abc123\" -->") {
		t.Fatal("expected rule marker after frontmatter to be treated as managed")
	}
	if containsBallastManagedMarker("Manual notes that mention ballast:rule without a marker comment") {
		t.Fatal("did not expect prose mentioning ballast:rule to be treated as managed")
	}
	if containsBallastManagedMarker("# Docs\n\n```md\n<!-- ballast:rule id=\"typescript/linting\" version=\"5.0.0\" checksum=\"abc123\" -->\n```") {
		t.Fatal("did not expect copied rule marker in body to be treated as managed")
	}
}

// resolvedTempDir wraps t.TempDir and resolves symlinks so that path
// comparisons work on macOS where /tmp is a symlink to /private/tmp.
func TestVerifyUpgradePreconditionsRefusesOutsideGit(t *testing.T) {
	root := resolvedTempDir(t)
	config := &monorepoConfig{Targets: []string{"claude"}}

	err := verifyUpgradePreconditions(root, config, false)
	if err == nil {
		t.Fatal("expected a refusal outside a git repository")
	}
	if !strings.Contains(err.Error(), "needs a git repository") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestUpgradeRestoresExactConfigWhenBackendStepFails(t *testing.T) {
	root := resolvedTempDir(t)
	path := filepath.Join(root, ".rulesrc.json")
	original := `{"targets":["codex"],"ballastVersion":"5.24.0"}`
	mustWriteFile(t, path, original)
	gitInitForUpgrade(t, root)
	previous := doctorFixForUpgrade
	doctorFixForUpgrade = func(string, language, bool, bool, string) int { return 1 }
	t.Cleanup(func() { doctorFixForUpgrade = previous })
	withWorkingDir(t, root, func() {
		if code := runUpgrade("", []string{"--patch"}); code == 0 {
			t.Fatal("failed backend step reported success")
		}
	})
	got, err := os.ReadFile(path)
	if err != nil || string(got) != original {
		t.Fatalf("config changed after failed upgrade: %q %v", got, err)
	}
}

func TestVerifyUpgradePreconditionsRefusesDirtyManagedFiles(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), "{}\n")
	gitInitForUpgrade(t, root)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), "{\"targets\":[]}\n")

	err := verifyUpgradePreconditions(root, &monorepoConfig{Targets: []string{"claude"}}, false)
	if err == nil {
		t.Fatal("expected a refusal for a dirty Ballast-managed file")
	}
	if !strings.Contains(err.Error(), "needs a clean starting point") {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(err.Error(), ".rulesrc.json") {
		t.Fatalf("expected the offending path in the message: %v", err)
	}
}

func TestVerifyUpgradePreconditionsForceOverridesBothRefusals(t *testing.T) {
	root := resolvedTempDir(t)
	config := &monorepoConfig{Targets: []string{"claude"}}

	// Not a git repository at all.
	if err := verifyUpgradePreconditions(root, config, true); err != nil {
		t.Fatalf("force should override the git requirement: %v", err)
	}

	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), "{}\n")
	gitInitForUpgrade(t, root)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), "{\"targets\":[]}\n")

	if err := verifyUpgradePreconditions(root, config, true); err != nil {
		t.Fatalf("force should override the clean-tree requirement: %v", err)
	}
}

func TestVerifyUpgradePreconditionsIgnoresUnrelatedChanges(t *testing.T) {
	// Scope matters: unrelated uncommitted work must not block an upgrade.
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), "{}\n")
	gitInitForUpgrade(t, root)
	mustWriteFile(t, filepath.Join(root, "src", "app.ts"), "export const x = 1;\n")

	if err := verifyUpgradePreconditions(root, &monorepoConfig{Targets: []string{"claude"}}, false); err != nil {
		t.Fatalf("unrelated changes must not block an upgrade: %v", err)
	}
}

// gitInitForUpgrade makes dir a git repository with a clean tree. runUpgrade
// refuses to start outside git, or with pending changes to Ballast-managed
// files, so that a partial upgrade is always recoverable with git checkout.
func gitInitForUpgrade(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init"},
		{"add", "-A"},
		{"-c", "user.email=test@example.com", "-c", "user.name=test", "commit",
			"--allow-empty", "-q", "-m", "fixture"},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
}

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("resolve symlinks for %s: %v", dir, err)
	}
	return resolved
}

func mustWriteFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func withWorkingDir(t *testing.T, dir string, fn func()) {
	t.Helper()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	})
	fn()
}

func clearCIEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"CI", "GITHUB_ACTIONS", "GITLAB_CI", "TF_BUILD", "BUILDKITE", "CIRCLECI"} {
		t.Setenv(name, "")
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	originalStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create pipe: %v", err)
	}

	os.Stdout = writer
	t.Cleanup(func() {
		os.Stdout = originalStdout
	})

	var buf bytes.Buffer
	var copyErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, copyErr = io.Copy(&buf, reader)
	}()

	fn()

	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	wg.Wait()
	if copyErr != nil {
		t.Fatalf("read stdout: %v", copyErr)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("close reader: %v", err)
	}

	return buf.String()
}

func makeGitBoundary(t *testing.T, dir string) {
	t.Helper()

	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatalf("create git dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatalf("write git HEAD: %v", err)
	}
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()

	originalStderr := os.Stderr
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create pipe: %v", err)
	}

	os.Stderr = writer
	t.Cleanup(func() {
		os.Stderr = originalStderr
	})

	var buf bytes.Buffer
	var copyErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, copyErr = io.Copy(&buf, reader)
	}()

	fn()

	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	wg.Wait()
	if copyErr != nil {
		t.Fatalf("read stderr: %v", copyErr)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("close reader: %v", err)
	}

	return buf.String()
}

func TestRegistryConsistency(t *testing.T) {
	// Every agentRegistry entry must have a non-empty ID.
	for _, e := range agentRegistry {
		if e.ID == "" {
			t.Error("agentRegistry contains an entry with an empty ID")
		}
	}
	// Every skillRegistry entry must have a non-empty ID and description.
	for _, e := range skillRegistry {
		if e.ID == "" {
			t.Error("skillRegistry contains an entry with an empty ID")
		}
		if e.Description == "" {
			t.Errorf("skillRegistry entry %q has no description", e.ID)
		}
	}
	// No duplicate IDs in agentRegistry.
	seen := map[string]bool{}
	for _, e := range agentRegistry {
		if seen[e.ID] {
			t.Errorf("agentRegistry has duplicate ID %q", e.ID)
		}
		seen[e.ID] = true
	}
	// No duplicate IDs in skillRegistry.
	seen = map[string]bool{}
	for _, e := range skillRegistry {
		if seen[e.ID] {
			t.Errorf("skillRegistry has duplicate ID %q", e.ID)
		}
		seen[e.ID] = true
	}
	// Deprecated entries must have a non-nil Deprecated field.
	for _, e := range agentRegistry {
		if e.Status == statusDeprecated && e.Deprecated == nil {
			t.Errorf("agent %q is deprecated but has no deprecation info", e.ID)
		}
	}
	for _, e := range skillRegistry {
		if e.Status == statusDeprecated && e.Deprecated == nil {
			t.Errorf("skill %q is deprecated but has no deprecation info", e.ID)
		}
	}
}

// Source-built Go backends must carry the repository version, otherwise every
// rule they emit is stamped `dev` and the checked-in generated outputs drift
// away from the release version.
func TestGoInstallCommandStampsRepositoryVersionForSourceBuilds(t *testing.T) {
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "dev"
	sourceRoot := resolvedTempDir(t)
	projectRoot := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast","version":"5.19.0"}`)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.26.0\n")
	osExecutableFunc = func() (string, error) {
		return filepath.Join(sourceRoot, "cli", "ballast", "ballast"), nil
	}

	command, err := captureGoInstallCommand(t, projectRoot)
	if err != nil {
		t.Fatalf("unexpected install error: %v", err)
	}

	joined := strings.Join(command, " ")
	if !strings.Contains(joined, "-ldflags") {
		t.Fatalf("expected source build to pass ldflags, got %#v", command)
	}
	if !strings.Contains(joined, "-X main.ballastVersion=5.19.0") {
		t.Fatalf("expected source build to stamp the repository version, got %#v", command)
	}
}

// captureGoInstallCommand runs the Go backend installer with command execution
// stubbed out and returns the argv it would have run. It exercises the real
// goTool.install entry point rather than a detached helper, so a regression in
// the source-build routing shows up here.
func captureGoInstallCommand(t *testing.T, projectRoot string) ([]string, error) {
	t.Helper()
	originalRunCommand := runCommandFunc
	t.Cleanup(func() { runCommandFunc = originalRunCommand })

	var command []string
	runCommandFunc = func(name string, args []string) error {
		command = append([]string{name}, args...)
		return nil
	}

	if goTool.install == nil {
		t.Fatal("expected the Go backend to install through goTool.install")
	}
	err := goTool.install("", projectRoot)
	return command, err
}

func TestGoInstallCommandOmitsStampWhenRepositoryVersionUnknown(t *testing.T) {
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "dev"
	sourceRoot := resolvedTempDir(t)
	projectRoot := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.26.0\n")
	osExecutableFunc = func() (string, error) {
		return filepath.Join(sourceRoot, "cli", "ballast", "ballast"), nil
	}

	command, err := captureGoInstallCommand(t, projectRoot)
	if err != nil {
		t.Fatalf("unexpected install error: %v", err)
	}

	if strings.Contains(strings.Join(command, " "), "-ldflags") {
		t.Fatalf("expected no stamp without a readable repository version, got %#v", command)
	}
}

// A dev wrapper running inside its own source checkout must record the
// repository version in .rulesrc.json. Recording "dev" would put a meaningless
// version into the release commit and into every contributor's config.
func TestRecordedVersionPrefersRepositoryVersionForDevWrapperInSource(t *testing.T) {
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "dev"
	sourceRoot := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast","version":"5.19.0"}`)
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(sourceRoot, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.26.0\n")
	osExecutableFunc = func() (string, error) {
		return filepath.Join(sourceRoot, "cli", "ballast", "ballast"), nil
	}

	if got := resolveRecordedVersion(sourceRoot); got != "5.19.0" {
		t.Fatalf("expected recorded version 5.19.0, got %q", got)
	}
}

func TestRecordedVersionKeepsReleaseVersionForInstalledWrapper(t *testing.T) {
	originalVersion := version
	t.Cleanup(func() { version = originalVersion })

	version = "5.18.3"
	if got := resolveRecordedVersion(resolvedTempDir(t)); got != "5.18.3" {
		t.Fatalf("expected installed wrapper to keep its own version, got %q", got)
	}
}

// Recording the repository version in .rulesrc.json must not push the install
// paths onto the released-backend route. During a release bump the recorded
// version is not published yet, so a dev wrapper in a source checkout has to
// keep building backends from the tree.
func TestDoctorInstallVersionStaysSourceModeForDevWrapperInSource(t *testing.T) {
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "dev"
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast","version":"5.19.0"}`)
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.26.0\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"targets":["claude"],"agents":["linting"],"ballastVersion":"5.19.0"}`)
	osExecutableFunc = func() (string, error) {
		return filepath.Join(root, "cli", "ballast", "ballast"), nil
	}

	if got := desiredDoctorInstallVersion(root); releaseVersion(got) != "" {
		t.Fatalf("expected source mode (no release version), got %q", got)
	}

	resolved, err := resolveInstallCLIVersion(root, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if releaseVersion(resolved) != "" {
		t.Fatalf("expected source mode (no release version), got %q", resolved)
	}
}

func TestDoctorInstallVersionKeepsRecordedReleaseOutsideSourceCheckout(t *testing.T) {
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "5.19.0"
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"targets":["claude"],"agents":["linting"],"ballastVersion":"5.18.3"}`)
	osExecutableFunc = func() (string, error) {
		return filepath.Join(resolvedTempDir(t), "outside-ballast", "ballast"), nil
	}

	if got := desiredDoctorInstallVersion(root); got != "5.18.3" {
		t.Fatalf("expected the recorded release version, got %q", got)
	}
}

// doctor --fix must not persist the wrapper's "dev" build version into
// .rulesrc.json. The install path and the recorded version are separate
// concerns: source mode selects how backends are built, the repository version
// is what gets written down.
func TestDoctorFixPersistsRepositoryVersionInSourceCheckout(t *testing.T) {
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "dev"
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast","version":"5.19.0"}`)
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.26.0\n")
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"targets":["claude"],"agents":["linting"],"ballastVersion":"5.19.0"}`)
	osExecutableFunc = func() (string, error) {
		return filepath.Join(root, "cli", "ballast", "ballast"), nil
	}

	if got := doctorConfigVersionToPersist(root, desiredDoctorInstallVersion(root)); got != "5.19.0" {
		t.Fatalf("expected the repository version to be persisted, got %q", got)
	}
}

func TestDoctorFixPersistsExplicitReleaseVersion(t *testing.T) {
	originalVersion := version
	originalExecutable := osExecutableFunc
	t.Cleanup(func() {
		version = originalVersion
		osExecutableFunc = originalExecutable
	})

	version = "5.19.0"
	root := resolvedTempDir(t)
	osExecutableFunc = func() (string, error) {
		return filepath.Join(resolvedTempDir(t), "outside-ballast", "ballast"), nil
	}

	if got := doctorConfigVersionToPersist(root, "5.18.3"); got != "5.18.3" {
		t.Fatalf("expected the explicit release version, got %q", got)
	}
}

// TestCleanupSingleLanguageManagedSelectionsPreservesFlatRules guards against
// --refresh-config deleting the rules it just installed. Single-language repos
// write a flat rule layout (.claude/rules/publishing.md) while multi-language
// repos write a nested one (.claude/rules/common/publishing.md). The cleanup
// path must expect the layout the backend actually produced.
func TestCleanupSingleLanguageManagedSelectionsPreservesFlatRules(t *testing.T) {
	root := resolvedTempDir(t)
	marker := "<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast) v5.19.0. Do not edit this section. -->\n"
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude"],
  "agents": ["publishing", "linting"],
  "languages": ["typescript"],
  "paths": { "typescript": ["."] }
}`)

	flatRules := []string{
		filepath.Join(root, ".claude", "rules", "publishing.md"),
		filepath.Join(root, ".claude", "rules", "publishing-cli.md"),
		filepath.Join(root, ".claude", "rules", "publishing-libraries.md"),
		filepath.Join(root, ".claude", "rules", "typescript-linting.md"),
	}
	for _, path := range flatRules {
		mustWriteFile(t, path, marker)
	}

	if err := cleanupSingleLanguageManagedSelections(root, language("typescript")); err != nil {
		t.Fatalf("cleanupSingleLanguageManagedSelections returned error: %v", err)
	}

	for _, path := range flatRules {
		if !fileExists(path) {
			t.Fatalf("expected flat single-language rule to survive refresh cleanup: %s", path)
		}
	}
}

// TestCleanupSingleLanguageManagedSelectionsRemovesDeselectedFlatRules keeps the
// cleanup honest: rules for agents no longer selected must still be pruned.
func TestCleanupSingleLanguageManagedSelectionsRemovesDeselectedFlatRules(t *testing.T) {
	root := resolvedTempDir(t)
	marker := "<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast) v5.19.0. Do not edit this section. -->\n"
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude"],
  "agents": ["linting"],
  "languages": ["typescript"],
  "paths": { "typescript": ["."] }
}`)

	kept := filepath.Join(root, ".claude", "rules", "typescript-linting.md")
	stale := filepath.Join(root, ".claude", "rules", "publishing-cli.md")
	mustWriteFile(t, kept, marker)
	mustWriteFile(t, stale, marker)

	if err := cleanupSingleLanguageManagedSelections(root, language("typescript")); err != nil {
		t.Fatalf("cleanupSingleLanguageManagedSelections returned error: %v", err)
	}

	if !fileExists(kept) {
		t.Fatalf("expected selected flat rule to survive: %s", kept)
	}
	if fileExists(stale) {
		t.Fatalf("expected deselected flat rule to be pruned: %s", stale)
	}
}

// TestCleanupNeverOrphansManifestReferencedRules encodes the invariant that
// broke in v5.19.0: whatever the cleanup pass prunes, it must never leave the
// generated manifest pointing at a rule file that no longer exists. An agent
// told to "read and follow" a missing file is worse off than one given no rule
// at all, so this is checked for both rule layouts and both manifest targets.
func TestCleanupNeverOrphansManifestReferencedRules(t *testing.T) {
	marker := "<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast) v5.19.0. Do not edit this section. -->\n"
	config := &monorepoConfig{
		Targets:   []string{"claude", "codex"},
		Agents:    []string{"publishing", "linting", "testing"},
		Languages: []string{"typescript"},
	}

	cases := []struct {
		name   string
		layout ruleLayout
	}{
		{"flat single-language layout", ruleLayoutEither},
		{"nested multi-language layout", ruleLayoutNested},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			for _, target := range config.Targets {
				root := resolvedTempDir(t)
				rulePaths := managedRulePathsForLayout(root, target, config, testCase.layout)
				if len(rulePaths) == 0 {
					t.Fatalf("expected %s layout to produce rule paths", testCase.name)
				}

				manifest := "# Manifest\n\n## Installed agent rules\n\n" +
					ballastManagedSectionNotice + "\n\n"
				for _, rulePath := range rulePaths {
					mustWriteFile(t, rulePath, marker)
					relative, err := filepath.Rel(root, rulePath)
					if err != nil {
						t.Fatalf("relativize %s: %v", rulePath, err)
					}
					manifest += "- `" + filepath.ToSlash(relative) + "` — rule\n"
				}
				mustWriteFile(t, supportFilePath(root, target), manifest)

				if err := removeStaleManagedFilesForLayout(root, target, nil, config, testCase.layout); err != nil {
					t.Fatalf("removeStaleManagedFilesForLayout(%s): %v", target, err)
				}

				for reference := range ballastManagedPathsFromSupportFile(root, target) {
					if !fileExists(reference) {
						t.Fatalf(
							"%s manifest references a rule that cleanup removed: %s",
							target,
							reference,
						)
					}
				}
			}
		})
	}
}

// TestRefreshCleanupNeverOrphansManifestReferencedRules exercises the real
// entry point rather than a helper called with the correct layout. The v5.19.0
// bug was in this wiring: cleanupSingleLanguageManagedSelections asked for the
// nested layout while the single-language backend had written flat files.
func TestRefreshCleanupNeverOrphansManifestReferencedRules(t *testing.T) {
	root := resolvedTempDir(t)
	marker := "<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast) v5.19.0. Do not edit this section. -->\n"
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude"],
  "agents": ["publishing", "linting"],
  "languages": ["typescript"],
  "paths": { "typescript": ["."] }
}`)

	// Exactly what a single-language backend install writes.
	flatRules := []string{
		".claude/rules/publishing.md",
		".claude/rules/publishing-cli.md",
		".claude/rules/publishing-libraries.md",
		".claude/rules/typescript-linting.md",
	}
	manifest := "# CLAUDE.md\n\n## Installed agent rules\n\n" + ballastManagedSectionNotice + "\n\n"
	for _, relative := range flatRules {
		mustWriteFile(t, filepath.Join(root, filepath.FromSlash(relative)), marker)
		manifest += "- `" + relative + "` — rule\n"
	}
	mustWriteFile(t, filepath.Join(root, "CLAUDE.md"), manifest)

	if err := cleanupSingleLanguageManagedSelections(root, language("typescript")); err != nil {
		t.Fatalf("cleanupSingleLanguageManagedSelections returned error: %v", err)
	}

	for reference := range ballastManagedPathsFromSupportFile(root, "claude") {
		if !fileExists(reference) {
			t.Fatalf("CLAUDE.md references a rule that refresh cleanup removed: %s", reference)
		}
	}
}

// TestResolveMonorepoPlanPreservesPublishingProfiles guards the config key that
// scopes which publishing rules reach the always-loaded rule set. The monorepo
// path rebuilt .rulesrc.json from scratch and never carried publishingProfiles
// across, so saving the config silently erased the setting and every publishing
// variant was emitted again on the next run.
func TestResolveMonorepoPlanPreservesPublishingProfiles(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude"],
  "agents": ["publishing"],
  "languages": ["typescript", "go"],
  "paths": { "typescript": ["web"], "go": ["svc"] },
  "publishingProfiles": ["cli", "libraries"],
  "taskSystem": "github",
  "deploymentModel": "none"
}`)

	plan, err := resolveMonorepoPlan(root, []string{"install"})
	if err != nil {
		t.Fatalf("resolveMonorepoPlan returned error: %v", err)
	}
	if plan == nil {
		t.Fatal("expected a monorepo plan for a typescript + go repository")
	}

	got := plan.Config.PublishingProfiles
	if len(got) != 2 || got[0] != "cli" || got[1] != "libraries" {
		t.Fatalf("expected publishingProfiles to survive the plan, got %v", got)
	}

	// The saved config drives cleanup, so scoped profiles must also narrow the
	// set of publishing rules the wrapper considers current.
	paths := managedRulePaths(root, "claude", &plan.Config)
	for _, unwanted := range []string{"publishing-web.md", "publishing-api.md", "publishing-sdks.md", "publishing-apps.md"} {
		for _, path := range paths {
			if filepath.Base(path) == unwanted {
				t.Fatalf("expected %s to be out of scope for profiles %v", unwanted, got)
			}
		}
	}
	for _, wanted := range []string{"publishing.md", "publishing-cli.md", "publishing-libraries.md"} {
		found := false
		for _, path := range paths {
			if filepath.Base(path) == wanted {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected %s to remain in scope for profiles %v", wanted, got)
		}
	}
}

// TestRefreshCleanupPrunesDeploymentRulesWhenModelIsNone covers the inverse of
// the orphan bug: when deploymentModel drops to "none" the backends stop
// emitting publishing-web/publishing-api, so the wrapper's cleanup must stop
// treating them as current. Otherwise they linger on disk, absent from the
// manifest and no longer regenerated.
func TestRefreshCleanupPrunesDeploymentRulesWhenModelIsNone(t *testing.T) {
	root := resolvedTempDir(t)
	marker := "<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast) v5.19.0. Do not edit this section. -->\n"
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets": ["claude"],
  "agents": ["publishing"],
  "languages": ["typescript"],
  "paths": { "typescript": ["."] },
  "deploymentModel": "none"
}`)

	kept := []string{"publishing.md", "publishing-cli.md", "publishing-apps.md", "publishing-libraries.md", "publishing-sdks.md"}
	pruned := []string{"publishing-web.md", "publishing-api.md"}
	for _, name := range append(append([]string{}, kept...), pruned...) {
		mustWriteFile(t, filepath.Join(root, ".claude", "rules", name), marker)
	}

	if err := cleanupSingleLanguageManagedSelections(root, language("typescript")); err != nil {
		t.Fatalf("cleanupSingleLanguageManagedSelections returned error: %v", err)
	}

	for _, name := range kept {
		if !fileExists(filepath.Join(root, ".claude", "rules", name)) {
			t.Fatalf("expected %s to survive with deploymentModel none", name)
		}
	}
	for _, name := range pruned {
		if fileExists(filepath.Join(root, ".claude", "rules", name)) {
			t.Fatalf("expected %s to be pruned with deploymentModel none", name)
		}
	}
}

// TestConfiguredRuleSuffixesHonorDeploymentModel keeps the wrapper's view of the
// current rule set aligned with what the backends emit.
func TestConfiguredRuleSuffixesHonorDeploymentModel(t *testing.T) {
	none := &monorepoConfig{Agents: []string{"publishing"}, DeploymentModel: "none"}
	if got := configuredRuleSuffixesForAgent("publishing", none); slices.Contains(got, "web") || slices.Contains(got, "api") {
		t.Fatalf("deploymentModel none should drop web/api, got %v", got)
	}

	k8s := &monorepoConfig{Agents: []string{"publishing"}, DeploymentModel: "kubernetes"}
	got := configuredRuleSuffixesForAgent("publishing", k8s)
	if !slices.Contains(got, "web") || !slices.Contains(got, "api") {
		t.Fatalf("deploymentModel kubernetes should keep web/api, got %v", got)
	}

	// An explicit profile list wins over the deployment-model default.
	explicit := &monorepoConfig{
		Agents:             []string{"publishing"},
		DeploymentModel:    "none",
		PublishingProfiles: []string{"cli", "web"},
	}
	if got := configuredRuleSuffixesForAgent("publishing", explicit); !slices.Contains(got, "web") {
		t.Fatalf("explicit profiles should keep web, got %v", got)
	}
}

func TestParseCodeReviewerFlag(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		want    string
		wantErr bool
	}{
		{name: "absent", args: []string{"install"}, want: ""},
		{name: "spaced", args: []string{"install", "--code-reviewer", "bosun"}, want: "bosun"},
		{name: "equals", args: []string{"install", "--code-reviewer=Copilot"}, want: "copilot"},
		{name: "skill reference", args: []string{"--code-reviewer=Skill:House-Style"}, want: "skill:house-style"},
		{name: "unknown reviewer", args: []string{"--code-reviewer", "gemini"}, wantErr: true},
		{name: "malformed skill", args: []string{"--code-reviewer", "skill:"}, wantErr: true},
		{name: "missing value", args: []string{"install", "--code-reviewer"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCodeReviewerFlag(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error for %v", tc.args)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStripMonorepoFlagsRemovesCodeReviewerInBothForms(t *testing.T) {
	// The wrapper re-adds a single resolved --code-reviewer, so both spellings
	// must be stripped first or the backend receives it twice.
	got := stripMonorepoFlags([]string{
		"install", "--target", "codex",
		"--code-reviewer", "bosun",
		"--code-reviewer=none",
		"--skill", "github-pr-review-cycle",
	})
	for _, arg := range got {
		if strings.Contains(arg, "code-reviewer") || arg == "bosun" || arg == "none" {
			t.Fatalf("--code-reviewer survived stripping: %v", got)
		}
	}
	if !slices.Contains(got, "--skill") || !slices.Contains(got, "github-pr-review-cycle") {
		t.Fatalf("stripping removed unrelated flags: %v", got)
	}
}

func TestConfigValueExposesCodeReviewer(t *testing.T) {
	if got := configValue(&monorepoConfig{CodeReviewer: "skill:house-style"}, "codeReviewer"); got != "skill:house-style" {
		t.Fatalf("got %q", got)
	}
	if got := configValue(&monorepoConfig{}, "codeReviewer"); got != "" {
		t.Fatalf("an unset reviewer should be empty, got %q", got)
	}
}

func TestReadCodeReviewer(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{name: "valid", body: `{"codeReviewer":"bosun"}`, want: "bosun"},
		{name: "skill reference", body: `{"codeReviewer":"Skill:House-Style"}`, want: "skill:house-style"},
		{name: "absent", body: `{"targets":["codex"]}`, want: ""},
		// An unusable or wrong-typed value must read as unset rather than being
		// passed through to a backend that would reject it.
		{name: "invalid value", body: `{"codeReviewer":"gemini"}`, want: ""},
		{name: "wrong type", body: `{"codeReviewer":false}`, want: ""},
		{name: "malformed json", body: `{`, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, ".rulesrc.json"), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := readCodeReviewer(dir); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	// A missing file is not an error, just an unset reviewer.
	if got := readCodeReviewer(t.TempDir()); got != "" {
		t.Fatalf("missing config should yield an empty reviewer, got %q", got)
	}
}

// The wrapper aborted on a wrong-typed scalar, reporting the config as
// unreadable, because every scalar decoded into a string and one bad value
// failed json.Unmarshal for the whole document. Only that field should drop.
func TestLoadDoctorConfigKeepsEveryOtherFieldWhenAScalarIsWrongTyped(t *testing.T) {
	cases := []struct {
		name  string
		field string
		value string
	}{
		{"codeReviewer as bool", "codeReviewer", "false"},
		{"taskSystem as bool", "taskSystem", "false"},
		{"deploymentModel as number", "deploymentModel", "123"},
		{"ruleProfile as object", "ruleProfile", `{"nested":true}`},
		{"ballastVersion as number", "ballastVersion", "5"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			root := resolvedTempDir(t)
			body := fmt.Sprintf(`{
  "targets":["claude"],
  "agents":["docs"],
  "languages":["go"],
  "paths":{"go":["."]},
  "tools":{"go":["go","gofumpt"]},
  "publishingProfiles":["cli"],
  "ruleProfile":"minimal",
  %q:%s
}`, testCase.field, testCase.value)
			mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), body)

			config, err := loadDoctorConfig(root)
			if err != nil {
				t.Fatalf("a wrong-typed %s must not make the config unreadable: %v", testCase.field, err)
			}
			if config == nil {
				t.Fatalf("expected a config for a wrong-typed %s", testCase.field)
			}
			if len(config.Targets) != 1 || config.Targets[0] != "claude" {
				t.Fatalf("targets did not survive: %+v", config.Targets)
			}
			if len(config.Agents) != 1 || config.Agents[0] != "docs" {
				t.Fatalf("agents did not survive: %+v", config.Agents)
			}
			if len(config.Paths["go"]) != 1 {
				t.Fatalf("paths did not survive: %+v", config.Paths)
			}
			if len(config.Tools["go"]) != 2 {
				t.Fatalf("tools did not survive: %+v", config.Tools)
			}
			if len(config.PublishingProfiles) != 1 || config.PublishingProfiles[0] != "cli" {
				t.Fatalf("publishingProfiles did not survive: %+v", config.PublishingProfiles)
			}
			if testCase.field != "ruleProfile" && config.RuleProfile != "minimal" {
				t.Fatalf("ruleProfile did not survive: %q", config.RuleProfile)
			}
		})
	}
}

// A malformed scalar must not survive a load/save round trip as a corrupt
// value, and must not take the rest of the file with it.
func TestSaveAfterLoadPreservesEveryFieldAroundAWrongTypedScalar(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets":["claude"],
  "agents":["docs"],
  "languages":["go"],
  "paths":{"go":["."]},
  "tools":{"go":["go","gofumpt"]},
  "publishingProfiles":["cli"],
  "ruleProfile":"minimal",
  "codeReviewer":false
}`)

	config, err := loadDoctorConfig(root)
	if err != nil || config == nil {
		t.Fatalf("expected a readable config: %v", err)
	}
	if err := saveMonorepoConfig(root, *config); err != nil {
		t.Fatalf("save failed: %v", err)
	}

	reloaded, err := loadDoctorConfig(root)
	if err != nil || reloaded == nil {
		t.Fatalf("expected the saved config to reload: %v", err)
	}
	if reloaded.RuleProfile != "minimal" {
		t.Fatalf("ruleProfile was lost on save: %q", reloaded.RuleProfile)
	}
	if len(reloaded.PublishingProfiles) != 1 || reloaded.PublishingProfiles[0] != "cli" {
		t.Fatalf("publishingProfiles were lost on save: %+v", reloaded.PublishingProfiles)
	}
	if len(reloaded.Tools["go"]) != 2 {
		t.Fatalf("tools were lost on save: %+v", reloaded.Tools)
	}
	// The unusable value is dropped rather than written back out.
	if reloaded.CodeReviewer != "" {
		t.Fatalf("expected the mistyped reviewer to be dropped, got %q", reloaded.CodeReviewer)
	}
}

// A structurally broken document is still an error: that is a real parse
// failure, not one field the loader can route around.
func TestLoadDoctorConfigStillFailsOnMalformedJSON(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{"targets":["claude",}`)
	if _, err := loadDoctorConfig(root); err == nil {
		t.Fatal("expected malformed JSON to remain an error")
	}
}

func TestTolerantStringReadsOnlyJSONStrings(t *testing.T) {
	cases := map[string]string{
		`"jira"`:     "jira",
		`""`:         "",
		`false`:      "",
		`123`:        "",
		`null`:       "",
		`["claude"]`: "",
		`{"a":"b"}`:  "",
	}
	for raw, want := range cases {
		if got := tolerantString(json.RawMessage(raw)); got != want {
			t.Fatalf("tolerantString(%s) = %q, want %q", raw, got, want)
		}
	}
	if got := tolerantString(nil); got != "" {
		t.Fatalf("a missing field should yield an empty string, got %q", got)
	}
}

// The single-field readers decode their own anonymous structs, so each needs
// the same tolerance independently.
func TestScalarReadersTolerateAWrongTypedValue(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets":["claude"],
  "taskSystem":false,
  "deploymentModel":123,
  "codeReviewer":["bosun"]
}`)
	if got := readTaskSystem(root); got != "" {
		t.Fatalf("expected a wrong-typed taskSystem to read as empty, got %q", got)
	}
	if got := readDeploymentModel(root); got != "" {
		t.Fatalf("expected a wrong-typed deploymentModel to read as empty, got %q", got)
	}
	if got := readCodeReviewer(root); got != "" {
		t.Fatalf("expected a wrong-typed codeReviewer to read as empty, got %q", got)
	}

	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets":["claude"],
  "taskSystem":"jira",
  "deploymentModel":"kubernetes",
  "codeReviewer":"bosun"
}`)
	if got := readTaskSystem(root); got != "jira" {
		t.Fatalf("taskSystem = %q, want jira", got)
	}
	if got := readDeploymentModel(root); got != "kubernetes" {
		t.Fatalf("deploymentModel = %q, want kubernetes", got)
	}
	if got := readCodeReviewer(root); got != "bosun" {
		t.Fatalf("codeReviewer = %q, want bosun", got)
	}
}

// A Git submodule is third-party code. Scanning into one makes the parent
// repository adopt the submodule's language: markcallen/dotfiles tracks dotbot
// as a submodule, and dotbot/pyproject.toml made the dotfiles repo report a
// Python profile it has no first-party claim to.
func TestDetectRepoProfilesIgnoresInitializedSubmodules(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "README.md"), "# dotfiles\n")
	mustWriteFile(t, filepath.Join(root, ".gitmodules"), "[submodule \"dotbot\"]\n\tpath = dotbot\n\turl = https://example.com/dotbot\n")
	// An initialized submodule worktree: .git is a file pointing at the parent's
	// modules directory, not a directory of its own.
	mustWriteFile(t, filepath.Join(root, "dotbot", ".git"), "gitdir: ../.git/modules/dotbot\n")
	mustWriteFile(t, filepath.Join(root, "dotbot", "pyproject.toml"), "[project]\nname='dotbot'\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, profile := range profiles {
		if profile.Language == langPython {
			t.Fatalf("a submodule's pyproject.toml must not select Python for the parent: %+v", profiles)
		}
	}
}

// The gitlink is recorded in .gitmodules whether or not the worktree has been
// populated, so an uninitialized submodule must be skipped the same way.
func TestDetectRepoProfilesIgnoresUninitializedSubmodules(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "README.md"), "# dotfiles\n")
	mustWriteFile(t, filepath.Join(root, ".gitmodules"), "[submodule \"dotbot\"]\n\tpath = dotbot\n\turl = https://example.com/dotbot\n")
	// No .git marker: the checkout exists but was never initialized as a
	// submodule worktree. .gitmodules still declares it as one.
	mustWriteFile(t, filepath.Join(root, "dotbot", "pyproject.toml"), "[project]\nname='dotbot'\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, profile := range profiles {
		if profile.Language == langPython {
			t.Fatalf("an uninitialized submodule must not select Python: %+v", profiles)
		}
	}
}

// Skipping submodules must not suppress the parent's own markers.
func TestDetectRepoProfilesKeepsFirstPartyMarkersAlongsideASubmodule(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".gitmodules"), "[submodule \"dotbot\"]\n\tpath = dotbot\n\turl = https://example.com/dotbot\n")
	mustWriteFile(t, filepath.Join(root, "dotbot", ".git"), "gitdir: ../.git/modules/dotbot\n")
	mustWriteFile(t, filepath.Join(root, "dotbot", "pyproject.toml"), "[project]\nname='dotbot'\n")
	// First-party Python elsewhere in the parent.
	mustWriteFile(t, filepath.Join(root, "tools", "pyproject.toml"), "[project]\nname='mine'\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var pythonPaths []string
	for _, profile := range profiles {
		if profile.Language == langPython {
			pythonPaths = profile.Paths
		}
	}
	if len(pythonPaths) != 1 {
		t.Fatalf("expected exactly the first-party python path, got %+v", pythonPaths)
	}
	if !strings.HasSuffix(pythonPaths[0], "tools") {
		t.Fatalf("expected the parent's own tools directory, got %q", pythonPaths[0])
	}
}

// A nested path under a submodule is still the submodule's.
func TestDetectRepoProfilesIgnoresMarkersNestedInsideASubmodule(t *testing.T) {
	root := resolvedTempDir(t)
	// Deliberately not "vendor", which the walk already skips by name -- that
	// would make this test pass without any submodule handling at all.
	mustWriteFile(t, filepath.Join(root, ".gitmodules"), "[submodule \"external/dep\"]\n\tpath = external/dep\n\turl = https://example.com/dep\n")
	mustWriteFile(t, filepath.Join(root, "external", "dep", ".git"), "gitdir: ../../.git/modules/external/dep\n")
	mustWriteFile(t, filepath.Join(root, "external", "dep", "sub", "go.mod"), "module example.com/dep\n\ngo 1.24\n")

	profiles, err := detectRepoProfiles(root)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, profile := range profiles {
		if profile.Language == langGo {
			t.Fatalf("a marker nested inside a submodule must not select Go: %+v", profiles)
		}
	}
}

// A user who deliberately wants a submodule scanned can opt back in, otherwise
// a vendored checkout they genuinely own has no route into detection.
func TestDetectRepoProfilesScansSubmodulesWhenExplicitlyOptedIn(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".gitmodules"), "[submodule \"dotbot\"]\n\tpath = dotbot\n\turl = https://example.com/dotbot\n")
	mustWriteFile(t, filepath.Join(root, "dotbot", ".git"), "gitdir: ../.git/modules/dotbot\n")
	mustWriteFile(t, filepath.Join(root, "dotbot", "pyproject.toml"), "[project]\nname='dotbot'\n")

	config := &monorepoConfig{Discovery: &discoveryConfig{IncludeSubmodules: true}}
	profiles, skipped, err := detectRepoProfilesReportingSkips(root, config)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(skipped) != 0 {
		t.Fatalf("nothing should be skipped when opted in, got %+v", skipped)
	}
	found := false
	for _, profile := range profiles {
		if profile.Language == langPython {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected Python once submodules are included: %+v", profiles)
	}
}

// An ignored marker must be explainable, otherwise a repository that matches no
// profile gives the user nothing to act on.
func TestDetectRepoProfilesReportsWhichSubmodulesWereSkipped(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".gitmodules"),
		"[submodule \"dotbot\"]\n\tpath = dotbot\n[submodule \"external/dep\"]\n\tpath = external/dep\n")
	mustWriteFile(t, filepath.Join(root, "dotbot", "pyproject.toml"), "[project]\nname='dotbot'\n")
	mustWriteFile(t, filepath.Join(root, "external", "dep", "go.mod"), "module example.com/dep\n\ngo 1.24\n")

	profiles, skipped, err := detectRepoProfilesReportingSkips(root, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(profiles) != 0 {
		t.Fatalf("a repository whose only markers are in submodules has no profile: %+v", profiles)
	}
	if len(skipped) != 2 {
		t.Fatalf("expected both submodules reported, got %+v", skipped)
	}

	lines := skippedSubmoduleReport(skipped)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "dotbot") || !strings.Contains(joined, filepath.Join("external", "dep")) {
		t.Fatalf("report should name each skipped submodule: %q", joined)
	}
	if !strings.Contains(joined, "discovery.includeSubmodules") {
		t.Fatalf("report should name the opt-in: %q", joined)
	}
}

func TestSkippedSubmoduleReportIsEmptyWhenNothingWasSkipped(t *testing.T) {
	if lines := skippedSubmoduleReport(nil); len(lines) != 0 {
		t.Fatalf("expected no report, got %+v", lines)
	}
}

// .gitmodules declares the gitlink; a .git file marks an initialized worktree.
// Either is sufficient, so a submodule added but not yet committed is caught.
func TestIsGitSubmoduleRecognizesBothSignals(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "declared", "keep.txt"), "x")
	mustWriteFile(t, filepath.Join(root, "worktree", ".git"), "gitdir: ../.git/modules/worktree\n")
	mustWriteFile(t, filepath.Join(root, "ordinary", "keep.txt"), "x")

	declared := map[string]bool{"declared": true}
	if !isGitSubmodule(root, filepath.Join(root, "declared"), declared) {
		t.Fatal("a path declared in .gitmodules is a submodule")
	}
	if !isGitSubmodule(root, filepath.Join(root, "worktree"), map[string]bool{}) {
		t.Fatal("a directory whose .git is a file is an initialized submodule worktree")
	}
	if isGitSubmodule(root, filepath.Join(root, "ordinary"), declared) {
		t.Fatal("an ordinary directory is not a submodule")
	}
	if isGitSubmodule(root, root, declared) {
		t.Fatal("the repository root is never its own submodule")
	}
}

func TestGitSubmodulePathsParsesGitmodules(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".gitmodules"), strings.Join([]string{
		"[submodule \"dotbot\"]",
		"\tpath = dotbot",
		"\turl = https://example.com/dotbot",
		"# a comment",
		"[submodule \"nested/dep\"]",
		"\tpath = nested/dep",
		"\turl = https://example.com/dep",
		"\tbranch = main",
	}, "\n"))

	paths := gitSubmodulePaths(root)
	if !paths["dotbot"] {
		t.Fatalf("expected dotbot, got %+v", paths)
	}
	if !paths[filepath.Join("nested", "dep")] {
		t.Fatalf("expected nested/dep, got %+v", paths)
	}
	if len(paths) != 2 {
		t.Fatalf("expected exactly two submodules, got %+v", paths)
	}
}

func TestGitSubmodulePathsIsEmptyWithoutGitmodules(t *testing.T) {
	if paths := gitSubmodulePaths(resolvedTempDir(t)); len(paths) != 0 {
		t.Fatalf("expected no submodules, got %+v", paths)
	}
}

// Git config values may be quoted and may carry inline comments. Treating the
// raw text as a literal path left quotes and comment text in the path, so a
// quoted submodule that also lacks a .git file -- uninitialized, or an old-form
// checkout with a .git directory -- was not recognized and its markers still
// selected profiles for the parent.
func TestParseGitConfigValueHandlesQuotingAndComments(t *testing.T) {
	cases := map[string]string{
		`plain/dep`:                 "plain/dep",
		`  spaced/dep  `:            "spaced/dep",
		`"external/dep"`:            "external/dep",
		`  "external/dep"  `:        "external/dep",
		`vendored # third party`:    "vendored",
		`vendored ; third party`:    "vendored",
		`"with space/dep"`:          "with space/dep",
		`"has#hash/dep"`:            "has#hash/dep",
		`"has;semi/dep"`:            "has;semi/dep",
		`"quoted\"inner"`:           `quoted"inner`,
		`back\\slash`:               `back\slash`,
		`"external/dep" # trailing`: "external/dep",
		``:                          "",
		`# only a comment`:          "",
	}
	for raw, want := range cases {
		if got := parseGitConfigValue(raw); got != want {
			t.Fatalf("parseGitConfigValue(%q) = %q, want %q", raw, got, want)
		}
	}
}

// Quoted and commented entries must be recognized without relying on the
// .git-file fallback, so these fixtures deliberately omit it.
func TestGitSubmodulePathsHandlesQuotedAndCommentedEntries(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".gitmodules"), strings.Join([]string{
		`[submodule "quoted"]`,
		`	path = "external/dep"`,
		`[submodule "commented"]`,
		`	path = vendored # third party`,
		`[submodule "spaced"]`,
		`	path = "with space/dep"`,
	}, "\n"))

	paths := gitSubmodulePaths(root)
	for _, expected := range []string{
		filepath.Join("external", "dep"),
		"vendored",
		filepath.Join("with space", "dep"),
	} {
		if !paths[expected] {
			t.Fatalf("expected %q among %+v", expected, paths)
		}
	}
	if len(paths) != 3 {
		t.Fatalf("expected exactly three submodules, got %+v", paths)
	}
}

// The end-to-end case: a quoted path with no .git file must still be skipped.
func TestDetectRepoProfilesIgnoresQuotedSubmoduleWithoutGitFile(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".gitmodules"),
		"[submodule \"dep\"]\n\tpath = \"external/dep\" # vendored\n")
	// Deliberately no .git marker: only the .gitmodules entry identifies this.
	mustWriteFile(t, filepath.Join(root, "external", "dep", "go.mod"), "module example.com/dep\n\ngo 1.24\n")

	profiles, skipped, err := detectRepoProfilesReportingSkips(root, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, profile := range profiles {
		if profile.Language == langGo {
			t.Fatalf("a quoted submodule path must still be skipped: %+v", profiles)
		}
	}
	if len(skipped) != 1 || skipped[0] != filepath.Join("external", "dep") {
		t.Fatalf("expected the quoted submodule reported, got %+v", skipped)
	}
}

// Detection reporting must not depend on a config existing: a repository with
// no .rulesrc.json is exactly where an unexplained empty result is most likely.
func TestDoctorExplainsSkippedSubmodulesWithoutAConfig(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".gitmodules"), "[submodule \"dotbot\"]\n\tpath = dotbot\n")
	mustWriteFile(t, filepath.Join(root, "dotbot", "pyproject.toml"), "[project]\nname='dotbot'\n")

	output := captureStdout(t, func() {
		printDoctorLanguageDetection(root, nil)
	})
	if !strings.Contains(output, "Language detection:") {
		t.Fatalf("expected a language detection section, got %q", output)
	}
	if !strings.Contains(output, "dotbot") {
		t.Fatalf("expected the skipped submodule named, got %q", output)
	}
	if !strings.Contains(output, "discovery.includeSubmodules") {
		t.Fatalf("expected the opt-in named, got %q", output)
	}
}

func TestDoctorPrintsNoDetectionSectionWithoutSubmodules(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, "go.mod"), "module example.com/mine\n\ngo 1.24\n")

	output := captureStdout(t, func() {
		printDoctorLanguageDetection(root, nil)
	})
	if strings.TrimSpace(output) != "" {
		t.Fatalf("expected no detection section, got %q", output)
	}
}

// The wrapper rebuilds .rulesrc.json from detected profiles on every install.
// Omitting the hook runner there erased a deliberate choice, so the next
// regeneration silently migrated a prek repository back to pre-commit.
func TestWrapperNormalizeHookRunnerAcceptsOnlyKnownRunners(t *testing.T) {
	cases := map[string]string{
		"prek": "prek", "PREK": "prek", "  prek  ": "prek",
		"pre-commit": "pre-commit", "husky": "", "": "", "lefthook": "",
	}
	for input, want := range cases {
		if got := normalizeHookRunner(input); got != want {
			t.Fatalf("normalizeHookRunner(%q) = %q, want %q", input, got, want)
		}
	}
}

// A mistyped runner must drop only itself, as every scalar here must.
func TestLoadDoctorConfigToleratesAWrongTypedHookRunner(t *testing.T) {
	root := resolvedTempDir(t)
	mustWriteFile(t, filepath.Join(root, ".rulesrc.json"), `{
  "targets":["claude"],
  "agents":["git-hooks"],
  "languages":["go"],
  "paths":{"go":["."]},
  "hookRunner":false
}`)
	config, err := loadDoctorConfig(root)
	if err != nil {
		t.Fatalf("a wrong-typed hookRunner must not make the config unreadable: %v", err)
	}
	if config == nil || len(config.Targets) != 1 {
		t.Fatalf("the rest of the config must survive: %+v", config)
	}
	if config.HookRunner != "" {
		t.Fatalf("expected the mistyped runner to be dropped, got %q", config.HookRunner)
	}
}

// ballastSourceCheckout builds the markers isBallastSourceRoot looks for, so a
// dev wrapper resolves the repository version from them.
func ballastSourceCheckout(t *testing.T, root string, repositoryVersion string) {
	t.Helper()
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-typescript", "package.json"),
		fmt.Sprintf(`{"name":"@everydaydevopsio/ballast","version":%q}`, repositoryVersion))
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.26.0\n")
	ballastContent(t, root)
}

func pinnedBackend(t *testing.T, root string, binary string, reportedVersion string) {
	t.Helper()
	localBinary := filepath.Join(root, ".ballast", "bin", binary)
	mustWriteFile(t, localBinary, fmt.Sprintf("#!/usr/bin/env bash\necho %s\n", reportedVersion))
	if err := os.Chmod(localBinary, 0o755); err != nil {
		t.Fatalf("chmod %s: %v", localBinary, err)
	}
}

// A dev wrapper has no release to pin against, so it skipped the version check
// entirely. Inside a source checkout that let a backend from an earlier release
// win over the working tree, and the only symptom was that an agent or skill
// the source had added came back as "Unknown".
func TestEnsureInstalledRebuildsAStalePinnedBackendInsideASourceCheckout(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "dev"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	root := resolvedTempDir(t)
	ballastSourceCheckout(t, root, "5.22.0")
	pinnedBackend(t, root, "ballast-go", "5.21.3")

	withWorkingDir(t, root, func() {
		if err := ensureInstalled(toolConfig{
			binary: "ballast-go",
			installCommand: func(version string, projectRoot string) ([]string, error) {
				return []string{"go", "build", projectRoot}, nil
			},
		}); err != nil {
			t.Fatalf("ensureInstalled returned error: %v", err)
		}
	})

	if len(commands) != 1 {
		t.Fatalf("expected the stale backend to be rebuilt, got %#v", commands)
	}
}

// A backend that already matches the checkout must not be rebuilt on every
// command; that would make every install pay for a build it does not need.
func TestEnsureInstalledKeepsAMatchingPinnedBackendInsideASourceCheckout(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "dev"

	runCommandFunc = func(name string, args []string) error {
		t.Fatalf("a matching backend must not be rebuilt, got %s %s", name, strings.Join(args, " "))
		return nil
	}

	root := resolvedTempDir(t)
	ballastSourceCheckout(t, root, "5.22.0")
	pinnedBackend(t, root, "ballast-go", "5.22.0")

	withWorkingDir(t, root, func() {
		if err := ensureInstalled(toolConfig{
			binary: "ballast-go",
			installCommand: func(version string, projectRoot string) ([]string, error) {
				return []string{"go", "build", projectRoot}, nil
			},
		}); err != nil {
			t.Fatalf("ensureInstalled returned error: %v", err)
		}
	})
}

// An unreadable backend inside a source checkout is also rebuilt: an unknown
// version is no more trustworthy than a wrong one.
func TestEnsureInstalledRebuildsAnUnreadablePinnedBackendInsideASourceCheckout(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "dev"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	root := resolvedTempDir(t)
	ballastSourceCheckout(t, root, "5.22.0")
	// Exits non-zero, so its version cannot be determined.
	localBinary := filepath.Join(root, ".ballast", "bin", "ballast-go")
	mustWriteFile(t, localBinary, "#!/usr/bin/env bash\nexit 1\n")
	if err := os.Chmod(localBinary, 0o755); err != nil {
		t.Fatalf("chmod %s: %v", localBinary, err)
	}

	withWorkingDir(t, root, func() {
		if err := ensureInstalled(toolConfig{
			binary: "ballast-go",
			installCommand: func(version string, projectRoot string) ([]string, error) {
				return []string{"go", "build", projectRoot}, nil
			},
		}); err != nil {
			t.Fatalf("ensureInstalled returned error: %v", err)
		}
	})

	if len(commands) != 1 {
		t.Fatalf("expected an unreadable backend to be rebuilt, got %#v", commands)
	}
}

// Without a readable repository version there is nothing to compare against,
// so the dev wrapper keeps its original permissive behaviour.
func TestEnsureInstalledKeepsPinnedBackendWhenTheCheckoutVersionIsUnreadable(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "dev"

	runCommandFunc = func(name string, args []string) error {
		t.Fatalf("expected no rebuild without a repository version, got %s %s", name, strings.Join(args, " "))
		return nil
	}

	root := resolvedTempDir(t)
	// A source checkout whose package.json carries no version.
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-typescript", "package.json"), `{"name":"@everydaydevopsio/ballast"}`)
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-python", "pyproject.toml"), "[project]\nname='ballast-python'\n")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-go", "go.mod"), "module example.com/ballast-go\n\ngo 1.26.0\n")
	pinnedBackend(t, root, "ballast-go", "5.21.3")

	withWorkingDir(t, root, func() {
		if err := ensureInstalled(toolConfig{
			binary: "ballast-go",
			installCommand: func(version string, projectRoot string) ([]string, error) {
				return []string{"go", "build", projectRoot}, nil
			},
		}); err != nil {
			t.Fatalf("ensureInstalled returned error: %v", err)
		}
	})
}

// A released wrapper whose pinned backend already reports the wrapper's own
// release keeps it. Reinstalling on every command would make each one pay for
// an install it does not need.
func TestEnsureInstalledKeepsAPinnedBackendMatchingTheRelease(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "v5.22.0"

	runCommandFunc = func(name string, args []string) error {
		t.Fatalf("a backend matching the release must not be reinstalled, got %s %s", name, strings.Join(args, " "))
		return nil
	}

	root := resolvedTempDir(t)
	// Reported without the "v" prefix: versions compare normalized.
	pinnedBackend(t, root, "ballast-go", "5.22.0")

	withWorkingDir(t, root, func() {
		if err := ensureInstalled(toolConfig{
			binary: "ballast-go",
			installCommand: func(version string, projectRoot string) ([]string, error) {
				return []string{"go", "install", "example.com/ballast-go@" + version}, nil
			},
		}); err != nil {
			t.Fatalf("ensureInstalled returned error: %v", err)
		}
	})
}

// A released wrapper whose pinned backend cannot report a version reinstalls
// it at the wrapper's release: an unknown version is no more trustworthy than
// a wrong one.
func TestEnsureInstalledReinstallsAnUnreadablePinnedBackendAtTheRelease(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "v5.22.0"

	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}

	root := resolvedTempDir(t)
	// Exits non-zero, so its version cannot be determined.
	localBinary := filepath.Join(root, ".ballast", "bin", "ballast-go")
	mustWriteFile(t, localBinary, "#!/usr/bin/env bash\nexit 1\n")
	if err := os.Chmod(localBinary, 0o755); err != nil {
		t.Fatalf("chmod %s: %v", localBinary, err)
	}

	var output string
	withWorkingDir(t, root, func() {
		output = captureStdout(t, func() {
			if err := ensureInstalled(toolConfig{
				binary: "ballast-go",
				installCommand: func(version string, projectRoot string) ([]string, error) {
					return []string{"go", "install", "example.com/ballast-go@" + version}, nil
				},
			}); err != nil {
				t.Fatalf("ensureInstalled returned error: %v", err)
			}
		})
	})

	if len(commands) != 1 {
		t.Fatalf("expected an unreadable backend to be reinstalled once, got %#v", commands)
	}
	if got := strings.Join(commands[0], " "); !strings.Contains(got, "@v5.22.0") {
		t.Errorf("reinstall did not target the wrapper's release: %s", got)
	}
	if !strings.Contains(output, "Could not determine ballast-go version") || !strings.Contains(output, "Reinstalling to match ballast 5.22.0") {
		t.Errorf("the reinstall reason was not reported: %q", output)
	}
}

// staleTypeScriptBackend installs a TypeScript backend that reports an older
// version, where projectLocalBackendCommand looks for it.
func staleTypeScriptBackend(t *testing.T, root string, reportedVersion string) {
	t.Helper()
	binary := filepath.Join(root, ".ballast", "tools", "typescript", "node_modules", ".bin", "ballast-typescript")
	mustWriteFile(t, binary, fmt.Sprintf("#!/usr/bin/env bash\necho %s\n", reportedVersion))
	if err := os.Chmod(binary, 0o755); err != nil {
		t.Fatalf("chmod %s: %v", binary, err)
	}
}

func TestTypeScriptSourceRecoveryBuildsTheCheckoutBeforeInstalling(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "dev"

	root := resolvedTempDir(t)
	ballastSourceCheckout(t, root, "5.22.0")
	staleTypeScriptBackend(t, root, "5.21.3")
	var commands [][]string
	runCommandFunc = recordingTypeScriptBuild(t, &commands)

	withWorkingDir(t, root, func() {
		if err := ensureInstalled(typeScriptTool); err != nil {
			t.Fatalf("ensureInstalled returned error: %v", err)
		}
	})

	if rest := assertTypeScriptSourceBuild(t, commands, root, root); len(rest) != 0 {
		t.Fatalf("unexpected commands after the install: %v", rest)
	}
}

// A failed build must leave the working backend alone and say why.
func TestTypeScriptSourceRecoveryStopsWhenTheBuildFails(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "dev"

	root := resolvedTempDir(t)
	ballastSourceCheckout(t, root, "5.22.0")
	staleTypeScriptBackend(t, root, "5.21.3")
	var commands [][]string
	runCommandFunc = simulateTypeScriptBuild(t, &commands, errors.New("tsc: error TS2304"), false)

	var err error
	withWorkingDir(t, root, func() { err = ensureInstalled(typeScriptTool) })
	if err == nil || !strings.Contains(err.Error(), "TS2304") {
		t.Fatalf("err = %v, want the build failure", err)
	}
	for _, c := range commands {
		if c[0] == "npm" {
			t.Fatalf("installed after a failed build: %v", c)
		}
	}
}

// A build that reports success but leaves no launcher target would install a
// backend that cannot start. Refuse it.
func TestTypeScriptSourceRecoveryRefusesABuildWithoutItsOutput(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "dev"

	root := resolvedTempDir(t)
	ballastSourceCheckout(t, root, "5.22.0")
	staleTypeScriptBackend(t, root, "5.21.3")
	var commands [][]string
	runCommandFunc = simulateTypeScriptBuild(t, &commands, nil, false)

	var err error
	withWorkingDir(t, root, func() { err = ensureInstalled(typeScriptTool) })
	if err == nil || !strings.Contains(err.Error(), filepath.Join("dist", "cli.js")) {
		t.Fatalf("err = %v, want the missing build output named", err)
	}
	for _, c := range commands {
		if c[0] == "npm" {
			t.Fatalf("installed a checkout with no build output: %v", c)
		}
	}
}

// A released wrapper installs the published package; nothing is built.
func TestTypeScriptReleaseInstallUsesThePublishedPackage(t *testing.T) {
	originalRun := runCommandFunc
	t.Cleanup(func() { runCommandFunc = originalRun })
	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		return nil
	}
	root := resolvedTempDir(t)
	if err := runToolInstall(typeScriptTool, "v5.22.0", root); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"npm", "install", "--prefix", filepath.Join(root, ".ballast", "tools", "typescript"), "@everydaydevopsio/ballast@5.22.0"}}
	if fmt.Sprint(commands) != fmt.Sprint(want) {
		t.Fatalf("commands = %v, want %v", commands, want)
	}
}

func TestTypeScriptSourceRecoveryStopsWhenBuildDependenciesFail(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "dev"

	root := resolvedTempDir(t)
	ballastSourceCheckout(t, root, "5.22.0")
	staleTypeScriptBackend(t, root, "5.21.3")
	var commands [][]string
	runCommandFunc = func(name string, args []string) error {
		commands = append(commands, append([]string{name}, args...))
		if name == "pnpm" && len(args) >= 3 && args[2] == "install" {
			return errors.New("ERR_PNPM_OUTDATED_LOCKFILE")
		}
		return nil
	}

	var err error
	withWorkingDir(t, root, func() { err = ensureInstalled(typeScriptTool) })
	if err == nil || !strings.Contains(err.Error(), "ERR_PNPM_OUTDATED_LOCKFILE") {
		t.Fatalf("err = %v, want the dependency failure", err)
	}
	if len(commands) != 1 {
		t.Fatalf("expected to stop after the failed dependency install, got %v", commands)
	}
}

// Bosun review of 0bb76fc (High): the existing TypeScript backend is usually a
// link into this same checkout, so building in place rewrites the live
// backend before the build is known to succeed. tsc emits even on type errors
// (noEmitOnError is off) and sync:content deletes and replaces content. A
// failed build must leave the checkout's dist/ and content untouched.
func TestAFailedTypeScriptBuildLeavesTheLinkedBackendIntact(t *testing.T) {
	originalRun := runCommandFunc
	originalVersion := version
	t.Cleanup(func() {
		runCommandFunc = originalRun
		version = originalVersion
	})
	version = "dev"

	root := resolvedTempDir(t)
	ballastSourceCheckout(t, root, "5.22.0")
	mustWriteFile(t, filepath.Join(root, "agents", "linting", "content.md"), "agent\n")
	mustWriteFile(t, filepath.Join(root, "skills", "s", "SKILL.md"), "skill\n")
	staleTypeScriptBackend(t, root, "5.21.3")
	pkgDir := filepath.Join(root, "packages", "ballast-typescript")
	// What the linked backend is serving right now.
	mustWriteFile(t, filepath.Join(pkgDir, "dist", "cli.js"), "WORKING\n")
	mustWriteFile(t, filepath.Join(pkgDir, "agents", "linting", "content.md"), "SERVED\n")

	runCommandFunc = func(name string, args []string) error {
		joined := strings.Join(args, " ")
		switch {
		case name == "pnpm" && strings.HasSuffix(joined, "run prepack"):
			// The in-place build: content replaced, broken output emitted.
			mustWriteFile(t, filepath.Join(pkgDir, "agents", "linting", "content.md"), "REPLACED\n")
			mustWriteFile(t, filepath.Join(pkgDir, "dist", "cli.js"), "BROKEN\n")
			return errors.New("tsc: error TS2304")
		case name == "pnpm" && strings.Contains(joined, "exec tsc"):
			out := args[len(args)-1]
			mustWriteFile(t, filepath.Join(out, "cli.js"), "BROKEN\n")
			return errors.New("tsc: error TS2304")
		}
		return nil
	}

	var err error
	withWorkingDir(t, root, func() { err = ensureInstalled(typeScriptTool) })
	if err == nil || !strings.Contains(err.Error(), "TS2304") {
		t.Fatalf("err = %v, want the build failure", err)
	}
	if got, _ := os.ReadFile(filepath.Join(pkgDir, "dist", "cli.js")); string(got) != "WORKING\n" {
		t.Errorf("the linked backend's dist/cli.js became %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(pkgDir, "agents", "linting", "content.md")); string(got) != "SERVED\n" {
		t.Errorf("the linked backend's content became %q", got)
	}
}

// simulateTypeScriptBuild stands in for pnpm and npm in the TypeScript source
// install. It records each command and produces what the real tool would:
// tsc writes dist/cli.js into its --outDir, npm pack writes a tarball into
// --pack-destination, and npm install of a tarball creates the launcher in
// its --prefix. buildErr fails tsc; writeDist=false makes tsc emit nothing.
func simulateTypeScriptBuild(t *testing.T, commands *[][]string, buildErr error, writeDist bool) func(string, []string) error {
	t.Helper()
	return func(name string, args []string) error {
		if commands != nil {
			*commands = append(*commands, append([]string{name}, args...))
		}
		flag := func(f string) string {
			for i := 0; i+1 < len(args); i++ {
				if args[i] == f {
					return args[i+1]
				}
			}
			return ""
		}
		switch {
		case name == "pnpm" && len(args) > 3 && args[2] == "exec" && args[3] == "tsc":
			if buildErr != nil {
				return buildErr
			}
			if writeDist {
				mustWriteFile(t, filepath.Join(flag("--outDir"), "cli.js"), "exports.main = () => 0;\n")
			}
		case name == "npm" && len(args) > 0 && args[0] == "pack":
			mustWriteFile(t, filepath.Join(flag("--pack-destination"), "everydaydevopsio-ballast-0.0.0.tgz"), "tarball")
		case name == "npm" && len(args) > 0 && args[0] == "install" && strings.HasSuffix(args[len(args)-1], ".tgz"):
			launcher := filepath.Join(flag("--prefix"), "node_modules", ".bin", "ballast-typescript")
			mustWriteFile(t, launcher, "#!/usr/bin/env bash\necho built\n")
		}
		return nil
	}
}

func recordingTypeScriptBuild(t *testing.T, commands *[][]string) func(string, []string) error {
	t.Helper()
	return simulateTypeScriptBuild(t, commands, nil, true)
}

// assertTypeScriptSourceBuild checks that a TypeScript source install built in
// isolation -- dependencies, tsc into a staging directory outside the
// checkout, pack, install the tarball -- and that the result was swapped into
// projectRoot's tool directory. It returns the commands after those four.
func assertTypeScriptSourceBuild(t *testing.T, commands [][]string, sourceRoot string, projectRoot string) [][]string {
	t.Helper()
	pkgDir := filepath.Join(sourceRoot, "packages", "ballast-typescript")
	if len(commands) < 4 {
		t.Fatalf("expected the four TypeScript build steps, got %v", commands)
	}
	if got := strings.Join(commands[0], " "); got != "pnpm --dir "+sourceRoot+" install --frozen-lockfile" {
		t.Fatalf("unexpected dependency install: %q", got)
	}
	build := commands[1]
	if len(build) != 7 || strings.Join(build[:6], " ") != "pnpm --dir "+pkgDir+" exec tsc --outDir" {
		t.Fatalf("unexpected build: %v", build)
	}
	if out := build[6]; strings.HasPrefix(out, pkgDir+string(filepath.Separator)) || out == pkgDir {
		t.Fatalf("the build wrote into the checkout: %s", out)
	}
	if commands[2][0] != "npm" || commands[2][1] != "pack" {
		t.Fatalf("expected the staged package to be packed, got %v", commands[2])
	}
	install := commands[3]
	if install[0] != "npm" || install[1] != "install" || !strings.HasSuffix(install[len(install)-1], ".tgz") {
		t.Fatalf("expected the packed tarball to be installed, got %v", install)
	}
	if !fileExists(filepath.Join(projectRoot, ".ballast", "tools", "typescript", "node_modules", ".bin", "ballast-typescript")) {
		t.Fatalf("the built backend was not swapped into %s", filepath.Join(projectRoot, ".ballast", "tools", "typescript"))
	}
	return commands[4:]
}

// ballastContent creates the repo-root agents and skills a TypeScript source
// build stages, as every real checkout has.
func ballastContent(t *testing.T, root string) {
	t.Helper()
	mustWriteFile(t, filepath.Join(root, "agents", "linting", "content.md"), "agent\n")
	mustWriteFile(t, filepath.Join(root, "skills", "example", "SKILL.md"), "skill\n")
	mustWriteFile(t, filepath.Join(root, "packages", "ballast-typescript", "bin", "ballast.js"), "#!/usr/bin/env node\n")
}

func TestDiscoverRepositoryFactsSectionIncludesDeploymentOwner(t *testing.T) {
	section := strings.Join(discoverRepositoryFactsSection(t.TempDir()), "\n")
	want := "- Deployment owner and promotion target: `<team, GitOps repository, and environments, or none>`"
	if !strings.Contains(section, want) {
		t.Fatalf("expected repository facts to include %q, got:\n%s", want, section)
	}
}

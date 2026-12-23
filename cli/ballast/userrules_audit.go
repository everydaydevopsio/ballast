package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// auditUserRules is deliberately read-only. A file on disk proves configuration,
// never that a provider loaded or obeyed it in a session.
func auditUserRules(dir string) int {
	return auditUserRulesWithProviderPaths(dir, true)
}

func auditUserRulesWithProviderPaths(dir string, showProviderPaths bool) int {
	fmt.Printf("User SDLC rules audit (running Ballast %s)\n", normalizeVersion(resolveVersion()))
	names, err := rulesFileNames()
	if err != nil {
		fmt.Println(err)
		return 1
	}
	missing, outdated, drifted := 0, 0, 0
	for _, name := range names {
		path := filepath.Join(dir, name)
		data, readErr := os.ReadFile(path)
		state := "configured"
		switch {
		case errors.Is(readErr, os.ErrNotExist):
			state = "missing"
			missing++
		case readErr != nil:
			state = "inaccessible"
		case !managedRulesFile(data):
			state = "drifted"
			drifted++
		case compareUserSkillVersion(installedRulesVersion(data)) < 0:
			state = "outdated"
			outdated++
		case compareUserSkillVersion(installedRulesVersion(data)) > 0:
			state = "newer"
		}
		fmt.Printf("bundle %s: %s", name, state)
		if readErr == nil && managedRulesFile(data) {
			fmt.Printf(" (version %s)", installedRulesVersion(data))
		}
		fmt.Println()
	}
	referenceIssues := 0
	for _, target := range userSkillTargets {
		path, pathErr := rulesProviderPath(target)
		if pathErr != nil {
			fmt.Printf("%s reference: inaccessible (%v)\n", target, pathErr)
			referenceIssues++
			continue
		}
		data, readErr := os.ReadFile(path)
		state := "configured"
		switch {
		case errors.Is(readErr, os.ErrNotExist):
			state = "missing"
		case readErr != nil:
			state = "inaccessible"
		case legacyDotfilesLink(path):
			state = "outdated (legacy dotfiles link)"
		default:
			_, _, state = rulesBlockState(string(data))
			if state == "configured" && !strings.Contains(string(data), rulesBlock(target, filepath.Join(dir, "AGENTS.md"))) {
				state = "drifted"
			}
		}
		if readErr == nil && rulesReferenceVersion(string(data)) != "" {
			state += " (version " + rulesReferenceVersion(string(data)) + ")"
		}
		if showProviderPaths {
			fmt.Printf("%s reference: %s (%s)\n", target, state, path)
		} else {
			fmt.Printf("%s reference: %s (provider path withheld)\n", target, state)
		}
		if !strings.HasPrefix(state, "configured") {
			referenceIssues++
		}
		if target == "codex" {
			overrideState, override, overrideErr := codexOverrideState()
			switch {
			case overrideState == "shadowing":
				if showProviderPaths {
					fmt.Printf("codex discoverability: shadowed (AGENTS.override.md takes precedence; integrate the shared reference manually: %s)\n", override)
				} else {
					fmt.Println("codex discoverability: shadowed (AGENTS.override.md takes precedence; integrate the shared reference manually; provider path withheld)")
				}
				referenceIssues++
			case overrideState == "referenced":
				if showProviderPaths {
					fmt.Printf("codex discoverability: unknown (AGENTS.override.md takes precedence; provider loading unverified: %s)\n", override)
				} else {
					fmt.Println("codex discoverability: unknown (AGENTS.override.md takes precedence; provider loading unverified; provider path withheld)")
				}
			case overrideErr != nil || overrideState == "inaccessible":
				fmt.Println("codex discoverability: unknown (AGENTS.override.md inaccessible)")
				referenceIssues++
			}
		}
	}
	fmt.Println("observed-compliance: unknown (no live provider session evidence)")
	if missing+outdated+drifted+referenceIssues > 0 {
		fmt.Println("remediation: review ballast user-rules install; preserve edited files and resolve drift before update")
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Printf("project: unknown (%v)\n", err)
		return 0
	}
	configPath := filepath.Join(cwd, ".rulesrc.json")
	configData, err := readProjectFile(configPath, 1024*1024)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Println("project: generic (no Ballast project config)")
		auditProjectSecurity(cwd, false, nil)
		return 0
	}
	if err != nil {
		fmt.Printf("project: inaccessible (%v)\n", err)
		return 0
	}
	var config map[string]any
	if err := json.Unmarshal(configData, &config); err != nil {
		fmt.Printf("project: drifted (.rulesrc.json: %v)\n", err)
		return 0
	}
	fmt.Println("project: Ballast configured (.rulesrc.json)")
	targetValues, ok := config["targets"].([]any)
	if !ok {
		fmt.Println("project targets: unknown (missing or invalid targets configuration)")
		auditProjectSecurity(cwd, true, nil)
		return 0
	}
	var targets []string
	for _, value := range targetValues {
		target, valid := value.(string)
		if !valid || !slices.Contains(supportedTargets, target) {
			fmt.Println("project targets: unknown (unsupported target in configuration)")
			auditProjectSecurity(cwd, true, nil)
			return 0
		}
		if !slices.Contains(targets, target) {
			targets = append(targets, target)
		}
	}
	for _, target := range targets {
		path := targetRulesRoot(cwd, target)
		if target == "claude" || target == "codex" || target == "gemini" {
			path = supportFilePath(cwd, target)
		}
		state := "configured"
		info, err := os.Stat(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			state = "missing"
		case err != nil:
			state = "inaccessible"
		case target == "cursor" || target == "opencode":
			if !info.IsDir() {
				state = "inaccessible"
			} else if found, walkErr := hasProjectRule(path, target); walkErr != nil {
				state = "inaccessible"
			} else if !found {
				state = "missing"
			}
		case !info.Mode().IsRegular():
			state = "inaccessible"
		default:
			if _, err := readProjectFile(path, 1024*1024); err != nil {
				state = "inaccessible"
			}
		}
		rel, _ := filepath.Rel(cwd, path)
		fmt.Printf("project %s guidance: %s (%s)\n", target, state, rel)
	}
	auditProjectSecurity(cwd, true, targets)
	return 0
}

func hasProjectRule(root, target string) (bool, error) {
	found := false
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if found {
			return filepath.SkipAll
		}
		if entry.IsDir() {
			if target == "opencode" && filepath.Base(path) == "skills" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, targetRuleExtension(target)) {
			if _, err := readProjectFile(path, 1024*1024); err != nil {
				return fmt.Errorf("unreadable project rule: %w", err)
			}
			found = true
		}
		return nil
	})
	return found, err
}

func auditProjectSecurity(cwd string, ballastConfigured bool, targets []string) {
	paths := []string{"SECURITY.md", ".github/SECURITY.md", "docs/security.md"}
	if !ballastConfigured {
		paths = append(paths, "AGENTS.md", "CLAUDE.md", "GEMINI.md")
	}
	if ballastConfigured {
		for _, target := range targets {
			if target == "claude" || target == "codex" || target == "gemini" {
				rel, _ := filepath.Rel(cwd, supportFilePath(cwd, target))
				paths = append(paths, rel)
			}
			root, _ := filepath.Rel(cwd, targetRulesRoot(cwd, target))
			_ = filepath.WalkDir(filepath.Join(cwd, root), func(path string, entry os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if entry != nil && entry.IsDir() && target == "opencode" && filepath.Base(path) == "skills" {
					return filepath.SkipDir
				}
				if entry != nil && !entry.IsDir() && strings.HasSuffix(path, targetRuleExtension(target)) && len(paths) < 200 {
					rel, err := filepath.Rel(cwd, path)
					if err == nil {
						paths = append(paths, rel)
					}
				}
				return nil
			})
		}
	}
	type evidence struct{ path, content string }
	var sources []evidence
	for _, path := range paths {
		data, err := readProjectFile(filepath.Join(cwd, path), 1024*1024)
		if err != nil {
			continue
		}
		sources = append(sources, evidence{path, strings.ToLower(string(data))})
	}
	if len(sources) == 0 && !ballastConfigured {
		fmt.Println("project security mapping: unknown (no project guidance; assess applicable risks)")
		return
	}
	categories := []struct {
		name  string
		terms []string
	}{
		{"risk and threat model", []string{"threat", "risk assessment"}},
		{"trust boundaries and input", []string{"trust boundary", "trust boundaries", "input validat"}},
		{"authentication and authorization", []string{"authentication", "authorization", "authn", "authz"}},
		{"least privilege and secrets", []string{"least privilege", "secret"}},
		{"supply chain and provenance", []string{"provenance", "supply chain", "dependency scan", "sbom"}},
		{"security testing and review", []string{"security test", "security review"}},
		{"deployment rollback", []string{"rollback", "recovery"}},
		{"vulnerability monitoring", []string{"vulnerability", "monitoring"}},
		{"safe telemetry", []string{"telemetry", "redact"}},
	}
	covered := 0
	for _, category := range categories {
		foundPath := ""
		for _, source := range sources {
			for _, term := range category.terms {
				if strings.Contains(source.content, term) {
					foundPath = source.path
					break
				}
			}
			if foundPath != "" {
				break
			}
		}
		if foundPath != "" {
			covered++
			fmt.Printf("project security %s: guidance found (%s); concrete control unknown\n", category.name, foundPath)
		} else {
			fmt.Printf("project security %s: unmapped or not applicable; assess risk\n", category.name)
		}
	}
	state := "partial"
	if covered == 0 {
		state = "missing"
	}
	if covered == len(categories) {
		state = "documented"
	}
	fmt.Printf("project security mapping: %s (%d/%d topics); control effectiveness unknown until checks are observed\n", state, covered, len(categories))
	fmt.Println("project check results: unknown (read-only audit did not execute tests or CI)")
}

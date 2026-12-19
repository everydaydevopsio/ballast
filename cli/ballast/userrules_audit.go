package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// auditUserRules is deliberately read-only. A file on disk proves configuration,
// never that a provider loaded or obeyed it in a session.
func auditUserRules(dir string) int {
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
		fmt.Printf("%s reference: %s (%s)\n", target, state, path)
		if !strings.HasPrefix(state, "configured") {
			referenceIssues++
		}
		if target == "codex" {
			override := filepath.Join(filepath.Dir(path), "AGENTS.override.md")
			if info, err := os.Stat(override); err == nil && info.Size() > 0 {
				fmt.Printf("codex discoverability: unknown (AGENTS.override.md takes precedence: %s)\n", override)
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
	configData, err := os.ReadFile(configPath)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Println("project: generic (no Ballast project config)")
		auditProjectSecurity(cwd, false)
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
	for _, target := range []struct{ name, file string }{{"codex", "AGENTS.md"}, {"claude", "CLAUDE.md"}} {
		path := filepath.Join(cwd, target.file)
		if _, err := os.ReadFile(path); errors.Is(err, os.ErrNotExist) {
			fmt.Printf("project %s guidance: missing (%s)\n", target.name, target.file)
		} else if err != nil {
			fmt.Printf("project %s guidance: inaccessible (%v)\n", target.name, err)
		} else {
			fmt.Printf("project %s guidance: configured (%s)\n", target.name, target.file)
		}
	}
	auditProjectSecurity(cwd, true)
	return 0
}

func auditProjectSecurity(cwd string, ballastConfigured bool) {
	paths := []string{"SECURITY.md", ".github/SECURITY.md", "docs/security.md", "AGENTS.md", "CLAUDE.md"}
	if ballastConfigured {
		for _, root := range []string{".codex/rules", ".claude/rules"} {
			_ = filepath.WalkDir(filepath.Join(cwd, root), func(path string, entry os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if !entry.IsDir() && strings.HasSuffix(path, ".md") && len(paths) < 200 {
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
		info, err := os.Stat(filepath.Join(cwd, path))
		if err != nil || info.Size() > 1<<20 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(cwd, path))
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
		{"trust boundaries and input", []string{"trust boundary", "input validat"}},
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

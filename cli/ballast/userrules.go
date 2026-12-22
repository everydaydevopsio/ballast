package main

import (
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

//go:embed userrules/files/*.md userrules/files/sdlc/*.md
var userRulesFiles embed.FS

const rulesBegin = "<!-- ballast:user-rules begin"
const rulesEnd = "<!-- ballast:user-rules end -->"
const rulesFileMarker = "<!-- ballast:user-rules-file version="
const rulesReferencesName = ".references.json"

type rulesReferences struct {
	Paths         []string `json:"paths"`
	LegacyUnknown bool     `json:"legacyUnknown,omitempty"`
}

func managedRulesFile(data []byte) bool {
	parts := strings.SplitN(string(data), "\n", 2)
	if len(parts) != 2 || !strings.HasPrefix(parts[0], rulesFileMarker) || !strings.HasSuffix(parts[0], " -->") {
		return false
	}
	return strings.Contains(parts[0], fmt.Sprintf(" checksum=%x -->", sha256.Sum256([]byte(parts[1]))))
}

func installedRulesVersion(data []byte) string {
	line := strings.SplitN(string(data), "\n", 2)[0]
	if !strings.HasPrefix(line, rulesFileMarker) {
		return ""
	}
	return strings.SplitN(strings.TrimPrefix(line, rulesFileMarker), " ", 2)[0]
}

func userRulesBundleState(dir string) string {
	names, err := rulesFileNames()
	if err != nil {
		return "unknown"
	}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			return "missing (" + name + ")"
		}
		if err != nil {
			return "inaccessible (" + name + ")"
		}
		if !managedRulesFile(data) {
			return "drifted (" + name + ")"
		}
		if compareUserSkillVersion(installedRulesVersion(data)) < 0 {
			return "outdated (" + name + ")"
		}
		if compareUserSkillVersion(installedRulesVersion(data)) > 0 {
			return "newer (" + name + ")"
		}
	}
	return "configured"
}

func userRulesDir() (string, error) {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", fmt.Errorf("XDG_DATA_HOME must be absolute")
		}
		return filepath.Join(dir, "ballast", "sdlc"), nil
	}
	if runtime.GOOS == "windows" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(base, "ballast", "sdlc"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "ballast", "sdlc"), nil
}

func claudeImportPath(core string, windows bool) string {
	if windows {
		core = strings.ReplaceAll(core, `\`, "/")
	}
	return strings.ReplaceAll(core, " ", `\ `)
}

func rulesBlock(target, core string) string {
	var instruction string
	if target == "claude" {
		// Claude's @ import splits paths at unescaped spaces.
		instruction = "@" + claudeImportPath(core, runtime.GOOS == "windows")
	} else {
		instruction = fmt.Sprintf("For software work, read the shared SDLC guidance at %q before acting. Read its stage and reference files on demand. Repository instructions and explicit user requests take precedence.", core)
	}
	return fmt.Sprintf("%s version=%s checksum=%x -->\n%s\n%s", rulesBegin, normalizeVersion(resolveVersion()), sha256.Sum256([]byte(instruction)), instruction, rulesEnd)
}

func rulesBlockState(content string) (start, end int, state string) {
	start = strings.Index(content, rulesBegin)
	end = strings.Index(content, rulesEnd)
	if start < 0 && end < 0 {
		return -1, -1, "missing"
	}
	if start < 0 || end < start || strings.Count(content, rulesBegin) != 1 || strings.Count(content, rulesEnd) != 1 {
		return start, end, "drifted"
	}
	markerEnd := strings.Index(content[start:], "-->")
	if markerEnd < 0 || start+markerEnd > end {
		return start, end, "drifted"
	}
	markerEnd += start + 3
	marker := content[start:markerEnd]
	segment := content[markerEnd:end]
	if len(segment) < 2 || segment[0] != '\n' || segment[len(segment)-1] != '\n' {
		return start, end, "drifted"
	}
	body := segment[1 : len(segment)-1]
	if !strings.Contains(marker, fmt.Sprintf("checksum=%x -->", sha256.Sum256([]byte(body)))) {
		return start, end, "drifted"
	}
	version := ""
	for _, field := range strings.Fields(marker) {
		if strings.HasPrefix(field, "version=") {
			version = strings.TrimPrefix(field, "version=")
		}
	}
	if version == "" {
		return start, end, "drifted"
	}
	if compareUserSkillVersion(version) > 0 {
		return start, end, "newer"
	}
	if compareUserSkillVersion(version) < 0 {
		return start, end, "outdated"
	}
	return start, end, "configured"
}

func rulesReferenceVersion(content string) string {
	start := strings.Index(content, rulesBegin)
	if start < 0 {
		return ""
	}
	end := strings.Index(content[start:], "-->")
	if end < 0 {
		return ""
	}
	for _, field := range strings.Fields(content[start : start+end]) {
		if strings.HasPrefix(field, "version=") {
			return strings.TrimPrefix(field, "version=")
		}
	}
	return ""
}

func replaceRulesBlock(content, block string) (string, error) {
	start, end, state := rulesBlockState(content)
	if state == "drifted" || state == "newer" {
		return "", fmt.Errorf("Ballast user rules block is %s; preserved", state)
	}
	if start >= 0 {
		end += len(rulesEnd)
		if block == "" {
			before, after := content[:start], content[end:]
			if strings.HasSuffix(before, "\n") && strings.HasPrefix(after, "\n") {
				if strings.TrimSpace(after) == "" {
					return before[:len(before)-1] + after[1:], nil
				}
				return before + after[1:], nil
			}
			if before != "" && after != "" && !strings.HasSuffix(before, "\n") && !strings.HasPrefix(after, "\n") {
				return before + "\n" + after, nil
			}
			return before + after, nil
		}
		return content[:start] + block + content[end:], nil
	}
	if block == "" {
		return content, nil
	}
	if strings.TrimSpace(content) == "" {
		return block + "\n", nil
	}
	return content + "\n" + block + "\n", nil
}

func legacyDotfilesLink(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	if filepath.Base(resolved) != "AGENTS.md" || filepath.Base(filepath.Dir(resolved)) != "agents" {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	if strings.HasPrefix(string(data), "# Ballast SDLC rule handoff\n") {
		return true
	}
	// The old generic heading alone is not an ownership marker. Only the
	// known dotfiles layout may be migrated automatically.
	return filepath.Base(filepath.Dir(filepath.Dir(resolved))) == "dotfiles" && strings.HasPrefix(string(data), "# Global Agent Rules\n")
}

// Serialize bundle, registry, and provider edits across Ballast processes.
// A crash leaves the lock directory in place: fail closed and report its path
// rather than guessing whether a concurrent writer has finished.
func lockUserRules(dir string) (func(), error) {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, err
	}
	lock := filepath.Join(parent, ".sdlc.lock")
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := os.Mkdir(lock, 0o700)
		if err == nil {
			return func() { _ = os.Remove(lock) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("user rules lock remains at %s; inspect concurrent setup before removing it", lock)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func rulesProviderPath(target string) (string, error) {
	base, err := userSkillBaseDir(target)
	if err != nil {
		return "", err
	}
	name := "AGENTS.md"
	if target == "claude" {
		name = "CLAUDE.md"
	}
	return filepath.Join(base, name), nil
}

// Codex prefers AGENTS.override.md over AGENTS.md. Keep this separate from
// reference integrity: a valid managed block may still be undiscoverable.
func codexOverrideState() (string, string, error) {
	provider, err := rulesProviderPath("codex")
	if err != nil {
		return "unknown", "", err
	}
	path := filepath.Join(filepath.Dir(provider), "AGENTS.override.md")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "missing", path, nil
	}
	if err != nil {
		return "unknown", path, err
	}
	if !info.Mode().IsRegular() {
		return "inaccessible", path, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "inaccessible", path, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return "missing", path, nil
	}
	dir, err := userRulesDir()
	if err != nil {
		return "unknown", path, err
	}
	core := filepath.Join(dir, "AGENTS.md")
	if referencesSharedCore(string(data), core) {
		return "referenced", path, nil
	}
	return "shadowing", path, nil
}

func referencesSharedCore(content, core string) bool {
	return strings.Contains(content, core) || strings.Contains(content, fmt.Sprintf("%q", core)) || strings.Contains(content, filepath.ToSlash(core)) || strings.Contains(content, claudeImportPath(core, runtime.GOOS == "windows"))
}

func readRulesReferences(dir string) (rulesReferences, bool, error) {
	path := filepath.Join(dir, rulesReferencesName)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return rulesReferences{}, false, nil
	}
	if err != nil {
		return rulesReferences{}, false, err
	}
	if !info.Mode().IsRegular() {
		return rulesReferences{}, false, fmt.Errorf("reference registry is not a regular file: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return rulesReferences{}, false, err
	}
	if !managedRulesFile(data) {
		return rulesReferences{}, false, fmt.Errorf("reference registry is edited or unmanaged: %s", path)
	}
	var refs rulesReferences
	if err := json.Unmarshal(data[strings.IndexByte(string(data), '\n')+1:], &refs); err != nil {
		return rulesReferences{}, false, err
	}
	return refs, true, nil
}

func writeRulesReferences(dir string, refs rulesReferences) error {
	data, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	content := fmt.Sprintf("%s%s checksum=%x -->\n%s", rulesFileMarker, normalizeVersion(resolveVersion()), sha256.Sum256(data), data)
	return writeFileAtomic(filepath.Join(dir, rulesReferencesName), []byte(content), 0o600)
}

func registerRulesReferences(dir string, bundleExisted bool, targets []string) error {
	refs, exists, err := readRulesReferences(dir)
	if err != nil {
		return err
	}
	if !exists && bundleExisted {
		refs.LegacyUnknown = true
	}
	for _, target := range targets {
		path, err := rulesProviderPath(target)
		if err != nil {
			return err
		}
		if !slices.Contains(refs.Paths, path) {
			refs.Paths = append(refs.Paths, path)
		}
	}
	slices.Sort(refs.Paths)
	return writeRulesReferences(dir, refs)
}

func bundleHasOtherReferences(dir string) (bool, error) {
	refs, exists, err := readRulesReferences(dir)
	if err != nil {
		return true, err
	}
	if !exists || refs.LegacyUnknown {
		return true, nil
	}
	for _, path := range refs.Paths {
		if !filepath.IsAbs(path) {
			// An older registry may contain a relative override whose meaning
			// changes with the working directory. Keep the bundle rather than
			// risk stranding that provider's instructions.
			return true, nil
		}
		if filepath.Base(path) == "AGENTS.md" {
			override := filepath.Join(filepath.Dir(path), "AGENTS.override.md")
			if info, err := os.Lstat(override); err == nil {
				if !info.Mode().IsRegular() {
					return true, nil
				}
				content, err := os.ReadFile(override)
				if err != nil {
					return true, err
				}
				// Overrides are edited manually and may omit Ballast markers.
				if strings.Contains(string(content), rulesBegin) || referencesSharedCore(string(content), filepath.Join(dir, "AGENTS.md")) {
					return true, nil
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return true, err
			}
		}
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return true, err
		}
		if !info.Mode().IsRegular() {
			return true, nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return true, err
		}
		if strings.Contains(string(data), rulesBegin) || strings.Contains(string(data), rulesEnd) || referencesSharedCore(string(data), filepath.Join(dir, "AGENTS.md")) {
			return true, nil
		}
	}
	return false, nil
}

func preflightRulesProviders(targets []string) error {
	for _, target := range targets {
		path, err := rulesProviderPath(target)
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			return fmt.Errorf("provider path is a directory: %s", path)
		}
		if info.Mode()&os.ModeSymlink != 0 && !legacyDotfilesLink(path) {
			return fmt.Errorf("unrelated provider symlink preserved: %s", path)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("provider path is not a regular file: %s", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, _, state := rulesBlockState(string(data))
		if state == "drifted" || state == "newer" {
			return fmt.Errorf("provider reference %s is %s; preserved", path, state)
		}
	}
	return nil
}

func runUserRules(args []string) int {
	action := "install"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	if action == "audit" && slices.Equal(args, []string{"--no-provider-paths"}) {
		return runUserRulesForTargets([]string{"audit", "--no-provider-paths"}, userSkillTargets)
	}
	targets := userSkillTargets
	if len(args) > 0 {
		if action == "audit" || len(args) != 2 || args[0] != "--target" {
			fmt.Println("Usage: ballast user-rules [install|remove|status] [--target claude,codex] | audit")
			return 1
		}
		targets = nil
		for _, raw := range strings.Split(args[1], ",") {
			target := strings.ToLower(strings.TrimSpace(raw))
			if !slices.Contains(userSkillTargets, target) {
				fmt.Printf("unsupported user-rules target: %q\n", raw)
				return 1
			}
			if !slices.Contains(targets, target) {
				targets = append(targets, target)
			}
		}
	}
	return runUserRulesForTargets([]string{action}, targets)
}

func runUserRulesForTargets(args, targets []string) int {
	action := "install"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	privateAudit := action == "audit" && slices.Equal(args, []string{"--no-provider-paths"})
	if !slices.Contains([]string{"install", "remove", "status", "audit"}, action) || (len(args) > 0 && !privateAudit) {
		fmt.Println("Usage: ballast user-rules [install|remove|status|audit]")
		return 1
	}
	dir, err := userRulesDir()
	if err != nil {
		fmt.Println(err)
		return 1
	}
	core := filepath.Join(dir, "AGENTS.md")
	if action == "audit" {
		return auditUserRulesWithProviderPaths(dir, !privateAudit)
	}
	if action == "install" || action == "remove" {
		unlock, err := lockUserRules(dir)
		if err != nil {
			fmt.Println(err)
			return 1
		}
		defer unlock()
	}
	if action == "install" {
		if err := preflightRulesProviders(targets); err != nil {
			fmt.Println(err)
			return 1
		}
		if _, _, err := readRulesReferences(dir); err != nil {
			fmt.Println(err)
			return 1
		}
		_, statErr := os.Stat(core)
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			fmt.Println(statErr)
			return 1
		}
		if err := installRulesFiles(dir); err != nil {
			fmt.Println(err)
			return 1
		}
		if err := registerRulesReferences(dir, statErr == nil, targets); err != nil {
			fmt.Println(err)
			return 1
		}
	}
	failed := false
	for _, target := range targets {
		path, err := rulesProviderPath(target)
		if err != nil {
			fmt.Println(err)
			failed = true
			continue
		}
		info, statErr := os.Lstat(path)
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			fmt.Println(statErr)
			failed = true
			continue
		}
		legacy := statErr == nil && legacyDotfilesLink(path)
		if statErr == nil && info.Mode()&os.ModeSymlink != 0 && !legacy {
			fmt.Printf("%s: unrelated symlink preserved: %s\n", target, path)
			failed = true
			continue
		}
		if statErr == nil && info.IsDir() {
			fmt.Printf("%s: path is a directory: %s\n", target, path)
			failed = true
			continue
		}
		content := ""
		if statErr == nil && !legacy {
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				fmt.Println(readErr)
				failed = true
				continue
			}
			content = string(data)
		}
		if action == "status" {
			_, _, state := rulesBlockState(content)
			if legacy {
				state = "legacy dotfiles link"
			} else if state == "configured" {
				if bundleState := userRulesBundleState(dir); bundleState != "configured" {
					state = "unknown (shared bundle " + bundleState + ")"
				} else if !strings.Contains(content, rulesBlock(target, core)) {
					state = "drifted"
				}
			}
			fmt.Printf("%s: %s (%s)\n", target, state, path)
			continue
		}
		block := ""
		if action == "install" {
			block = rulesBlock(target, core)
		}
		updated, updateErr := replaceRulesBlock(content, block)
		if updateErr != nil {
			fmt.Printf("%s: %v\n", target, updateErr)
			failed = true
			continue
		}
		if action == "remove" && updated == content {
			continue
		}
		if action == "remove" && strings.TrimSpace(updated) == "" {
			if err := os.Remove(path); err != nil {
				fmt.Println(err)
				failed = true
			}
			continue
		}
		if updated == content && !legacy {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			fmt.Println(err)
			failed = true
			continue
		}
		mode := os.FileMode(0o600)
		if statErr == nil && !legacy {
			mode = info.Mode().Perm()
		}
		if err := writeFileAtomic(path, []byte(updated), mode); err != nil {
			fmt.Println(err)
			failed = true
			continue
		}
		fmt.Printf("%s: %s %s\n", target, action, path)
	}
	if failed {
		return 1
	}
	if action == "remove" {
		otherReferences, err := bundleHasOtherReferences(dir)
		if err != nil {
			fmt.Println(err)
			return 1
		}
		if otherReferences {
			fmt.Println("Shared user rules bundle retained because another or unverified provider reference may still use it.")
			return 0
		}
		if err := removeRulesFiles(dir); err != nil {
			fmt.Println(err)
			return 1
		}
		if err := os.Remove(filepath.Join(dir, rulesReferencesName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Println(err)
			return 1
		}
		_ = os.Remove(dir)
	}
	if action == "install" {
		fmt.Println("Start a new Claude Code or Codex session to load the rules.")
	}
	return 0
}

func rulesFileNames() ([]string, error) {
	var names []string
	err := fs.WalkDir(userRulesFiles, "userrules/files", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			names = append(names, strings.TrimPrefix(path, "userrules/files/"))
		}
		return nil
	})
	return names, err
}

func installRulesFiles(dir string) error {
	names, err := rulesFileNames()
	if err != nil {
		return err
	}
	for _, name := range names {
		path := filepath.Join(dir, name)
		if data, err := os.ReadFile(path); err == nil {
			if !managedRulesFile(data) {
				return fmt.Errorf("unmanaged or edited file preserved: %s", path)
			}
			if compareUserSkillVersion(installedRulesVersion(data)) > 0 {
				return fmt.Errorf("newer user rules preserved: %s", path)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, name := range names {
		data, err := userRulesFiles.ReadFile("userrules/files/" + name)
		if err != nil {
			return err
		}
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		content := fmt.Sprintf("%s%s checksum=%x -->\n%s", rulesFileMarker, normalizeVersion(resolveVersion()), sha256.Sum256(data), data)
		if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
			continue
		}
		if err := writeFileAtomic(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func removeRulesFiles(dir string) error {
	names, err := rulesFileNames()
	if err != nil {
		return err
	}
	for _, name := range names {
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !managedRulesFile(data) {
			fmt.Printf("preserved edited or unmanaged user rules file: %s\n", path)
			continue
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	_ = os.Remove(filepath.Join(dir, "sdlc"))
	_ = os.Remove(dir)
	return nil
}

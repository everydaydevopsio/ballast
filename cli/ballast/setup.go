package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// setup is the user-space bootstrap. Repository installation remains a
// separate operation, available through the Ballast skill and MCP tools.
func runSetup(args []string) int {
	status, noMCP, requested, err := parseSetupArgs(args)
	if err != nil {
		fmt.Println(err)
		fmt.Println("Usage: ballast setup [--status] [--target claude,codex] [--no-mcp]")
		return 1
	}
	executable, err := os.Executable()
	if err != nil {
		fmt.Println(err)
		return 1
	}
	launcher, launcherErr := stableMCPLauncher(executable)
	failures, found := 0, 0
	for _, target := range requested {
		cli, err := exec.LookPath(target)
		if err != nil {
			fmt.Printf("%s: skipped (agent CLI not found)\n", target)
			continue
		}
		found++
		if err := validateSetupHome(target); err != nil {
			fmt.Printf("%s: %v\n", target, err)
			failures++
			continue
		}
		fmt.Printf("%s: detected (%s)\n", target, cli)
		if status {
			printSetupStatus(target, cli, launcher, launcherErr)
			continue
		}
		if code := runUserRulesForTargets([]string{"install"}, []string{target}); code != 0 {
			fmt.Printf("%s: SDLC rules failed; other setup steps skipped for this agent\n", target)
			failures++
			continue
		}
		if target == "codex" {
			state, _, overrideErr := codexOverrideState()
			if state == "shadowing" {
				fmt.Println("codex: AGENTS.override.md shadows the installed SDLC reference; integrate it manually before claiming guidance is loaded")
				failures++
			} else if overrideErr != nil || state == "inaccessible" {
				fmt.Println("codex: AGENTS.override.md is inaccessible; SDLC loading is unknown")
				failures++
			}
		}
		if code := runUserSkill([]string{"install", "--target", target}); code != 0 {
			fmt.Printf("%s: management skill preserved or failed; review it, then rerun setup\n", target)
			failures++
		}
		if noMCP {
			fmt.Printf("%s: MCP skipped (--no-mcp)\n", target)
			continue
		}
		if launcherErr != nil {
			fmt.Printf("%s: MCP unavailable: %v\n", target, launcherErr)
			failures++
			continue
		}
		if state, err := ensureSetupMCP(target, cli, launcher); err != nil {
			fmt.Printf("%s: MCP %s: %v\n", target, state, err)
			failures++
		} else {
			fmt.Printf("%s: MCP %s\n", target, state)
		}
	}
	if found == 0 {
		fmt.Println("No supported Claude Code or Codex CLI found; install an agent and rerun ballast setup.")
		return 1
	}
	if !status {
		fmt.Println("Restart each configured agent to load the rules, skill, and MCP tools. Run `ballast setup --status` to inspect local configuration; only a new agent session can verify actual loading.")
	}
	if failures > 0 {
		return 1
	}
	return 0
}

// Register the stable command users invoke, rather than os.Executable's
// versioned package path. Require it to resolve to this same binary so a
// different or stale Ballast on PATH cannot be silently registered.
func stableMCPLauncher(executable string) (string, error) {
	launcher, err := exec.LookPath("ballast")
	if err != nil {
		return "", errors.New("put the running ballast executable on PATH before MCP setup, or use --no-mcp")
	}
	launcher, err = filepath.Abs(launcher)
	if err != nil {
		return "", err
	}
	launcherInfo, err := os.Stat(launcher)
	if err != nil {
		return "", err
	}
	executableInfo, err := os.Stat(executable)
	if err != nil {
		return "", err
	}
	if !os.SameFile(launcherInfo, executableInfo) {
		return "", fmt.Errorf("ballast on PATH (%s) is not the running executable; resolve the installation before MCP setup", launcher)
	}
	return launcher, nil
}

func parseSetupArgs(args []string) (status, noMCP bool, targets []string, err error) {
	targets = append([]string(nil), userSkillTargets...)
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--status":
			status = true
		case "--no-mcp":
			noMCP = true
		case "--target":
			if i+1 == len(args) {
				return false, false, nil, errors.New("--target requires claude,codex or one agent")
			}
			i++
			targets = nil
			for _, raw := range strings.Split(args[i], ",") {
				target := strings.TrimSpace(raw)
				if !slices.Contains(userSkillTargets, target) {
					return false, false, nil, fmt.Errorf("unsupported setup target: %q", raw)
				}
				if !slices.Contains(targets, target) {
					targets = append(targets, target)
				}
			}
		default:
			return false, false, nil, fmt.Errorf("unknown setup option: %s", args[i])
		}
	}
	if status && noMCP {
		return false, false, nil, errors.New("--no-mcp does not apply to --status")
	}
	return status, noMCP, targets, nil
}

func validateSetupHome(target string) error {
	envName := "CLAUDE_CONFIG_DIR"
	if target == "codex" {
		envName = "CODEX_HOME"
	}
	if value := os.Getenv(envName); value != "" && !filepath.IsAbs(value) {
		return fmt.Errorf("%s must be absolute", envName)
	}
	return nil
}

func printSetupStatus(target, cli, executable string, launcherErr error) {
	path, err := rulesProviderPath(target)
	referenceState := "unknown"
	if err != nil {
		fmt.Printf("%s: SDLC reference unknown (%v)\n", target, err)
	} else if data, err := os.ReadFile(path); errors.Is(err, os.ErrNotExist) {
		referenceState = "missing"
		fmt.Printf("%s: SDLC reference missing\n", target)
	} else if err != nil {
		referenceState = "inaccessible"
		fmt.Printf("%s: SDLC reference inaccessible (%v)\n", target, err)
	} else {
		_, _, referenceState = rulesBlockState(string(data))
		if referenceState == "configured" {
			if dir, err := userRulesDir(); err != nil || !strings.Contains(string(data), rulesBlock(target, filepath.Join(dir, "AGENTS.md"))) {
				referenceState = "drifted"
			}
		}
		if target == "codex" {
			overrideState, _, overrideErr := codexOverrideState()
			if overrideState == "shadowing" && referenceState == "configured" {
				referenceState = "shadowed by AGENTS.override.md; integrate it manually"
			} else if overrideErr != nil || overrideState == "inaccessible" {
				referenceState = "unknown (AGENTS.override.md inaccessible)"
			}
		}
		fmt.Printf("%s: SDLC reference %s\n", target, referenceState)
	}
	bundleState := "unknown"
	if dir, err := userRulesDir(); err == nil {
		bundleState = userRulesBundleState(dir)
	}
	if referenceState != "configured" && bundleState == "configured" {
		bundleState = "unknown (provider reference " + referenceState + ")"
	}
	fmt.Printf("%s: SDLC rules %s\n", target, bundleState)
	path, err = userSkillPath(target)
	if err == nil {
		exists, managed, installedVersion, readErr := readUserSkill(path)
		if readErr == nil {
			state := userSkillStatus(exists, managed, installedVersion)
			if exists && managed {
				if integrity, integrityErr := userSkillIntegrity(path); integrityErr != nil {
					state += " (inaccessible: " + integrityErr.Error() + ")"
				} else if integrity != "verified" {
					state += " (" + integrity + ")"
				}
			}
			fmt.Printf("%s: management skill %s\n", target, state)
		} else {
			fmt.Printf("%s: management skill inaccessible (%v)\n", target, readErr)
		}
	}
	if launcherErr != nil {
		fmt.Printf("%s: MCP unknown (%v)\n", target, launcherErr)
		return
	}
	state, err := setupMCPState(target, cli, executable)
	if err != nil {
		fmt.Printf("%s: MCP unknown (%v)\n", target, err)
	} else {
		fmt.Printf("%s: MCP %s\n", target, state)
	}
}

func ensureSetupMCP(target, cli, executable string) (string, error) {
	state, err := setupMCPState(target, cli, executable)
	if err != nil || state == "configured" {
		return state, err
	}
	if state == "conflict" {
		return state, errors.New("existing Ballast MCP entry has a different command; preserved")
	}
	if state == "disabled" {
		return state, errors.New("Ballast MCP entry is disabled in Codex; enable it in Codex configuration and retry setup")
	}
	configPath, err := setupMCPConfigPath(target)
	if err != nil {
		return "unknown", err
	}
	if info, err := os.Lstat(configPath); err == nil && !info.Mode().IsRegular() {
		return "conflict", fmt.Errorf("provider config is not a regular file: %s", configPath)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "unknown", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	args := []string{"mcp", "add"}
	if target == "claude" {
		args = append(args, "--scope", "user")
	}
	args = append(args, "ballast", "--", executable, "mcp", "serve")
	command, err := providerCommand(ctx, cli, args...)
	if err != nil {
		return "failed", err
	}
	if target == "codex" {
		neutral, cleanup, err := neutralProviderDir()
		if err != nil {
			return "unknown", err
		}
		defer cleanup()
		command.Dir = neutral
	}
	command.Env = append(os.Environ(), "DO_NOT_TRACK=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	output, err := runContainedCommand(command, 32*1024)
	if err != nil {
		return "failed", fmt.Errorf("provider rejected local stdio registration: %w (%s)", err, strings.TrimSpace(output))
	}
	state, err = setupMCPState(target, cli, executable)
	if err != nil || state != "configured" {
		return state, fmt.Errorf("provider registration could not be verified: %v", err)
	}
	return state, nil
}

func setupMCPState(target, cli, executable string) (string, error) {
	if target == "claude" {
		configPath, err := setupMCPConfigPath(target)
		if err != nil {
			return "unknown", err
		}
		data, err := os.ReadFile(configPath)
		if errors.Is(err, os.ErrNotExist) {
			return "missing", nil
		}
		if err != nil {
			return "unknown", err
		}
		var config struct {
			MCPServers map[string]struct {
				Type    string   `json:"type"`
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal(data, &config); err != nil {
			return "unknown", err
		}
		server, exists := config.MCPServers["ballast"]
		if !exists {
			return "missing", nil
		}
		if server.Type == "stdio" && server.Command == executable && slices.Equal(server.Args, []string{"mcp", "serve"}) {
			return "configured", nil
		}
		return "conflict", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command, err := providerCommand(ctx, cli, "mcp", "list", "--json")
	if err != nil {
		return "unknown", err
	}
	neutral, cleanup, err := neutralProviderDir()
	if err != nil {
		return "unknown", err
	}
	defer cleanup()
	command.Dir = neutral
	command.Env = append(os.Environ(), "DO_NOT_TRACK=1")
	output, err := runContainedCommand(command, 32*1024)
	if err != nil {
		return "unknown", err
	}
	var servers []struct {
		Name      string `json:"name"`
		Enabled   *bool  `json:"enabled"`
		Transport struct {
			Type    string   `json:"type"`
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"transport"`
	}
	// Codex can emit this PATH-alias warning before its JSON when a disposable
	// CODEX_HOME is under a temporary directory. Keep accepting only the
	// documented JSON payload after the one known diagnostic line.
	const aliasWarning = "WARNING: proceeding, even though we could not create PATH aliases:"
	jsonOutput := strings.TrimSpace(output)
	if strings.HasPrefix(jsonOutput, aliasWarning) {
		_, remainder, found := strings.Cut(jsonOutput, "\n")
		if !found {
			return "unknown", errors.New("Codex MCP list contained no JSON after its PATH-alias warning")
		}
		jsonOutput = strings.TrimSpace(remainder)
	}
	if err := json.Unmarshal([]byte(jsonOutput), &servers); err != nil {
		return "unknown", err
	}
	for _, server := range servers {
		if server.Name == "ballast" {
			if server.Transport.Type == "stdio" && server.Transport.Command == executable && slices.Equal(server.Transport.Args, []string{"mcp", "serve"}) {
				if server.Enabled == nil {
					return "unknown", errors.New("Codex did not report whether Ballast MCP is enabled")
				}
				if !*server.Enabled {
					return "disabled", nil
				}
				return "configured", nil
			}
			return "conflict", nil
		}
	}
	return "missing", nil
}

func neutralProviderDir() (string, func(), error) {
	dir, err := os.MkdirTemp("", "ballast-provider-inspect-")
	if err != nil {
		return "", nil, err
	}
	return dir, func() { _ = os.Remove(dir) }, nil
}

func setupMCPConfigPath(target string) (string, error) {
	if target == "claude" {
		configDir := os.Getenv("CLAUDE_CONFIG_DIR")
		if configDir == "" {
			var err error
			configDir, err = os.UserHomeDir()
			if err != nil {
				return "", err
			}
		}
		return filepath.Join(configDir, ".claude.json"), nil
	}
	base, err := userSkillBaseDir("codex")
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "config.toml"), nil
}

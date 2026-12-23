package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const mcpProtocolVersion = "2025-11-25"

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type mcpToolArgs struct {
	Root          string   `json:"root"`
	Action        string   `json:"action"`
	Targets       []string `json:"targets"`
	Agents        []string `json:"agents"`
	Skills        []string `json:"skills"`
	CodeReviewer  string   `json:"codeReviewer"`
	TaskSystem    string   `json:"taskSystem"`
	Deployment    string   `json:"deploymentModel"`
	Confirm       bool     `json:"confirm"`
	AllowExisting bool     `json:"allowExisting"`
}

func runMCP(args []string) int {
	if len(args) != 1 || args[0] != "serve" {
		fmt.Fprintln(os.Stderr, "Usage: ballast mcp serve")
		return 1
	}
	if err := serveMCP(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// stdio uses one JSON-RPC message per line; stdout contains protocol only.
func serveMCP(input io.Reader, output io.Writer) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	writer := bufio.NewWriter(output)
	defer writer.Flush()
	type incoming struct {
		request mcpRequest
		ctx     context.Context
		invalid bool
	}
	events := make(chan incoming, 256)
	active := map[string]context.CancelFunc{}
	var activeMu sync.Mutex
	go func() {
		defer close(events)
		for scanner.Scan() {
			var request mcpRequest
			err := json.Unmarshal(scanner.Bytes(), &request)
			if err == nil && request.JSONRPC == "2.0" && request.Method == "notifications/cancelled" {
				var params struct {
					RequestID json.RawMessage `json:"requestId"`
				}
				if json.Unmarshal(request.Params, &params) == nil {
					activeMu.Lock()
					if cancel := active[string(params.RequestID)]; cancel != nil {
						cancel()
					}
					activeMu.Unlock()
				}
				continue
			}
			event := incoming{request: request, invalid: err != nil || request.JSONRPC != "2.0" || request.Method == ""}
			if !event.invalid && len(request.ID) > 0 && request.Method == "tools/call" {
				ctx, cancel := context.WithTimeout(context.Background(), mcpCLITimeout)
				event.ctx = ctx
				activeMu.Lock()
				if active[string(request.ID)] != nil {
					event.invalid = true
					cancel()
				} else {
					active[string(request.ID)] = cancel
				}
				activeMu.Unlock()
			}
			events <- event
		}
		// A closed stdio pipe means the client no longer wants an in-flight
		// mutation. Finite test readers are allowed to drain queued requests.
		switch input.(type) {
		case *os.File, *io.PipeReader:
			activeMu.Lock()
			for _, cancel := range active {
				cancel()
			}
			activeMu.Unlock()
		}
	}()
	initialized := false
	for event := range events {
		request := event.request
		if event.invalid {
			if err := writeMCP(writer, nil, nil, -32700, "invalid JSON-RPC message"); err != nil {
				return err
			}
			continue
		}
		if len(request.ID) == 0 { // notifications have no response
			continue
		}
		if request.Method == "initialize" {
			initialized = true
			result := map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
				"serverInfo":      map[string]string{"name": "ballast", "version": normalizeVersion(resolveVersion())},
				"instructions":    "Pass an absolute repository root. Inspect and audit are read-only. Apply requires an explicit confirmation and accepts no arbitrary shell command.",
			}
			if err := writeMCP(writer, request.ID, result, 0, ""); err != nil {
				return err
			}
			continue
		}
		if !initialized {
			if err := writeMCP(writer, request.ID, nil, -32000, "initialize first"); err != nil {
				return err
			}
			continue
		}
		switch request.Method {
		case "ping":
			if err := writeMCP(writer, request.ID, map[string]any{}, 0, ""); err != nil {
				return err
			}
		case "tools/list":
			if err := writeMCP(writer, request.ID, map[string]any{"tools": ballastMCPTools()}, 0, ""); err != nil {
				return err
			}
		case "tools/call":
			deferCancel := func() {
				activeMu.Lock()
				if cancel := active[string(request.ID)]; cancel != nil {
					cancel()
					delete(active, string(request.ID))
				}
				activeMu.Unlock()
			}
			var call struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if err := json.Unmarshal(request.Params, &call); err != nil || call.Name == "" {
				deferCancel()
				if err := writeMCP(writer, request.ID, nil, -32602, "invalid tool call"); err != nil {
					return err
				}
				continue
			}
			var args mcpToolArgs
			if err := json.Unmarshal(call.Arguments, &args); err != nil {
				deferCancel()
				if err := writeMCP(writer, request.ID, nil, -32602, "invalid tool arguments"); err != nil {
					return err
				}
				continue
			}
			value, toolErr := callBallastMCPContext(event.ctx, call.Name, args)
			deferCancel()
			result := map[string]any{"content": []map[string]string{{"type": "text", "text": value}}, "isError": toolErr != nil}
			if toolErr != nil {
				result["content"] = []map[string]string{{"type": "text", "text": toolErr.Error()}}
			}
			if err := writeMCP(writer, request.ID, result, 0, ""); err != nil {
				return err
			}
		default:
			if err := writeMCP(writer, request.ID, nil, -32601, "method not found"); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func writeMCP(writer *bufio.Writer, id json.RawMessage, result any, code int, message string) error {
	response := map[string]any{"jsonrpc": "2.0", "id": id}
	if code != 0 {
		response["error"] = map[string]any{"code": code, "message": message}
	} else {
		response["result"] = result
	}
	data, err := json.Marshal(response)
	if err != nil {
		return err
	}
	if _, err := writer.Write(append(data, '\n')); err != nil {
		return err
	}
	return writer.Flush()
}

func ballastMCPTools() []map[string]any {
	root := map[string]any{"type": "string", "description": "Absolute path to the intended software repository root"}
	base := map[string]any{"type": "object", "properties": map[string]any{"root": root}, "required": []string{"root"}, "additionalProperties": false}
	apply := map[string]any{"type": "object", "properties": map[string]any{
		"root":            root,
		"action":          map[string]any{"type": "string", "enum": []string{"install", "upgrade", "configure"}},
		"targets":         map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": supportedTargets}},
		"agents":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"skills":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"codeReviewer":    map[string]any{"type": "string", "description": "Explicit reviewer for github-pr-review-cycle: copilot, bosun, or skill:<name>; preserves an existing reviewer when omitted"},
		"taskSystem":      map[string]any{"type": "string", "enum": []string{"none", "github", "jira", "linear"}},
		"deploymentModel": map[string]any{"type": "string", "enum": []string{"none", "kubernetes", "serverless", "docker", "hosted", "server"}},
		"confirm":         map[string]any{"type": "boolean", "description": "True only when this repository change was authorized by the user or an applicable policy"},
		"allowExisting":   map[string]any{"type": "boolean", "description": "Explicitly allow a patch update of existing Ballast project files"},
	}, "required": []string{"root", "action", "confirm"}, "additionalProperties": false}
	return []map[string]any{
		{"name": "ballast_inspect", "description": "Read the repository's Ballast config, detected languages, and existing agent surfaces without writing or network access", "inputSchema": base, "annotations": map[string]any{"readOnlyHint": true}},
		{"name": "ballast_status", "description": "Read local Ballast repository status without modifying it", "inputSchema": base, "annotations": map[string]any{"readOnlyHint": true}},
		{"name": "ballast_audit", "description": "Run the read-only SDLC and security mapping audit; installed files are configuration evidence, not proof an agent complied", "inputSchema": base, "annotations": map[string]any{"readOnlyHint": true}},
		{"name": "ballast_plan", "description": "Propose repository setup or upgrade based on current files; read-only", "inputSchema": base, "annotations": map[string]any{"readOnlyHint": true}},
		{"name": "ballast_apply", "description": "Install, upgrade, or configure Ballast in the named repository using the existing CLI; requires confirmation, preserves unrelated content, and may invoke dependency installers", "inputSchema": apply, "annotations": map[string]any{"readOnlyHint": false, "destructiveHint": true}},
	}
}

func callBallastMCP(name string, args mcpToolArgs) (string, error) {
	return callBallastMCPContext(nil, name, args)
}

var mcpDiscoveryLimit = 10000

func callBallastMCPContext(ctx context.Context, name string, args mcpToolArgs) (string, error) {
	if !slices.Contains([]string{"ballast_inspect", "ballast_status", "ballast_audit", "ballast_plan", "ballast_apply"}, name) {
		return "", fmt.Errorf("unknown Ballast tool: %s", name)
	}
	root, err := checkedMCPRoot(args.Root)
	if err != nil {
		return "", err
	}
	if name == "ballast_audit" {
		result, err := invokeMCPCLI(ctx, root, "user-rules", "audit", "--no-provider-paths")
		if err != nil {
			return "", err
		}
		return redactMCPAuditPaths(result), nil
	}
	config, err := loadDoctorConfig(root)
	if err != nil {
		return "", fmt.Errorf("cannot read Ballast config: %w", err)
	}
	summary := map[string]any{"root": root, "managed": config != nil, "ballastVersion": normalizeVersion(resolveVersion())}
	if config != nil {
		summary["projectVersion"] = config.BallastVersion
		summary["targets"] = config.Targets
		summary["agents"] = config.Agents
		summary["skills"] = config.Skills
		summary["taskSystem"] = config.TaskSystem
		if config.CodeReviewer != "" {
			summary["codeReviewer"] = config.CodeReviewer
		}
	}
	if name == "ballast_status" {
		returnJSON, err := json.Marshal(summary)
		return string(returnJSON), err
	}
	discoveryCtx := ctx
	if discoveryCtx == nil {
		discoveryCtx = context.Background()
	}
	var profiles []repoProfile
	if name == "ballast_apply" && args.Action == "upgrade" && config != nil {
		// A managed upgrade uses the saved selection. A large repository must not
		// lose its upgrade path merely because discovery reached its bound.
		profiles = nil
	} else {
		profiles, err = detectRepoProfilesWithConfigContext(discoveryCtx, root, config, mcpDiscoveryLimit)
		if err != nil {
			if (name == "ballast_inspect" || name == "ballast_plan") && strings.Contains(err.Error(), "repository scan exceeds") {
				summary["discoveryIncomplete"] = true
				summary["discoveryError"] = err.Error()
				profiles = nil
			} else {
				return "", fmt.Errorf("cannot inspect repository: %w", err)
			}
		}
	}
	if len(profiles) > 80 {
		profiles = profiles[:80]
		summary["profilesTruncated"] = true
	}
	summary["profiles"] = profiles
	for _, target := range supportedTargets {
		path := targetRulesRoot(root, target)
		if target == "claude" || target == "codex" || target == "gemini" {
			path = supportFilePath(root, target)
		}
		if _, err := os.Stat(path); err == nil {
			summary[target+"Surface"] = "present"
		}
	}
	if name == "ballast_plan" {
		summary["suggestedAgents"] = []string{"sdlc-tools", "docs", "testing-process", "linting", "testing"}
		skills := []string{"ballast-audit"}
		for _, profile := range profiles {
			if profile.Language == langGo || profile.Language == langPython || profile.Language == langTypeScript {
				skills = append(skills, "owasp-security-scan")
				break
			}
		}
		summary["suggestedSkills"] = skills
		summary["suggestedTaskSystem"] = "none (until a project tracker is evidenced)"
		summary["securityFollowup"] = "After apply, audit all security topics and record evidence-backed project controls or non-applicability in project-owned guidance such as SECURITY.md. Preserve custom content; report unresolved gaps."
		if config == nil {
			summary["suggestedAction"] = "install"
			summary["decision"] = "Select the intended agent targets and review existing project files before applying."
		} else {
			summary["suggestedAction"] = "upgrade"
			summary["decision"] = "Review the configured targets, local changes, and generated skills before a patch upgrade."
		}
		if summary["discoveryIncomplete"] == true {
			summary["decision"] = "Repository discovery reached its bound. Review the saved configuration and project files before selecting rules or applying changes."
		}
	}
	if name == "ballast_apply" {
		if !args.Confirm {
			return "", errors.New("write refused: confirm must be true after user or policy authorization")
		}
		if args.Action == "install" && config != nil {
			return "", errors.New("repository already has .rulesrc.json; use upgrade or configure")
		}
		if (args.Action == "upgrade" || args.Action == "configure") && config == nil {
			return "", errors.New("repository has no Ballast config; use install")
		}
		var command []string
		switch args.Action {
		case "install", "configure":
			if args.Skills != nil && len(args.Skills) == 0 {
				return "", errors.New("an empty skills selection cannot be represented by the current installer; omit skills for defaults or select at least one skill")
			}
			if args.Action == "configure" && args.Agents != nil && len(args.Agents) == 0 {
				return "", errors.New("clearing saved agents is not supported by configure; select agents explicitly or use the documented CLI recovery path")
			}
			if args.Action == "configure" && config != nil {
				for _, saved := range config.Targets {
					if !slices.Contains(args.Targets, saved) {
						args.Targets = append(args.Targets, saved)
					}
				}
			}
			if len(args.Targets) == 0 {
				return "", errors.New("select at least one agent target")
			}
			if len(args.Targets) > len(supportedTargets) {
				return "", errors.New("too many agent targets")
			}
			for _, target := range args.Targets {
				if !slices.Contains(supportedTargets, target) {
					return "", fmt.Errorf("unsupported target: %s", target)
				}
			}
			if !args.AllowExisting {
				for _, target := range args.Targets {
					paths := []string{targetRulesRoot(root, target)}
					if target == "claude" || target == "codex" || target == "gemini" {
						paths = append(paths, supportFilePath(root, target), filepath.Join(root, "."+target, "skills"))
					}
					for _, path := range paths {
						if _, err := os.Lstat(path); err == nil {
							return "", fmt.Errorf("existing %s files require an explicit patch decision", target)
						} else if !errors.Is(err, os.ErrNotExist) {
							return "", err
						}
					}
				}
			}
			agents := args.Agents
			if args.Agents == nil && config != nil {
				agents = config.Agents
			}
			if args.Agents == nil && config == nil {
				agents = []string{"sdlc-tools", "docs", "testing-process", "linting", "testing"}
			}
			skills := args.Skills
			if args.Skills == nil && config != nil {
				skills = config.Skills
			}
			if args.Skills == nil && args.Action == "install" {
				skills = []string{"ballast-audit"}
				for _, profile := range profiles {
					if profile.Language == langGo || profile.Language == langPython || profile.Language == langTypeScript {
						skills = append(skills, "owasp-security-scan")
						break
					}
				}
			}
			if err := validateMCPNames(agents); err != nil {
				return "", err
			}
			if err := validateMCPNames(skills); err != nil {
				return "", err
			}
			reviewer := args.CodeReviewer
			if reviewer == "" && config != nil {
				reviewer = config.CodeReviewer
			}
			if reviewer != "" {
				reviewer, err = parseCodeReviewerFlag([]string{"--code-reviewer", reviewer})
				if err != nil {
					return "", err
				}
			}
			if reviewer == "" && slices.Contains(skills, "github-pr-review-cycle") {
				return "", errors.New("select codeReviewer when adding github-pr-review-cycle; reviewer cannot be inferred")
			}
			taskSystem := args.TaskSystem
			if taskSystem == "" && config != nil {
				taskSystem = config.TaskSystem
			}
			if taskSystem == "" {
				taskSystem = "none"
			}
			if !slices.Contains([]string{"none", "github", "jira", "linear"}, taskSystem) {
				return "", errors.New("unsupported task system")
			}
			deployment := args.Deployment
			if deployment == "" && config != nil {
				deployment = config.DeploymentModel
			}
			if deployment == "" {
				deployment = "none"
			}
			if !slices.Contains([]string{"none", "kubernetes", "serverless", "docker", "hosted", "server"}, deployment) {
				return "", errors.New("unsupported deployment model")
			}
			command = []string{"install", "--target", strings.Join(args.Targets, ","), "--yes", "--patch", "--task-system", taskSystem, "--deployment-model", deployment}
			if len(agents) > 0 {
				command = append(command, "--agent", strings.Join(agents, ","))
			}
			if len(skills) > 0 {
				command = append(command, "--skill", strings.Join(skills, ","))
			}
			if reviewer != "" {
				command = append(command, "--code-reviewer", reviewer)
			}
		case "upgrade":
			if !args.AllowExisting {
				return "", errors.New("upgrade modifies managed project files; set allowExisting after reviewing the plan")
			}
			command = []string{"upgrade", "--patch"}
		default:
			return "", errors.New("action must be install, upgrade, or configure")
		}
		writeTargets := args.Targets
		if args.Action == "upgrade" {
			writeTargets = config.Targets
		}
		if err := preflightMCPWrites(root, writeTargets); err != nil {
			return "", err
		}
		if err := preflightMCPWritableTargets(root, writeTargets); err != nil {
			return "", err
		}
		if _, err := invokeMCPCLI(ctx, root, command...); err != nil {
			return "", err
		}
		updated, err := loadDoctorConfig(root)
		if err != nil || updated == nil {
			return "", errors.New("Ballast command completed but project config verification failed; inspect the repository before retrying")
		}
		summary["applied"] = args.Action
		summary["managed"] = true
		summary["targets"] = updated.Targets
		summary["projectVersion"] = updated.BallastVersion
		summary["agents"] = updated.Agents
		summary["skills"] = updated.Skills
		summary["taskSystem"] = updated.TaskSystem
		if updated.CodeReviewer != "" {
			summary["codeReviewer"] = updated.CodeReviewer
		}
		for _, target := range updated.Targets {
			path := targetRulesRoot(root, target)
			if target == "claude" || target == "codex" || target == "gemini" {
				path = supportFilePath(root, target)
			}
			if _, err := os.Stat(path); err == nil {
				summary[target+"Surface"] = "present"
			}
		}
		summary["verification"] = "Command completed; inspect and audit the resulting repository. Map security topics to project controls or evidence-backed non-applicability; gaps, provider behavior, and CI remain unverified."
	}
	data, err := json.Marshal(summary)
	return string(data), err
}

func redactMCPAuditPaths(report string) string {
	lines := strings.Split(report, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "claude reference:") || strings.HasPrefix(line, "codex reference:") {
			if strings.HasSuffix(line, " (provider path withheld)") {
				continue
			}
			prefix, rest, _ := strings.Cut(line, ":")
			state := "unknown"
			if fields := strings.Fields(rest); len(fields) > 0 {
				state = fields[0]
			}
			lines[i] = prefix + ": " + state + " (provider path withheld)"
		} else if strings.HasPrefix(line, "codex discoverability:") {
			if strings.Contains(line, "shadowed") {
				lines[i] = "codex discoverability: shadowed (AGENTS.override.md takes precedence; manual integration needed; provider path withheld)"
			} else {
				lines[i] = "codex discoverability: unknown (AGENTS.override.md takes precedence or is inaccessible; provider path withheld)"
			}
		}
	}
	return strings.Join(lines, "\n")
}

var mcpInvokeCLI = executeMCPCLI

func invokeMCPCLI(ctx context.Context, root string, args ...string) (string, error) {
	if ctx == nil { // direct CLI/test path
		return mcpInvokeCLI(root, args...)
	}
	return executeMCPCLIContext(ctx, root, args...)
}

// Codex's default MCP tool timeout is 60 seconds. Finish or cancel before
// the client gives up, including on a cold local backend installation.
var mcpCLITimeout = 50 * time.Second

var mcpName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

func validateMCPNames(names []string) error {
	if len(names) > 30 {
		return errors.New("too many agent or skill names")
	}
	for _, name := range names {
		if name == "all" {
			return errors.New("MCP selections must name specific agents or skills; all is not supported")
		}
		if !mcpName.MatchString(name) {
			return fmt.Errorf("invalid agent or skill name: %q", name)
		}
	}
	return nil
}

func checkedMCPRoot(root string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", errors.New("root must be an absolute project path")
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return "", errors.New("root must be an existing directory")
	}
	if findProjectRoot(real) != real || !hasMCPRootMarker(real) {
		return "", errors.New("root must be a software project root with a repository or language marker")
	}
	// A nested module can have its own language marker. An enclosing Git
	// boundary still makes it a subdirectory of the requested repository.
	if _, err := os.Lstat(filepath.Join(real, ".git")); errors.Is(err, os.ErrNotExist) {
		for parent := filepath.Dir(real); parent != real; parent = filepath.Dir(parent) {
			if _, err := os.Lstat(filepath.Join(parent, ".git")); err == nil {
				return "", errors.New("root must be the Git repository root")
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
			if next := filepath.Dir(parent); next == parent {
				break
			}
		}
	} else if err != nil {
		return "", err
	}
	return real, nil
}

func hasMCPRootMarker(dir string) bool {
	if hasRootMarker(dir) || hasDockerfileMarker(dir) {
		return true
	}
	for _, name := range []string{"requirements.txt", "tsconfig.json", "compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
		if fileExists(filepath.Join(dir, name)) {
			return true
		}
	}
	return false
}

// A provider sandbox may permit reading its project instruction directory but
// refuse writes there. Detect that before installing backends or support files
// so a failed apply leaves no partial Ballast project configuration.
func preflightMCPWritableTargets(root string, targets []string) error {
	for _, target := range targets {
		if !slices.Contains(supportedTargets, target) {
			return fmt.Errorf("unsupported target: %s", target)
		}
		path := filepath.Join(root, "."+target)
		created := false
		if err := os.Mkdir(path, 0o700); err == nil {
			created = true
		} else if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("project %s surface is not writable: %w", target, err)
		}
		probe, err := os.CreateTemp(path, ".ballast-write-check-")
		if err != nil {
			if created {
				_ = os.Remove(path)
			}
			return fmt.Errorf("project %s surface is not writable: %w", target, err)
		}
		closeErr := probe.Close()
		removeErr := os.Remove(probe.Name())
		if created {
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("clean up project %s write check: %w", target, err)
			}
		}
		if closeErr != nil || removeErr != nil {
			return fmt.Errorf("clean up project %s write check: close=%v remove=%v", target, closeErr, removeErr)
		}
	}
	return nil
}

func preflightMCPWrites(root string, targets []string) error {
	names := []string{".rulesrc.json", ".gitignore", ".ballast"}
	for _, target := range targets {
		if !slices.Contains(supportedTargets, target) {
			return fmt.Errorf("unsupported target: %s", target)
		}
		names = append(names, "."+target)
		if target == "claude" || target == "codex" || target == "gemini" {
			names = append(names, filepath.Base(supportFilePath(root, target)))
		}
		if target == "gemini" {
			// Gemini's managed manifest may create AGENTS.md as a fallback.
			names = append(names, "AGENTS.md")
		}
	}
	for _, name := range uniqueStrings(names) {
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("write refused through project symlink: %s", name)
		}
		if info.IsDir() && name != ".ballast" {
			count := 0
			if err := filepath.WalkDir(path, func(child string, entry os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				count++
				if count > 10000 {
					return errors.New("managed project surface is too large to preflight safely")
				}
				if entry.Type()&os.ModeSymlink != 0 {
					return fmt.Errorf("write refused through project symlink: %s", child)
				}
				return nil
			}); err != nil {
				return err
			}
		}
	}
	// Backend package managers create legitimate links within node_modules and
	// virtual environments. Check only directories that Ballast itself creates
	// or writes through; do not reject package-managed executable links.
	for _, name := range []string{".ballast/bin", ".ballast/tools", ".ballast/tools/typescript", ".ballast/tools/typescript/node_modules", ".ballast/tools/typescript/node_modules/.bin", ".ballast/tools/python"} {
		path := filepath.Join(root, filepath.FromSlash(name))
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("write refused through project symlink or non-directory: %s", name)
		}
	}
	for _, name := range []string{".ballast/bin/ballast-go", ".ballast/bin/ballast-python", ".ballast/tools/typescript/node_modules/.bin/ballast-typescript"} {
		path := filepath.Join(root, filepath.FromSlash(name))
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("write refused through non-file backend launcher: %s", name)
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("write refused through unresolved backend symlink: %s: %w", name, err)
		}
		rel, err := filepath.Rel(filepath.Join(root, ".ballast"), real)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("write refused through external backend symlink: %s", name)
		}
	}
	return nil
}

func executeMCPCLI(root string, args ...string) (string, error) {
	return executeMCPCLIContext(context.Background(), root, args...)
}

func executeMCPCLIContext(parent context.Context, root string, args ...string) (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(parent, mcpCLITimeout)
	defer cancel()
	command := exec.CommandContext(ctx, executable, args...)
	command.Dir = root
	command.WaitDelay = 5 * time.Second
	text, runErr := runContainedCommand(command, 32*1024)
	if runErr != nil {
		return "", fmt.Errorf("Ballast %s failed (%v); run the same CLI command locally for details; no tool output was shared", args[0], runErr)
	}
	return text, nil
}

// runContainedCommand bounds provider and installer output while containing
// descendants on cancellation and after the parent exits.
func runContainedCommand(command *exec.Cmd, limit int) (string, error) {
	command.WaitDelay = 5 * time.Second
	output := boundedMCPOutput{limit: limit}
	reader, writer, err := os.Pipe()
	if err != nil {
		return "", err
	}
	defer reader.Close()
	command.Stdout, command.Stderr = writer, writer
	drained := make(chan error, 1)
	go func() { _, copyErr := io.Copy(&output, reader); drained <- copyErr }()
	runErr := runMCPProcess(command)
	_ = writer.Close()
	select {
	case drainErr := <-drained:
		if drainErr != nil && runErr == nil {
			runErr = drainErr
		}
	case <-time.After(5 * time.Second):
		_ = reader.Close()
		if runErr == nil {
			runErr = errors.New("installer output did not close after process termination")
		}
	}
	if runErr != nil {
		return "", runErr
	}
	text := output.String()
	if output.truncated {
		text += "\n[output truncated]"
	}
	return text, nil
}

type boundedMCPOutput struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (output *boundedMCPOutput) Len() int { return output.buffer.Len() }

func (output *boundedMCPOutput) String() string { return output.buffer.String() }

func (output *boundedMCPOutput) Write(data []byte) (int, error) {
	length := len(data)
	if remaining := output.limit - output.Len(); remaining > 0 {
		if remaining < length {
			_, _ = output.buffer.Write(data[:remaining])
			output.truncated = true
			return length, nil
		}
		_, _ = output.buffer.Write(data)
	} else if length > 0 {
		output.truncated = true
	}
	return length, nil
}

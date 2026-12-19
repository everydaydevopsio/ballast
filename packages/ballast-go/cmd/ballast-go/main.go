package main

import (
	"bufio"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"sort"
	"strings"

	"golang.org/x/term"
)

var (
	targets   = []string{"cursor", "claude", "opencode", "codex", "gemini"}
	languages = []string{"typescript", "python", "go", "ansible", "terraform", "dart", "docker"}
)

var isStdinInteractiveFunc = isStdinInteractive

var (
	commonAgents   = []string{"local-dev", "docs", "cicd", "observability", "publishing", "git-hooks", "tasks", "plan-lifecycle", "spec-kit", "testing-process", "sdlc-tools", "core"}
	languageAgents = []string{"linting", "logging", "testing"}
	commonSkills   = []string{
		"owasp-security-scan",
		"aws-health-review",
		"aws-live-health-review",
		"aws-weekly-security-review",
		"github-health-check",
		"github-pr-copilot-cycle",
		"github-pr-review-cycle",
		"ballast-audit",
		"agent-performance-audit",
		"ballast-project-maintenance",
		"docker-registry-publish",
		"git-branch-cleanup",
		"speckit-bootstrap",
		"speckit-reverse-engineer",
		"speckit-delivery",
	}
)

var (
	descriptionRegex             = regexp.MustCompile(`(?m)^description:\s*['\"]?(.+?)['\"]?\s*$`)
	ballastVersion               = "dev"
	frontmatterRegex             = regexp.MustCompile(`(?s)^\s*---\n(.*?)\n---\n?`)
	topLevelYAMLKeyRegex         = regexp.MustCompile(`^([A-Za-z0-9_-]+):(.*)$`)
	gitHooksGuidanceToken        = "{{BALLAST_GIT_HOOKS_GUIDANCE}}"
	gitHooksPreCommitGlobToken   = "{{BALLAST_GIT_HOOKS_PRE_COMMIT_GLOB}}"
	deploymentModelGuidanceToken = "{{BALLAST_DEPLOYMENT_MODEL_GUIDANCE}}"
	taskSystemGuidanceToken      = "{{BALLAST_TASK_SYSTEM_GUIDANCE}}"
	taskSystemToken              = "{{taskSystem}}"
	taskSystems                  = []string{"github", "jira", "linear", "none"}
	deploymentModels             = []string{"none", "kubernetes", "serverless", "server", "docker", "hosted"}
	// Built-in code review agents; a repository may also name its own reviewer
	// skill as "skill:<skill-name>", so this list is not the whole valid space.
	codeReviewers             = []string{"copilot", "bosun", "none"}
	defaultCodeReviewer       = "copilot"
	prReviewCycleSkillID      = "github-pr-review-cycle"
	customCodeReviewerPattern = regexp.MustCompile(`^skill:[a-z0-9][a-z0-9-]*$`)
	publishingProfiles        = []string{"cli", "apps", "web", "api", "libraries", "sdks", "apt", "brew"}
	publishingProfileAliases  = map[string]string{
		"app":     "apps",
		"library": "libraries",
		"sdk":     "sdks",
	}
)

var ruleMarkerRegex = regexp.MustCompile(`^<!-- ballast:rule\s+id="([^"]+)"\s+version="([^"]+)"\s+checksum="([a-fA-F0-9]{64})"\s*-->\r?\n?`)

type ruleMarker struct {
	ruleID   string
	version  string
	checksum string
}

var defaultLanguageTools = map[string][]string{
	"python":     {"uv", "pyenv"},
	"typescript": {"pnpm", "corepack"},
	"go":         {"go", "gofumpt", "golangci-lint"},
	"terraform":  {"tfenv", "tflint", "trivy"},
	"ansible":    {"ansible-lint", "molecule"},
	"dart":       {"flutter", "fvm"},
	"docker":     {"docker", "hadolint", "trivy"},
}

func withImplicitAgents(agents []string) []string {
	resolved := slices.Clone(agents)
	if contains(resolved, "linting") && !contains(resolved, "git-hooks") {
		resolved = append(resolved, "git-hooks")
	}
	if contains(resolved, "testing") && !contains(resolved, "testing-process") {
		resolved = append(resolved, "testing-process")
	}
	// Every Ballast-managed repository gets the SDLC tool guidance.
	if len(resolved) > 0 && !contains(resolved, "sdlc-tools") {
		resolved = append(resolved, "sdlc-tools")
	}
	return resolved
}

func uniqueStrings(s []string) []string {
	seen := make(map[string]struct{}, len(s))
	out := make([]string, 0, len(s))
	for _, v := range s {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}

//go:embed agents/**
var embeddedAgentsFS embed.FS

//go:embed skills/**
var embeddedSkillsFS embed.FS

type rulesConfig struct {
	Targets            []string            `json:"targets,omitempty"`
	Agents             []string            `json:"agents"`
	Skills             []string            `json:"skills,omitempty"`
	BallastVersion     string              `json:"ballastVersion,omitempty"`
	Languages          []string            `json:"languages,omitempty"`
	Paths              map[string][]string `json:"paths,omitempty"`
	Tools              map[string][]string `json:"tools,omitempty"`
	Discovery          *discoveryConfig    `json:"discovery,omitempty"`
	TaskSystem         string              `json:"taskSystem,omitempty"`
	DeploymentModel    string              `json:"deploymentModel,omitempty"`
	CodeReviewer       string              `json:"codeReviewer,omitempty"`
	HookRunner         string              `json:"hookRunner,omitempty"`
	PublishingProfiles []string            `json:"publishingProfiles,omitempty"`
	RuleProfile        string              `json:"ruleProfile,omitempty"`
}

type discoveryConfig struct {
	ExcludePaths []string `json:"excludePaths,omitempty"`
	// IncludeSubmodules is carried through so the wrapper's opt-in survives a
	// backend rewrite of .rulesrc.json. Only the wrapper scans for profiles.
	IncludeSubmodules bool `json:"includeSubmodules,omitempty"`
}

// rawRulesConfig decodes .rulesrc.json leniently. Scalar policy fields are
// json.RawMessage rather than string so that one mistyped value degrades to
// "that field is unset" instead of failing the whole document -- a whole-file
// failure is indistinguishable from "no config", and an install over a config
// that looks absent silently discards saved paths, tools, publishing profiles,
// and rule profile.
type rawRulesConfig struct {
	Target             json.RawMessage     `json:"target,omitempty"`
	Targets            []string            `json:"targets,omitempty"`
	Agents             []string            `json:"agents,omitempty"`
	Skills             []string            `json:"skills,omitempty"`
	BallastVersion     json.RawMessage     `json:"ballastVersion,omitempty"`
	Languages          []string            `json:"languages,omitempty"`
	Paths              map[string][]string `json:"paths,omitempty"`
	Tools              map[string][]string `json:"tools,omitempty"`
	Discovery          json.RawMessage     `json:"discovery,omitempty"`
	TaskSystem         json.RawMessage     `json:"taskSystem,omitempty"`
	DeploymentModel    json.RawMessage     `json:"deploymentModel,omitempty"`
	CodeReviewer       json.RawMessage     `json:"codeReviewer,omitempty"`
	HookRunner         json.RawMessage     `json:"hookRunner,omitempty"`
	PublishingProfiles []string            `json:"publishingProfiles,omitempty"`
	RuleProfile        json.RawMessage     `json:"ruleProfile,omitempty"`
}

// tolerantString reads a JSON value that should be a string. Any other type
// yields "", so the caller sees an unset field rather than an error that would
// discard every other setting in the file.
func tolerantString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return value
}

type installResult struct {
	installed            []string
	installedRules       []installedRule
	installedSkills      []string
	installedSupport     []string
	skipped              []string
	skippedSupportFiles  []string
	declinedSupportFiles []string
	errors               []agentError
}

type installedRule struct {
	agentID    string
	ruleSuffix string
	target     string
	// file is the path actually written, recorded here rather than recomputed
	// for reporting, so the log cannot name a destination the run did not write.
	file string
}

type agentError struct {
	agent string
	err   string
}

type resolveOptions struct {
	projectRoot     string
	targets         []string
	agents          []string
	skills          []string
	all             bool
	allSkills       bool
	yes             bool
	language        string
	taskSystem      string
	deploymentModel string
	codeReviewer    string
}

type installOptions struct {
	projectRoot     string
	targets         []string
	agents          []string
	skills          []string
	language        string
	force           bool
	patch           bool
	patchClaude     bool
	patchGemini     bool
	skipSupport     map[string]struct{}
	saveConfig      bool
	taskSystem      string
	deploymentModel string
	codeReviewer    string
}

type buildOptions struct {
	tools     map[string][]string
	languages []string
}

type markdownSection struct {
	heading string
	text    string
}

type yamlBlock struct {
	key  string
	text string
}

type installedCLIStatus struct {
	Name    string
	Version string
	Path    string
}

type targetListFlag []string

func (f *targetListFlag) String() string {
	return strings.Join(*f, ",")
}

func (f *targetListFlag) Set(value string) error {
	*f = append(*f, splitTargets(value)...)
	return nil
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if hasHelpFlag(args) || isHelpCommand(args) {
		printHelp()
		return 0
	}
	if hasVersionFlag(args) || isVersionCommand(args) {
		fmt.Println(resolveVersion())
		return 0
	}
	if len(args) > 0 && args[0] == "doctor" {
		return runDoctor()
	}
	if len(args) == 0 || args[0] == "install" {
		return runInstall(args)
	}
	fmt.Printf("Unknown command: %s\n", args[0])
	fmt.Println("Run ballast-go --help for usage.")
	return 1
}

func runInstall(args []string) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	var targetFlags targetListFlag
	fs.Var(&targetFlags, "target", "cursor|claude|opencode|codex|gemini")
	fs.Var(&targetFlags, "t", "cursor|claude|opencode|codex|gemini")
	language := fs.String("language", "go", "typescript|python|go|ansible|terraform|dart")
	fs.StringVar(language, "l", "go", "typescript|python|go|ansible|terraform|dart")
	agent := fs.String("agent", "", "comma-separated list")
	fs.StringVar(agent, "a", "", "comma-separated list")
	skill := fs.String("skill", "", "comma-separated list")
	fs.StringVar(skill, "s", "", "comma-separated list")
	all := fs.Bool("all", false, "install all agents")
	allSkills := fs.Bool("all-skills", false, "install all skills")
	force := fs.Bool("force", false, "overwrite existing rule and skill files; prompts before replacing support files")
	patch := fs.Bool("patch", false, "merge upstream rule and skill updates into existing files")
	fs.BoolVar(patch, "p", false, "merge upstream rule and skill updates into existing files")
	taskSystemFlag := fs.String("task-system", "", "task system for tasks: github|jira|linear|none")
	deploymentModelFlag := fs.String("deployment-model", "", "app/service deployment model for publishing; use none for CLI/library/SDK-only projects: none|kubernetes|serverless|server|docker|hosted")
	codeReviewerFlag := fs.String("code-reviewer", "", "code review agent for the PR review cycle: copilot|bosun|none|skill:<skill-name>")
	yes := fs.Bool("yes", false, "non-interactive mode")
	fs.BoolVar(yes, "y", false, "non-interactive mode")
	repositoryFactsFile := fs.String("repository-facts-file", "", "optional path to wrapper-generated repository facts JSON")
	if err := fs.Parse(trimCommand(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	if err := validateRepoRootOverride(); err != nil {
		fmt.Println(err)
		return 1
	}

	lang := strings.ToLower(strings.TrimSpace(*language))
	if strings.TrimSpace(*repositoryFactsFile) != "" {
		_ = os.Setenv("BALLAST_REPOSITORY_FACTS_FILE", strings.TrimSpace(*repositoryFactsFile))
	}
	if !contains(languages, lang) {
		fmt.Printf("Invalid --language. Use: %s\n", strings.Join(languages, ", "))
		return 1
	}
	taskSystem := normalizeRequiredInstallOptionValue(*taskSystemFlag)
	if taskSystem != "" && !contains(taskSystems, taskSystem) {
		fmt.Printf("Invalid --task-system. Use: %s\n", strings.Join(taskSystems, ", "))
		return 1
	}
	codeReviewer := strings.ToLower(strings.TrimSpace(*codeReviewerFlag))
	if codeReviewer != "" && !validCodeReviewer(codeReviewer) {
		fmt.Printf("Invalid --code-reviewer. Use: %s, or skill:<skill-name>\n", strings.Join(codeReviewers, ", "))
		return 1
	}
	deploymentModel := normalizeDeploymentModel(*deploymentModelFlag)
	if deploymentModel != "" && !contains(deploymentModels, deploymentModel) {
		fmt.Printf("Invalid --deployment-model. Use: %s\n", strings.Join(deploymentModels, ", "))
		return 1
	}

	root, err := findProjectRoot("")
	if err != nil {
		fmt.Println(err)
		return 1
	}

	resolved, err := resolveTargetAndAgents(resolveOptions{
		projectRoot:     root,
		targets:         targetFlags,
		agents:          splitAgents(*agent),
		skills:          splitCSV(*skill),
		all:             *all,
		allSkills:       *allSkills,
		yes:             *yes,
		language:        lang,
		taskSystem:      taskSystem,
		deploymentModel: deploymentModel,
		codeReviewer:    codeReviewer,
	})
	if err != nil {
		fmt.Println(err)
		return 1
	}
	if resolved == nil {
		fmt.Println("In CI/non-interactive mode (--yes or CI env), --target and at least one of --agent/--all or --skill/--all-skills are required when config is missing.")
		fmt.Println("Example: ballast-go install --yes --target cursor --agent linting --skill owasp-security-scan")
		return 1
	}

	skippedSupport := map[string]struct{}{}
	for _, target := range resolved.Targets {
		supportPath := supportFilePath(root, target)
		if supportPath == "" || !*force || !exists(supportPath) {
			continue
		}
		if os.Getenv("BALLAST_DISABLE_SUPPORT_FILES") == "1" {
			continue
		}
		if *yes || isCIMode() || !isStdinInteractiveFunc() {
			fmt.Printf("Cannot overwrite existing support file %s in non-interactive mode. Re-run from an interactive terminal without --yes to confirm the destructive overwrite.\n", filepath.Base(supportPath))
			return 1
		}
		approved, promptErr := promptYesNo(
			fmt.Sprintf(
				"\n⚠️  %s already exists and may contain your customizations.\n    --force will replace it with the canonical template.\n    Your current file will be lost.\n\n    Continue?",
				filepath.Base(supportPath),
			),
			false,
		)
		if promptErr != nil {
			fmt.Println(promptErr)
			return 1
		}
		if !approved {
			skippedSupport[supportPath] = struct{}{}
			fmt.Printf("Skipped support file: %s (%s)\n", filepath.Base(supportPath), supportPath)
		}
	}
	result := install(installOptions{
		projectRoot:     root,
		targets:         resolved.Targets,
		agents:          resolved.Agents,
		skills:          resolved.Skills,
		language:        lang,
		force:           *force,
		patch:           *patch,
		patchClaude:     false,
		patchGemini:     false,
		skipSupport:     skippedSupport,
		saveConfig:      true,
		taskSystem:      resolved.TaskSystem,
		deploymentModel: resolved.DeploymentModel,
		codeReviewer:    resolved.CodeReviewer,
	})

	if len(result.errors) > 0 {
		for _, item := range result.errors {
			fmt.Printf("Error installing %s: %s\n", item.agent, item.err)
		}
		return 1
	}

	if len(result.installedRules) > 0 {
		fmt.Printf("Installed for %s: %s\n", strings.Join(resolved.Targets, ", "), strings.Join(result.installed, ", "))
		for _, rule := range result.installedRules {
			// Language backends run in sequence and prune rules they do not own,
			// so a later pass can remove what an earlier one wrote. Report the
			// file only if it survived the run: a line naming a path that is not
			// there reads exactly like the destructive case where the files were
			// wrongly deleted.
			if _, err := os.Stat(rule.file); err != nil {
				continue
			}
			base := ruleBaseName(rule.agentID, lang, rule.ruleSuffix)
			fmt.Printf("  %s -> %s\n", base, rule.file)
		}
	}
	if len(result.installedSkills) > 0 {
		fmt.Printf("Installed skills for %s: %s\n", strings.Join(resolved.Targets, ", "), strings.Join(result.installedSkills, ", "))
		for _, skillID := range result.installedSkills {
			_, file, err := skillDestination(root, resolved.Targets[0], skillID)
			if err != nil {
				fmt.Println(err)
				return 1
			}
			fmt.Printf("  %s -> %s\n", skillID, file)
		}
	}
	if len(result.installedSupport) > 0 {
		for _, file := range result.installedSupport {
			fmt.Printf("  %s -> %s\n", filepath.Base(file), file)
		}
	}
	if len(result.skipped) > 0 {
		fmt.Printf("Skipped (already present; use --force to overwrite): %s\n", strings.Join(result.skipped, ", "))
	}
	if len(result.declinedSupportFiles) > 0 {
		fmt.Printf(
			"Skipped support files (overwrite declined): %s\n",
			strings.Join(result.declinedSupportFiles, ", "),
		)
	}
	if len(result.installed) == 0 && len(result.installedSkills) == 0 && len(result.skipped) == 0 && len(result.errors) == 0 {
		fmt.Println("Nothing to install.")
	}

	return 0
}

func supportFilePath(projectRoot, target string) string {
	switch target {
	case "codex":
		return codexAgentsMDPath(projectRoot)
	case "claude":
		return claudeMDPath(projectRoot)
	default:
		return ""
	}
}

func printHelp() {
	fmt.Printf(`
ballast-go v%s

Usage: ballast-go install [options]

Commands:
  install    Install agent rules for the chosen AI platform (default)
  doctor     Check local Ballast CLI versions and .rulesrc.json metadata

Options:
  --target, -t <platform>   AI platforms: %s (comma-separated or repeatable)
  --language, -l <lang>     Language profile: %s (default: go)
  --agent, -a <agents>      Agent(s): linting, local-dev, docs, cicd, observability, publishing, git-hooks, tasks, logging, testing (comma-separated)
  --skill, -s <skills>      Skill(s): owasp-security-scan, aws-health-review, aws-live-health-review, aws-weekly-security-review, github-health-check, github-pr-review-cycle, ballast-audit, ballast-project-maintenance (comma-separated)
  --all                     Install all agents
  --all-skills              Install all skills
  --task-system <system>    Task system for tasks: %s
  --deployment-model <mode> App/service deployment model for publishing; use none for CLI/library/SDK-only projects: %s
  --code-reviewer <agent>   Code review agent for the PR review cycle: copilot, bosun, none, or skill:<skill-name>
  --force                   Overwrite existing rule/skill files; prompts before replacing AGENTS.md, CLAUDE.md, or GEMINI.md
  --patch, -p               Merge upstream rule/skill updates into existing files; ignored when --force is set
  --yes, -y                 Non-interactive; require --target and --agent/--all if no .rulesrc.json
  --repository-facts-file   Optional path to wrapper-generated repository facts JSON
  --help, -h                Show this help
  --version, -v             Show version

Examples:
  ballast-go install
  ballast-go install --target cursor --agent linting
  ballast-go install --target claude --skill owasp-security-scan
  ballast-go install --target codex --skill aws-health-review
  ballast-go install --target codex --agent publishing --deployment-model kubernetes
  ballast-go install --target cursor,claude,gemini --agent linting
  ballast-go install --language python --target cursor --all
  ballast-go install --target claude --all --force
  ballast-go install --target cursor --agent linting --patch
  ballast-go install --yes --target cursor --target codex --all
`, resolveVersion(), strings.Join(targets, ", "), strings.Join(languages, ", "), strings.Join(taskSystems, ", "), strings.Join(deploymentModels, ", "))
}

func hasHelpFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

func hasVersionFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--version" || arg == "-v" {
			return true
		}
	}
	return false
}

func isVersionCommand(args []string) bool {
	return len(args) == 1 && args[0] == "version"
}

func isHelpCommand(args []string) bool {
	return len(args) == 1 && args[0] == "help"
}

func resolveVersion() string {
	if strings.TrimSpace(ballastVersion) != "" && ballastVersion != "dev" {
		return ballastVersion
	}
	info, ok := debug.ReadBuildInfo()
	if ok {
		if strings.TrimSpace(info.Main.Version) != "" && info.Main.Version != "(devel)" {
			return strings.TrimPrefix(info.Main.Version, "v")
		}
	}
	return ballastVersion
}

func compareVersions(left, right string) int {
	if left == right {
		return 0
	}
	leftParts, leftOK := parseVersionParts(left)
	rightParts, rightOK := parseVersionParts(right)
	if leftOK && !rightOK {
		return 1
	}
	if !leftOK && rightOK {
		return -1
	}
	if !leftOK || !rightOK {
		if left < right {
			return -1
		}
		return 1
	}
	length := max(len(leftParts), len(rightParts))
	for index := 0; index < length; index++ {
		leftPart := 0
		rightPart := 0
		if index < len(leftParts) {
			leftPart = leftParts[index]
		}
		if index < len(rightParts) {
			rightPart = rightParts[index]
		}
		if leftPart < rightPart {
			return -1
		}
		if leftPart > rightPart {
			return 1
		}
	}
	return 0
}

func parseVersionParts(value string) ([]int, bool) {
	parts := strings.Split(value, ".")
	parsed := make([]int, 0, len(parts))
	for _, part := range parts {
		number := 0
		if _, err := fmt.Sscanf(part, "%d", &number); err != nil {
			return nil, false
		}
		parsed = append(parsed, number)
	}
	return parsed, true
}

func latestVersion(values ...string) string {
	best := resolveVersion()
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			continue
		}
		if compareVersions(value, best) > 0 {
			best = value
		}
	}
	return best
}

func detectInstalledCLI(name string) installedCLIStatus {
	cliPath, err := exec.LookPath(name)
	if err != nil {
		return installedCLIStatus{Name: name}
	}
	output, err := exec.Command(name, "--version").Output()
	if err != nil {
		return installedCLIStatus{Name: name, Path: cliPath}
	}
	return installedCLIStatus{
		Name:    name,
		Version: strings.TrimSpace(string(output)),
		Path:    cliPath,
	}
}

func upgradeCommand(name, version string) string {
	_ = name
	_ = version
	return "ballast doctor --fix"
}

func buildDoctorReport(currentCLI, currentVersion string, configPath string, config *rulesConfig, installed []installedCLIStatus) string {
	configVersion := ""
	if config != nil {
		configVersion = strings.TrimSpace(config.BallastVersion)
	}
	targetVersion := latestVersion(currentVersion, configVersion)
	for _, item := range installed {
		targetVersion = latestVersion(targetVersion, item.Version)
	}

	lines := []string{
		"Ballast doctor",
		fmt.Sprintf("Current CLI: %s %s", currentCLI, currentVersion),
		"",
		"Installed CLIs:",
	}
	recommendations := []string{}
	needsCLIFix := false
	for _, item := range installed {
		if item.Path == "" {
			lines = append(lines, fmt.Sprintf("- %s: not found", item.Name))
			needsCLIFix = true
			continue
		}
		version := item.Version
		if version == "" {
			version = "unknown"
		}
		lines = append(lines, fmt.Sprintf("- %s: %s (%s)", item.Name, version, item.Path))
		if item.Version == "" || compareVersions(item.Version, targetVersion) < 0 {
			needsCLIFix = true
		}
	}
	if needsCLIFix {
		recommendations = append(recommendations, "Run ballast doctor --fix to install or upgrade local Ballast CLIs.")
	}

	lines = append(lines, "", "Config:")
	if config == nil || configPath == "" {
		lines = append(lines, "- .rulesrc.json: not found")
	} else {
		lines = append(lines, fmt.Sprintf("- file: %s", configPath))
		if configVersion == "" {
			lines = append(lines, "- ballastVersion: missing")
		} else {
			lines = append(lines, fmt.Sprintf("- ballastVersion: %s", configVersion))
		}
		if len(config.Targets) > 0 {
			lines = append(lines, fmt.Sprintf("- targets: %s", strings.Join(config.Targets, ", ")))
		}
		if len(config.Agents) > 0 {
			lines = append(lines, fmt.Sprintf("- agents: %s", strings.Join(config.Agents, ", ")))
		}
		if len(config.Skills) > 0 {
			lines = append(lines, fmt.Sprintf("- skills: %s", strings.Join(config.Skills, ", ")))
		}
		if len(config.Languages) > 0 {
			lines = append(lines, fmt.Sprintf("- languages: %s", strings.Join(config.Languages, ", ")))
		}
		if formattedPaths := formatDoctorConfigPaths(config.Languages, config.Paths); formattedPaths != "" {
			lines = append(lines, fmt.Sprintf("- paths: %s", formattedPaths))
		}
		if formattedTools := formatDoctorConfigPaths(config.Languages, config.Tools); formattedTools != "" {
			lines = append(lines, fmt.Sprintf("- tools: %s", formattedTools))
		}
		if config.Discovery != nil && len(config.Discovery.ExcludePaths) > 0 {
			lines = append(lines, fmt.Sprintf("- discovery.excludePaths: %s", strings.Join(config.Discovery.ExcludePaths, ",")))
		}
		if strings.TrimSpace(config.TaskSystem) != "" {
			lines = append(lines, fmt.Sprintf("- taskSystem: %s", config.TaskSystem))
		}
		if strings.TrimSpace(config.CodeReviewer) != "" {
			lines = append(lines, fmt.Sprintf("- codeReviewer: %s", config.CodeReviewer))
		}
		if strings.TrimSpace(config.DeploymentModel) != "" {
			lines = append(lines, fmt.Sprintf("- deploymentModel: %s", config.DeploymentModel))
		}
		if len(config.PublishingProfiles) > 0 {
			lines = append(lines, fmt.Sprintf("- publishingProfiles: %s", strings.Join(config.PublishingProfiles, ", ")))
		}
		if configVersion == "" || compareVersions(configVersion, targetVersion) < 0 {
			recommendations = append(
				recommendations,
				fmt.Sprintf("Refresh %s to Ballast %s: ballast install --refresh-config", filepath.Base(configPath), targetVersion),
			)
		}
	}

	lines = append(lines, "", "Recommendations:")
	if len(recommendations) == 0 {
		lines = append(lines, "- No action needed.")
	} else {
		for _, item := range recommendations {
			lines = append(lines, "- "+item)
		}
	}

	return strings.Join(lines, "\n") + "\n"
}

func formatDoctorConfigPaths(languages []string, paths map[string][]string) string {
	orderedKeys := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, language := range languages {
		if len(paths[language]) == 0 {
			continue
		}
		orderedKeys = append(orderedKeys, language)
		seen[language] = true
	}
	remaining := make([]string, 0, len(paths))
	for language, values := range paths {
		if seen[language] || len(values) == 0 {
			continue
		}
		remaining = append(remaining, language)
	}
	sort.Strings(remaining)
	orderedKeys = append(orderedKeys, remaining...)
	entries := make([]string, 0, len(orderedKeys))
	for _, language := range orderedKeys {
		entries = append(entries, fmt.Sprintf("%s=%s", language, strings.Join(paths[language], ",")))
	}
	return strings.Join(entries, "; ")
}

func runDoctor() int {
	root, err := findProjectRoot("")
	if err != nil {
		root = "."
	}
	configPath := filepath.Join(root, rulesrcFilename("go"))
	config := loadConfig(root, "go")
	if !exists(configPath) {
		configPath = ""
	}
	report := buildDoctorReport(
		"ballast-go",
		resolveVersion(),
		configPath,
		config,
		[]installedCLIStatus{
			detectInstalledCLI("ballast-typescript"),
			detectInstalledCLI("ballast-python"),
			detectInstalledCLI("ballast-go"),
		},
	)
	fmt.Print(report)
	return 0
}

func resolveTargetAndAgents(opts resolveOptions) (*rulesConfig, error) {
	config := loadConfig(opts.projectRoot, opts.language)
	ci := isCIMode() || opts.yes
	promptReader := bufio.NewReader(os.Stdin)

	flagAgents := opts.agents
	if opts.all {
		flagAgents = []string{"all"}
	}
	flagSkills := opts.skills
	if opts.allSkills {
		flagSkills = []string{"all"}
	}

	if config != nil && len(opts.targets) == 0 && len(flagAgents) == 0 && len(flagSkills) == 0 {
		next := *config
		next.Agents = withImplicitAgents(config.Agents)
		if contains(next.Agents, "tasks") {
			taskSystem, err := resolveRequiredInstallOption(requiredInstallOptionResolution{
				Option:         taskSystemRequiredOption(),
				Requested:      opts.taskSystem,
				Saved:          next.TaskSystem,
				Selected:       true,
				NonInteractive: ci,
				Reader:         promptReader,
			})
			if err != nil {
				return nil, err
			}
			next.TaskSystem = taskSystem
		}
		if contains(next.Skills, prReviewCycleSkillID) {
			reviewer, err := resolveCodeReviewer(opts.codeReviewer, next.CodeReviewer, ci, promptReader)
			if err != nil {
				return nil, err
			}
			next.CodeReviewer = reviewer
		} else if opts.codeReviewer != "" {
			next.CodeReviewer = opts.codeReviewer
		}
		if contains(next.Agents, "publishing") {
			deploymentModel, err := resolveRequiredInstallOption(requiredInstallOptionResolution{
				Option:         deploymentModelRequiredOption(),
				Requested:      opts.deploymentModel,
				Saved:          next.DeploymentModel,
				Selected:       true,
				NonInteractive: ci,
				Reader:         promptReader,
			})
			if err != nil {
				return nil, err
			}
			next.DeploymentModel = deploymentModel
		}
		return &next, nil
	}

	resolvedTargets, invalidTargets := normalizeTargetsDetailed(opts.targets)
	if len(invalidTargets) > 0 {
		return nil, fmt.Errorf("invalid --target: %s. Use: %s", strings.Join(invalidTargets, ", "), strings.Join(targets, ", "))
	}
	if len(resolvedTargets) == 0 && config != nil {
		resolvedTargets = normalizeTargets(config.Targets)
	}

	var resolvedAgents []string
	if len(flagAgents) > 0 {
		resolvedAgents = withImplicitAgents(resolveAgents(flagAgents, opts.language))
	} else if config != nil {
		resolvedAgents = withImplicitAgents(config.Agents)
	}
	resolvedSkills := []string{}
	if len(flagSkills) > 0 {
		resolvedSkills = resolveSkills(flagSkills, opts.language)
	} else if config != nil {
		resolvedSkills = slices.Clone(config.Skills)
	}
	taskSystem := opts.taskSystem
	deploymentModel := opts.deploymentModel

	if len(resolvedTargets) > 0 && (len(resolvedAgents) > 0 || len(resolvedSkills) > 0) {
		if contains(resolvedAgents, "tasks") {
			var err error
			taskSystem, err = resolveRequiredInstallOption(requiredInstallOptionResolution{
				Option:         taskSystemRequiredOption(),
				Requested:      opts.taskSystem,
				Saved:          configValue(config, "taskSystem"),
				Selected:       true,
				NonInteractive: ci,
				Reader:         promptReader,
			})
			if err != nil {
				return nil, err
			}
		}
		if contains(resolvedAgents, "publishing") {
			var err error
			deploymentModel, err = resolveRequiredInstallOption(requiredInstallOptionResolution{
				Option:         deploymentModelRequiredOption(),
				Requested:      opts.deploymentModel,
				Saved:          configValue(config, "deploymentModel"),
				Selected:       true,
				NonInteractive: ci,
				Reader:         promptReader,
			})
			if err != nil {
				return nil, err
			}
		}
		// Fall back to the saved value so a reinstall that omits the flag
		// does not silently erase the repository's configured reviewer.
		codeReviewer := opts.codeReviewer
		if codeReviewer == "" {
			codeReviewer = configValue(config, "codeReviewer")
		}
		if contains(resolvedSkills, prReviewCycleSkillID) {
			resolved, err := resolveCodeReviewer(opts.codeReviewer, configValue(config, "codeReviewer"), ci, promptReader)
			if err != nil {
				return nil, err
			}
			codeReviewer = resolved
		}
		return &rulesConfig{Targets: resolvedTargets, Agents: resolvedAgents, Skills: resolvedSkills, TaskSystem: taskSystem, DeploymentModel: deploymentModel, CodeReviewer: codeReviewer}, nil
	}

	if ci {
		return nil, nil
	}

	if len(resolvedTargets) == 0 {
		var err error
		resolvedTargets, err = promptTargets()
		if err != nil {
			return nil, err
		}
	}
	if len(resolvedAgents) == 0 {
		var err error
		resolvedAgents, err = promptAgents(opts.language)
		if err != nil {
			return nil, err
		}
	}
	if len(resolvedSkills) == 0 {
		var err error
		resolvedSkills, err = promptSkills(opts.language)
		if err != nil {
			return nil, err
		}
	}
	if contains(resolvedAgents, "tasks") {
		var err error
		taskSystem, err = resolveRequiredInstallOption(requiredInstallOptionResolution{
			Option:         taskSystemRequiredOption(),
			Requested:      opts.taskSystem,
			Saved:          configValue(config, "taskSystem"),
			Selected:       true,
			NonInteractive: ci,
			Reader:         promptReader,
		})
		if err != nil {
			return nil, err
		}
	}
	if contains(resolvedAgents, "publishing") {
		var err error
		deploymentModel, err = resolveRequiredInstallOption(requiredInstallOptionResolution{
			Option:         deploymentModelRequiredOption(),
			Requested:      opts.deploymentModel,
			Saved:          configValue(config, "deploymentModel"),
			Selected:       true,
			NonInteractive: ci,
			Reader:         promptReader,
		})
		if err != nil {
			return nil, err
		}
	}

	resolvedCodeReviewer := opts.codeReviewer
	if resolvedCodeReviewer == "" {
		resolvedCodeReviewer = configValue(config, "codeReviewer")
	}
	if contains(resolvedSkills, prReviewCycleSkillID) {
		reviewer, err := resolveCodeReviewer(opts.codeReviewer, configValue(config, "codeReviewer"), ci, promptReader)
		if err != nil {
			return nil, err
		}
		resolvedCodeReviewer = reviewer
	}

	return &rulesConfig{Targets: resolvedTargets, Agents: resolvedAgents, Skills: resolvedSkills, TaskSystem: taskSystem, DeploymentModel: deploymentModel, CodeReviewer: resolvedCodeReviewer}, nil
}

func install(opts installOptions) installResult {
	result := installResult{}
	opts.agents = withImplicitAgents(opts.agents)
	disableSupportFiles := os.Getenv("BALLAST_DISABLE_SUPPORT_FILES") == "1"
	refreshManagedSkills := os.Getenv("BALLAST_REFRESH_SKILLS") == "1"
	hookMode := resolveTsHookMode(opts.projectRoot, opts.language)
	hookRunner := resolveHookRunner(opts.projectRoot, loadConfig(opts.projectRoot, opts.language))
	targets := normalizeTargets(opts.targets)
	if len(targets) == 0 {
		result.errors = append(result.errors, agentError{agent: "target", err: "No targets selected"})
		return result
	}

	if err := ensureGitignoreEntry(opts.projectRoot, ".ballast/"); err != nil {
		result.errors = append(result.errors, agentError{agent: "gitignore", err: err.Error()})
	}

	if opts.saveConfig {
		if err := saveConfig(opts.projectRoot, opts.language, rulesConfig{
			Targets:         targets,
			Agents:          opts.agents,
			Skills:          opts.skills,
			Languages:       []string{opts.language},
			TaskSystem:      opts.taskSystem,
			DeploymentModel: opts.deploymentModel,
			CodeReviewer:    opts.codeReviewer,
		}); err != nil {
			result.errors = append(result.errors, agentError{agent: "config", err: err.Error()})
			return result
		}
	}

	supportAgents := slices.Clone(opts.agents)
	supportSkills := slices.Clone(opts.skills)
	configForInstall := loadConfig(opts.projectRoot, opts.language)
	effectiveTools := map[string][]string{}
	if configForInstall != nil {
		effectiveTools = configForInstall.Tools
		supportAgents = withImplicitAgents(configForInstall.Agents)
		supportSkills = slices.Clone(configForInstall.Skills)
	}
	supportAgents = uniqueStrings(supportAgents)
	supportSkills = uniqueStrings(supportSkills)
	rulePublishingProfiles := []string{}
	ruleDeploymentModel := normalizeDeploymentModel(opts.deploymentModel)
	ruleProfile := "full"
	configuredLanguages := []string{opts.language}
	if configForInstall != nil {
		rulePublishingProfiles = normalizePublishingProfiles(configForInstall.PublishingProfiles)
		if ruleDeploymentModel == "" {
			ruleDeploymentModel = normalizeDeploymentModel(configForInstall.DeploymentModel)
		}
		if configForInstall.RuleProfile != "" {
			ruleProfile = configForInstall.RuleProfile
		}
		if len(configForInstall.Languages) > 0 {
			configuredLanguages = configForInstall.Languages
		}
	}
	// Minimal profile: emit only the compiled core rule; the configured agent
	// set stays in .rulesrc.json so switching back to full restores it.
	profileAgents := opts.agents
	if ruleProfile == "minimal" {
		profileAgents = []string{"core"}
		supportAgents = []string{"core"}
	}

	for _, target := range targets {
		processed := map[string]struct{}{}
		processedSkills := map[string]struct{}{}

		if target == "codex" && refreshManagedSkills {
			for _, skillID := range commonSkills {
				legacy := legacyCodexSkillDestination(opts.projectRoot, skillID)
				content, err := os.ReadFile(legacy)
				if err != nil {
					continue
				}
				if strings.Contains(string(content), "Created by [Ballast]") || strings.Contains(string(content), "Created by Ballast.") {
					_ = os.Remove(legacy)
				}
			}
		}

		for _, agentID := range profileAgents {
			if !isValidAgent(agentID, opts.language) {
				result.errors = append(result.errors, agentError{agent: agentID, err: "Unknown agent"})
				continue
			}

			suffixes, err := listRuleSuffixes(agentID, opts.language)
			if err != nil {
				result.errors = append(result.errors, agentError{agent: agentID, err: err.Error()})
				continue
			}
			suffixes = filterPublishingSuffixes(agentID, suffixes, rulePublishingProfiles, ruleDeploymentModel)

			agentInstalled := false
			agentSkipped := false
			agentProcessed := false
			for _, suffix := range suffixes {
				base := ruleBaseName(agentID, opts.language, suffix)
				dir, file, err := destination(opts.projectRoot, target, base)
				if err != nil {
					result.errors = append(result.errors, agentError{agent: agentID, err: err.Error()})
					continue
				}
				content, err := buildContent(agentID, target, opts.language, suffix, hookMode, hookRunner, opts.taskSystem, opts.deploymentModel, buildOptions{tools: effectiveTools, languages: configuredLanguages})
				if err != nil {
					result.errors = append(result.errors, agentError{agent: agentID, err: err.Error()})
					continue
				}
				if exists(file) && !opts.force && !opts.patch {
					agentSkipped = true
					agentProcessed = true
					continue
				}
				if err := os.MkdirAll(dir, 0o755); err != nil {
					result.errors = append(result.errors, agentError{agent: agentID, err: err.Error()})
					continue
				}
				nextContent := content
				if exists(file) && !opts.force && opts.patch {
					existing, err := os.ReadFile(file)
					if err != nil {
						result.errors = append(result.errors, agentError{agent: agentID, err: err.Error()})
						continue
					}
					nextContent = patchRuleContent(string(existing), content, target)
				}
				if err := os.WriteFile(file, []byte(nextContent), 0o644); err != nil {
					result.errors = append(result.errors, agentError{agent: agentID, err: err.Error()})
					continue
				}
				result.installedRules = append(result.installedRules, installedRule{target: target, agentID: agentID, ruleSuffix: suffix, file: file})
				agentInstalled = true
				agentProcessed = true
			}
			if agentProcessed {
				processed[agentID] = struct{}{}
			}
			if agentInstalled && !contains(result.installed, agentID) {
				result.installed = append(result.installed, agentID)
			}
			if agentSkipped && !agentInstalled && !contains(result.skipped, agentID) {
				result.skipped = append(result.skipped, agentID)
			}
		}

		for _, skillID := range opts.skills {
			if !isValidSkill(skillID, opts.language) {
				result.errors = append(result.errors, agentError{agent: skillID, err: "Unknown skill"})
				continue
			}
			dir, file, err := skillDestination(opts.projectRoot, target, skillID)
			if err != nil {
				result.errors = append(result.errors, agentError{agent: skillID, err: err.Error()})
				continue
			}
			if err := os.MkdirAll(dir, 0o755); err != nil {
				result.errors = append(result.errors, agentError{agent: skillID, err: err.Error()})
				continue
			}
			// Migrate before the skip guard. A project that already has
			// SKILL.md alongside the old bundle (an interrupted migration, or
			// an older CLI run after a newer one) would otherwise skip the
			// whole skill and keep the archive forever.
			if target == "claude" {
				if err := removeLegacyClaudeSkillArchive(opts.projectRoot, skillID); err != nil {
					result.errors = append(result.errors, agentError{agent: skillID, err: err.Error()})
					continue
				}
			}
			// Reconcile resources before the skip guard too. SKILL.md existing
			// does not mean the directory is complete: a run interrupted
			// between writing it and copying resources would never be
			// repaired, and resources deleted upstream would survive.
			if target == "claude" || target == "codex" {
				if err := copySkillResources(skillID, opts.language, dir); err != nil {
					result.errors = append(result.errors, agentError{agent: skillID, err: err.Error()})
					continue
				}
			}
			if exists(file) && !opts.force && !opts.patch && !refreshManagedSkills {
				continue
			}
			// Skills are entirely Ballast-authored, so every branch replaces
			// the file wholesale. Section-merging a skill (as --patch does for
			// rules, to preserve user-authored sections) keeps stale text for
			// headings that still exist upstream and re-appends sections that
			// upstream deleted.
			switch target {
			case "cursor":
				content, buildErr := buildCursorSkillFormat(skillID, opts.language)
				if buildErr != nil {
					result.errors = append(result.errors, agentError{agent: skillID, err: buildErr.Error()})
					continue
				}
				err = os.WriteFile(file, []byte(content), 0o644)
			case "opencode", "gemini":
				content, buildErr := buildSkillMarkdown(skillID, opts.language)
				if buildErr != nil {
					result.errors = append(result.errors, agentError{agent: skillID, err: buildErr.Error()})
					continue
				}
				err = os.WriteFile(file, []byte(content), 0o644)
			case "codex", "claude":
				// Both targets discover skills as <name>/SKILL.md directories.
				content, buildErr := buildSkillDirectoryMarkdown(skillID, opts.language)
				if buildErr != nil {
					result.errors = append(result.errors, agentError{agent: skillID, err: buildErr.Error()})
					continue
				}
				err = os.WriteFile(file, []byte(content), 0o644)
			default:
				err = fmt.Errorf("unknown target: %s", target)
			}
			if err != nil {
				result.errors = append(result.errors, agentError{agent: skillID, err: err.Error()})
				continue
			}
			if !contains(result.installedSkills, skillID) {
				result.installedSkills = append(result.installedSkills, skillID)
			}
			processedSkills[skillID] = struct{}{}
		}

		if target == "codex" && !disableSupportFiles {
			agentsPath := codexAgentsMDPath(opts.projectRoot)
			if _, skipped := opts.skipSupport[agentsPath]; skipped {
				if !contains(result.declinedSupportFiles, agentsPath) {
					result.declinedSupportFiles = append(result.declinedSupportFiles, agentsPath)
				}
			} else {
				content, err := buildCodexAgentsMD(supportAgents, supportSkills, opts.language, effectiveTools, rulePublishingProfiles, ruleDeploymentModel)
				if err != nil {
					result.errors = append(result.errors, agentError{agent: "codex", err: err.Error()})
				} else {
					nextContent := content
					shouldWrite := true
					if exists(agentsPath) && !opts.force {
						existing, readErr := os.ReadFile(agentsPath)
						if readErr != nil {
							result.errors = append(result.errors, agentError{agent: "codex", err: readErr.Error()})
							shouldWrite = false
						} else {
							nextContent = patchCodexAgentsMDWithOptions(string(existing), content, opts.patch)
						}
					}
					if shouldWrite {
						if err := os.WriteFile(agentsPath, []byte(nextContent), 0o644); err != nil {
							result.errors = append(result.errors, agentError{agent: "codex", err: err.Error()})
						} else if !contains(result.installedSupport, agentsPath) {
							result.installedSupport = append(result.installedSupport, agentsPath)
						}
					}
				}
			}
		}

		if target == "claude" && !disableSupportFiles {
			claudePath := claudeMDPath(opts.projectRoot)
			shouldPatchClaude := (exists(claudePath) && !opts.force) || opts.patch || opts.patchClaude
			if _, skipped := opts.skipSupport[claudePath]; skipped {
				if !contains(result.declinedSupportFiles, claudePath) {
					result.declinedSupportFiles = append(result.declinedSupportFiles, claudePath)
				}
			} else {
				content, err := buildClaudeMD(supportAgents, supportSkills, opts.language, effectiveTools, rulePublishingProfiles, ruleDeploymentModel)
				if err != nil {
					result.errors = append(result.errors, agentError{agent: "claude", err: err.Error()})
				} else {
					nextContent := content
					shouldWrite := true
					if exists(claudePath) && !opts.force && shouldPatchClaude {
						existing, readErr := os.ReadFile(claudePath)
						if readErr != nil {
							result.errors = append(result.errors, agentError{agent: "claude", err: readErr.Error()})
							shouldWrite = false
						} else {
							nextContent = patchCodexAgentsMDWithOptions(string(existing), content, opts.patch || opts.patchClaude)
						}
					}
					if shouldWrite {
						if err := os.WriteFile(claudePath, []byte(nextContent), 0o644); err != nil {
							result.errors = append(result.errors, agentError{agent: "claude", err: err.Error()})
						} else if !contains(result.installedSupport, claudePath) {
							result.installedSupport = append(result.installedSupport, claudePath)
						}
					}
				}
			}
		}

		if target == "gemini" && !disableSupportFiles {
			geminiPath := geminiMDPath(opts.projectRoot)
			shouldPatchGemini := (exists(geminiPath) && !opts.force) || opts.patch || opts.patchGemini
			if _, skipped := opts.skipSupport[geminiPath]; skipped {
				if !contains(result.declinedSupportFiles, geminiPath) {
					result.declinedSupportFiles = append(result.declinedSupportFiles, geminiPath)
				}
			} else {
				content, err := buildGeminiMD(supportAgents, supportSkills, opts.language, effectiveTools, rulePublishingProfiles, ruleDeploymentModel)
				if err != nil {
					result.errors = append(result.errors, agentError{agent: "gemini", err: err.Error()})
				} else {
					nextContent := content
					shouldWrite := true
					if exists(geminiPath) && !opts.force && shouldPatchGemini {
						existing, readErr := os.ReadFile(geminiPath)
						if readErr != nil {
							result.errors = append(result.errors, agentError{agent: "gemini", err: readErr.Error()})
							shouldWrite = false
						} else {
							nextContent = patchCodexAgentsMDWithOptions(string(existing), content, opts.patch || opts.patchGemini)
						}
					}
					if shouldWrite {
						if err := os.WriteFile(geminiPath, []byte(nextContent), 0o644); err != nil {
							result.errors = append(result.errors, agentError{agent: "gemini", err: err.Error()})
						} else if !contains(result.installedSupport, geminiPath) {
							result.installedSupport = append(result.installedSupport, geminiPath)
						}
					}
				}
			}
		}
	}

	return result
}

func buildCodexAgentsMD(agents []string, skills []string, language string, tools map[string][]string, publishingProfiles []string, deploymentModel string) (string, error) {
	lines := []string{
		"# AGENTS.md",
		"",
		"This file provides guidance to Codex (CLI and app) for working in this repository.",
		"",
	}
	lines = append(lines, repositoryFactsSection()...)
	lines = append(lines,
		"",
		"## Installed agent rules",
		"",
		ballastNotice(),
		"",
	)
	lines = append(lines, renderRepositoryToolPolicyManifestLines(tools)...)
	lines = append(lines,
		"Read and follow these rule files in `.codex/rules/` when they apply:",
		"",
	)
	for _, agentID := range agents {
		suffixes, err := listRuleSuffixes(agentID, language)
		if err != nil {
			return "", err
		}
		suffixes = filterPublishingSuffixes(agentID, suffixes, publishingProfiles, deploymentModel)
		for _, suffix := range suffixes {
			base := ruleBaseName(agentID, language, suffix)
			description, _ := codexRuleDescription(agentID, language, suffix)
			if description == "" {
				description = "Rules for " + base
			}
			lines = append(lines, fmt.Sprintf("- `.codex/rules/%s.md` — %s", base, description))
		}
	}
	if len(skills) > 0 {
		lines = append(lines,
			"",
			"## Installed skills",
			"",
			ballastNotice(),
			"",
			"Read and use these skill files in `.codex/skills/` when they are relevant:",
			"",
		)
		for _, skillID := range skills {
			lines = append(lines, fmt.Sprintf("- `.codex/skills/%s/SKILL.md` — %s", skillID, skillDescription(skillID, language)))
		}
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n"), nil
}

func renderGeminiMandates() string {
	return strings.Join([]string{
		"## Gemini Mandates",
		"",
		"### Narrative Flow",
		"Always use the `update_topic` tool at the beginning of a task and when transitioning between major strategic phases. Provide a concise `title` and a detailed `summary` (5-10 sentences) that recaps completed work and outlines the immediate strategic intent.",
		"",
		"### Context Efficiency",
		"- **Surgical Reads:** Use `start_line` and `end_line` in `read_file` to minimize context usage.",
		"- **Parallelism:** Execute independent searches and reads in parallel whenever possible.",
		"- **Topic Search:** Use `grep_search` to identify points of interest before reading entire files.",
		"",
		"### Strategic Orchestration",
		"Delegate complex, repetitive, or high-volume tasks to specialized sub-agents (`codebase_investigator`, `generalist`) to keep the main session history lean and efficient.",
		"",
		"",
	}, "\n")
}

func buildGeminiMD(agents []string, skills []string, language string, tools map[string][]string, publishingProfiles []string, deploymentModel string) (string, error) {
	var sb strings.Builder
	sb.WriteString("# GEMINI.md\n\n")
	sb.WriteString("This file provides guidance to Gemini CLI for working in this repository.\n\n")

	for _, line := range repositoryFactsSection() {
		sb.WriteString(line + "\n")
	}
	sb.WriteString("\n")

	sb.WriteString("## Memory Tiering\n\n")
	sb.WriteString("Follow these routing rules for persisting long-lived facts and preferences:\n\n")
	sb.WriteString("- **Team-shared (Repository)**: Use this `GEMINI.md` file for architecture, workflows, and repo-wide rules.\n")
	sb.WriteString("- **Private (Local Setup)**: Use the private project memory (`MEMORY.md` in the ballast memory folder) for local machine notes or private workflows.\n")
	sb.WriteString("- **Global (Personal)**: Use the global personal memory (`~/.gemini/GEMINI.md`) for cross-project personal coding preferences.\n\n")

	sb.WriteString("---\n\n")
	sb.WriteString("## Installed agent rules\n\n")
	sb.WriteString(ballastNotice() + "\n\n")
	for _, line := range renderRepositoryToolPolicyManifestLines(tools) {
		sb.WriteString(line + "\n")
	}
	sb.WriteString("Read and follow these rule files in `.gemini/rules/` when they apply:\n\n")

	for _, agent := range agents {
		suffixes, err := listRuleSuffixes(agent, language)
		if err != nil {
			return "", err
		}
		suffixes = filterPublishingSuffixes(agent, suffixes, publishingProfiles, deploymentModel)
		for _, suffix := range suffixes {
			basename := ruleBaseName(agent, language, suffix)
			description, _ := codexRuleDescription(agent, language, suffix)
			if description == "" {
				description = "Rules for " + basename
			}
			sb.WriteString(fmt.Sprintf("- `.gemini/rules/%s.md` — %s\n", basename, description))
		}
	}

	if len(skills) > 0 {
		sb.WriteString("\n## Installed skills\n\n")
		sb.WriteString(ballastNotice() + "\n\n")
		sb.WriteString("Read and use these skill files in `.gemini/rules/` when they are relevant:\n\n")

		for _, skill := range skills {
			desc := skillDescription(skill, language)
			sb.WriteString(fmt.Sprintf("- `.gemini/rules/%s.md` — %s\n", skill, desc))
		}
	}

	sb.WriteString("\n")
	return sb.String(), nil
}

func buildClaudeMD(agents []string, skills []string, language string, tools map[string][]string, publishingProfiles []string, deploymentModel string) (string, error) {
	lines := []string{
		"# CLAUDE.md",
		"",
		"This file provides guidance to Claude Code for working in this repository.",
		"",
	}
	lines = append(lines, repositoryFactsSection()...)
	lines = append(lines,
		"",
		"## Installed agent rules",
		"",
		ballastNotice(),
		"",
	)
	lines = append(lines, renderRepositoryToolPolicyManifestLines(tools)...)
	lines = append(lines,
		"Read and follow these rule files in `.claude/rules/` when they apply:",
		"",
	)
	for _, agentID := range agents {
		suffixes, err := listRuleSuffixes(agentID, language)
		if err != nil {
			return "", err
		}
		suffixes = filterPublishingSuffixes(agentID, suffixes, publishingProfiles, deploymentModel)
		for _, suffix := range suffixes {
			base := ruleBaseName(agentID, language, suffix)
			description, _ := codexRuleDescription(agentID, language, suffix)
			if description == "" {
				description = "Rules for " + base
			}
			lines = append(lines, fmt.Sprintf("- `.claude/rules/%s.md` — %s", base, description))
		}
	}
	if len(skills) > 0 {
		lines = append(lines,
			"",
			"## Installed skills",
			"",
			ballastNotice(),
			"",
			"These skills are registered with Claude Code. Invoke one by name (for example `/ballast-audit`) when it is relevant:",
			"",
		)
		for _, skillID := range skills {
			lines = append(lines, fmt.Sprintf("- `/%s` — %s", skillID, skillDescription(skillID, language)))
		}
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n"), nil
}

func ballastNotice() string {
	return "Created by [Ballast](https://github.com/everydaydevopsio/ballast) v" + ballastVersion + ". Do not edit this section."
}

func repositoryFactsSection() []string {
	if overridePath := strings.TrimSpace(os.Getenv("BALLAST_REPOSITORY_FACTS_FILE")); overridePath != "" {
		type factsPayload struct {
			RepositoryFactsSection []string `json:"repositoryFactsSection"`
		}
		content, err := os.ReadFile(overridePath)
		if err == nil {
			var payload factsPayload
			if json.Unmarshal(content, &payload) == nil && len(payload.RepositoryFactsSection) > 0 {
				return payload.RepositoryFactsSection
			}
		}
	}
	return []string{
		"## Repository Facts",
		"",
		"Use this section for durable repo-specific facts that agents repeatedly need. Prefer facts stored here over re-deriving them with shell commands on every task.",
		"",
		"Keep only stable, reviewable metadata here. Do not store secrets, credentials, or ephemeral runtime state.",
		"",
		"Suggested facts to record:",
		"",
		"- Canonical GitHub repo: `<OWNER/REPO>`",
		"- Default branch: `<main>`",
		"- Primary package manager: `<pnpm | npm | yarn | uv | go>`",
		"- Version-file locations agents should check first: `<.nvmrc, packageManager, pyproject.toml, go.mod, etc.>`",
		"- Canonical config files: `<paths agents should read before falling back to discovery>`",
		"- Primary CI workflows: `<workflow filenames>`",
		"- Primary release/publish workflows: `<workflow filenames>`",
		"- Deployment owner and promotion target: `<team, GitOps repository, and environments, or none>`",
		"- Preferred build/test/lint/format/coverage commands: `<commands>`",
		"- Coverage threshold: `<value>`",
		"- Generated or protected paths agents should avoid editing directly: `<paths>`",
		"",
		"Update this section when those facts change. If live runtime state is required, discover it separately instead of treating it as a durable repo fact.",
	}
}

func extractDescriptionFromFrontmatter(frontmatter string) *string {
	normalized := normalizeLineEndings(frontmatter)
	lines := strings.Split(normalized, "\n")
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "description:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(trimmed, "description:"))
		if value == "" {
			return nil
		}
		if value == ">" || value == "|" || value == ">-" || value == "|-" || value == ">+" || value == "|+" {
			return extractFoldedDescription(lines, index+1, value)
		}
		description := strings.TrimSpace(strings.Trim(value, `"'`))
		if description == "" {
			return nil
		}
		return &description
	}
	match := descriptionRegex.FindStringSubmatch(normalized)
	if len(match) < 2 {
		return nil
	}
	description := strings.TrimSpace(strings.Trim(match[1], `"'`))
	if description == "" {
		return nil
	}
	return &description
}

func extractFoldedDescription(lines []string, start int, style string) *string {
	values := []string{}
	for index := start; index < len(lines); index++ {
		line := lines[index]
		if strings.TrimSpace(line) == "" {
			if len(values) == 0 {
				continue
			}
			values = append(values, "")
			continue
		}
		if len(line)-len(strings.TrimLeft(line, " ")) < 2 {
			break
		}
		values = append(values, strings.TrimSpace(line))
	}
	if len(values) == 0 {
		return nil
	}
	parts := []string{}
	if strings.HasPrefix(style, ">") {
		for _, value := range values {
			if value == "" {
				continue
			}
			parts = append(parts, value)
		}
		description := strings.TrimSpace(strings.Join(parts, " "))
		if description == "" {
			return nil
		}
		return &description
	}
	description := strings.TrimSpace(strings.Join(values, "\n"))
	if description == "" {
		return nil
	}
	return &description
}

func codexRuleDescription(agentID, language, suffix string) (string, error) {
	frontmatter, err := readTemplate(agentID, language, "cursor-frontmatter.yaml", suffix)
	if err != nil {
		return "", err
	}
	description := extractDescriptionFromFrontmatter(frontmatter)
	if description == nil {
		return "", nil
	}
	return *description, nil
}

func readSkillContent(skillID, language string) (string, error) {
	bytes, err := readSkillFile(path.Join(skillDir(skillID, language), "SKILL.md"))
	if err != nil {
		return "", fmt.Errorf("skill %q missing SKILL.md", skillID)
	}
	return string(bytes), nil
}

func splitSkillDocument(content string) (string, string) {
	normalized := normalizeLineEndings(content)
	match := frontmatterRegex.FindStringSubmatchIndex(normalized)
	if match == nil || match[0] != 0 {
		return "", strings.TrimLeft(normalized, "\n\t ")
	}
	frontmatter := strings.TrimRight(normalized[match[0]:match[1]], "\n")
	body := strings.TrimLeft(normalized[match[1]:], "\n\t ")
	return frontmatter, body
}

func skillDescription(skillID, language string) string {
	content, err := readSkillContent(skillID, language)
	if err != nil {
		return "Skill " + skillID
	}
	frontmatter, _ := splitSkillDocument(content)
	if frontmatter == "" {
		return "Skill " + skillID
	}
	description := extractDescriptionFromFrontmatter(frontmatter)
	if description == nil {
		return "Skill " + skillID
	}
	return *description
}

func buildCursorSkillFormat(skillID, language string) (string, error) {
	content, err := readSkillContent(skillID, language)
	if err != nil {
		return "", err
	}
	_, body := splitSkillDocument(content)
	return fmt.Sprintf("---\ndescription: %q\nalwaysApply: false\n---\n\n<!-- %s -->\n\n%s\n", skillDescription(skillID, language), ballastNotice(), strings.TrimRight(body, "\n")), nil
}

func buildSkillMarkdown(skillID, language string) (string, error) {
	content, err := readSkillContent(skillID, language)
	if err != nil {
		return "", err
	}
	_, body := splitSkillDocument(content)
	return "<!-- " + ballastNotice() + " -->\n\n" + strings.TrimRight(body, "\n") + "\n", nil
}

func buildSkillDirectoryMarkdown(skillID, language string) (string, error) {
	content, err := readSkillContent(skillID, language)
	if err != nil {
		return "", err
	}
	frontmatter, body := splitSkillDocument(content)
	if frontmatter == "" {
		return "<!-- " + ballastNotice() + " -->\n\n" + strings.TrimRight(body, "\n") + "\n", nil
	}
	return frontmatter + "\n\n<!-- " + ballastNotice() + " -->\n\n" + strings.TrimRight(body, "\n") + "\n", nil
}

func copySkillResources(skillID, language, destinationDir string) error {
	sourceDir := skillDir(skillID, language)
	// Clear managed entries first so each is replaced rather than merged into:
	// copying into an existing directory leaves files deleted upstream inside
	// it, which a top-level sweep cannot see.
	if err := clearManagedSkillResources(sourceDir, destinationDir); err != nil {
		return err
	}
	if err := copyCodexSkillResourceDir(sourceDir, destinationDir); err != nil {
		return err
	}
	return reconcileSkillResources(sourceDir, destinationDir)
}

// managedSkillResourceNames lists a skill's resource entries. Skill content is
// served from the embedded FS unless BALLAST_REPO_ROOT overrides it, so this
// must resolve the same way copyCodexSkillResourceDir does rather than
// stat'ing the embedded path on disk.
func managedSkillResourceNames(sourceDir string) ([]string, error) {
	entries, err := fs.ReadDir(embeddedSkillsFS, sourceDir)
	if overrideRoot := repoRootOverride(); overrideRoot != "" {
		entries, err = os.ReadDir(filepath.Join(overrideRoot, filepath.FromSlash(sourceDir)))
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Name() == "SKILL.md" || entry.Name() == "claude-settings.json" {
			continue
		}
		names = append(names, entry.Name())
	}
	return names, nil
}

func clearManagedSkillResources(sourceDir, destinationDir string) error {
	names, err := managedSkillResourceNames(sourceDir)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := os.RemoveAll(filepath.Join(destinationDir, name)); err != nil {
			return err
		}
	}
	return nil
}

// reconcileSkillResources removes destination entries the source no longer
// has. A skill directory is Ballast-managed output, so copying alone would
// leave a resource deleted upstream in place on every future refresh.
func reconcileSkillResources(sourceDir, destinationDir string) error {
	names, err := managedSkillResourceNames(sourceDir)
	if err != nil {
		return err
	}
	managed := map[string]bool{}
	for _, name := range names {
		managed[name] = true
	}
	destEntries, err := os.ReadDir(destinationDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, entry := range destEntries {
		if entry.Name() == "SKILL.md" || managed[entry.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(destinationDir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyCodexSkillResourceDir(sourceDir, destinationDir string) error {
	entries, err := fs.ReadDir(embeddedSkillsFS, sourceDir)
	if overrideRoot := repoRootOverride(); overrideRoot != "" {
		entries, err = os.ReadDir(filepath.Join(overrideRoot, filepath.FromSlash(sourceDir)))
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == "SKILL.md" || entry.Name() == "claude-settings.json" {
			continue
		}
		source := path.Join(sourceDir, entry.Name())
		destination := filepath.Join(destinationDir, entry.Name())
		if entry.IsDir() {
			if err := os.MkdirAll(destination, 0o755); err != nil {
				return err
			}
			if err := copyCodexSkillResourceDir(source, destination); err != nil {
				return err
			}
			continue
		}
		data, err := readSkillFile(source)
		if err != nil {
			return err
		}
		if err := os.WriteFile(destination, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// buildClaudeSkill packages a skill as a claude.ai Agent Skills zip bundle.
// This is not what Claude Code installs -- it discovers directories, see
// skillDestination -- and is kept for publishing bundles to claude.ai.
func normalizeLineEndings(content string) string {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	return strings.ReplaceAll(content, "\r", "\n")
}

func splitFrontmatterDocument(content string) (string, string) {
	normalized := normalizeLineEndings(content)
	match := frontmatterRegex.FindStringSubmatchIndex(normalized)
	if match == nil || match[0] != 0 {
		return "", strings.TrimLeft(normalized, "\n\t ")
	}
	frontmatter := strings.TrimRight(normalized[match[0]:match[1]], "\n")
	body := strings.TrimLeft(normalized[match[1]:], "\n\t ")
	return frontmatter, body
}

func extractFrontmatterYAML(frontmatter string) string {
	match := frontmatterRegex.FindStringSubmatch(frontmatter)
	if len(match) < 2 {
		return ""
	}
	return match[1]
}

func parseTopLevelYAMLBlocks(yamlContent string) (string, []yamlBlock) {
	lines := strings.Split(normalizeLineEndings(yamlContent), "\n")
	blocks := make([]yamlBlock, 0)
	preamble := make([]string, 0)
	currentKey := ""
	currentLines := make([]string, 0)
	flush := func() {
		if currentKey != "" {
			blocks = append(blocks, yamlBlock{
				key:  currentKey,
				text: strings.TrimRight(strings.Join(currentLines, "\n"), "\n"),
			})
		}
		currentKey = ""
		currentLines = currentLines[:0]
	}

	for _, line := range lines {
		if match := topLevelYAMLKeyRegex.FindStringSubmatch(line); len(match) == 3 {
			flush()
			currentKey = match[1]
			currentLines = append(currentLines, line)
			continue
		}
		if currentKey == "" {
			preamble = append(preamble, line)
			continue
		}
		currentLines = append(currentLines, line)
	}
	flush()

	return strings.TrimSpace(strings.Join(preamble, "\n")), blocks
}

func splitNestedYAMLBlock(block string) (string, string, int, bool) {
	lines := strings.Split(block, "\n")
	if len(lines) < 2 {
		return "", "", 0, false
	}
	bodyLines := lines[1:]
	nonEmpty := make([]string, 0, len(bodyLines))
	for _, line := range bodyLines {
		if strings.TrimSpace(line) != "" {
			nonEmpty = append(nonEmpty, line)
		}
	}
	if len(nonEmpty) == 0 {
		return "", "", 0, false
	}
	indent := -1
	for _, line := range nonEmpty {
		currentIndent := len(line) - len(strings.TrimLeft(line, " "))
		if indent < 0 || currentIndent < indent {
			indent = currentIndent
		}
	}
	if indent <= 0 {
		return "", "", 0, false
	}
	dedented := make([]string, 0, len(bodyLines))
	for _, line := range bodyLines {
		if strings.TrimSpace(line) == "" {
			dedented = append(dedented, "")
			continue
		}
		dedented = append(dedented, line[indent:])
	}
	for _, line := range dedented {
		if strings.HasPrefix(line, "- ") {
			return "", "", 0, false
		}
	}
	return lines[0], strings.TrimRight(strings.Join(dedented, "\n"), "\n"), indent, true
}

func mergeYAMLBlocks(existingBlock, canonicalBlock string) string {
	existingHeader, existingBody, _, existingOK := splitNestedYAMLBlock(existingBlock)
	_, canonicalBody, canonicalIndent, canonicalOK := splitNestedYAMLBlock(canonicalBlock)
	if !existingOK || !canonicalOK {
		return existingBlock
	}
	mergedBody, ok := mergeYAMLMappingContent(existingBody, canonicalBody)
	if !ok {
		return existingBlock
	}
	lines := []string{existingHeader}
	for _, line := range strings.Split(mergedBody, "\n") {
		if line == "" {
			lines = append(lines, "")
			continue
		}
		lines = append(lines, strings.Repeat(" ", canonicalIndent)+line)
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

// supersededFrontmatterValues lists frontmatter values Ballast once generated
// whose wording has since changed. They are compared on the decoded scalar
// with whitespace collapsed, so a value a YAML writer folded across lines, or
// wrote as a block scalar, still matches and gives way to the canonical value.
var supersededFrontmatterValues = map[string][]string{
	"description": {"Branch-local TODO tracking - manage tasks/todo.md and triage before PR"},
}

// yamlScalarValue decodes a top-level scalar block ("key: value" with any
// continuation lines, quotes, or a folded/literal block indicator) to its
// value with whitespace collapsed. It is deliberately loose: it is only used
// to compare against known legacy values.
func yamlScalarValue(blockText string) string {
	_, rest, found := strings.Cut(blockText, ":")
	if !found {
		return ""
	}
	lines := strings.Split(rest, "\n")
	first := strings.TrimSpace(lines[0])
	for _, indicator := range []string{">-", ">+", ">", "|-", "|+", "|"} {
		if first == indicator || strings.HasPrefix(first, indicator+" ") {
			// Block scalar: the indicator line may carry a comment; the
			// content lines hold no comments ("#" is literal there).
			return strings.Join(strings.Fields(strings.Join(lines[1:], " ")), " ")
		}
	}
	value := strings.Join(strings.Fields(rest), " ")
	if value != "" && (value[0] == '\'' || value[0] == '"') {
		// Quoted scalar, optionally followed by a comment.
		if decoded, ok := decodeYAMLQuotedScalar(value); ok {
			return decoded
		}
		return value
	}
	// Plain scalar: " #" starts a comment.
	if index := strings.Index(value, " #"); index >= 0 {
		value = strings.TrimSpace(value[:index])
	}
	return value
}

// decodeYAMLQuotedScalar scans forward from the opening quote to the real
// closing delimiter, honouring YAML escapes (” inside single quotes, a
// backslash inside double quotes), and accepts only a comment after it. A
// quote inside a trailing comment (such as an apostrophe) is never taken as
// the closing delimiter.
func decodeYAMLQuotedScalar(value string) (string, bool) {
	quote := value[0]
	var decoded strings.Builder
	for i := 1; i < len(value); i++ {
		c := value[i]
		switch {
		case quote == '\'' && c == '\'' && i+1 < len(value) && value[i+1] == '\'':
			decoded.WriteByte('\'')
			i++
		case quote == '"' && c == '\\' && i+1 < len(value):
			decoded.WriteByte(value[i+1])
			i++
		case c == quote:
			after := strings.TrimSpace(value[i+1:])
			if after == "" || strings.HasPrefix(after, "#") {
				return decoded.String(), true
			}
			return "", false
		default:
			decoded.WriteByte(c)
		}
	}
	return "", false
}

func isSupersededYAMLBlock(key, blockText string) bool {
	legacy, ok := supersededFrontmatterValues[key]
	if !ok {
		return false
	}
	return slices.Contains(legacy, yamlScalarValue(blockText))
}

func mergeYAMLMappingContent(existingYAML, canonicalYAML string) (string, bool) {
	existingPreamble, existingBlocks := parseTopLevelYAMLBlocks(existingYAML)
	canonicalPreamble, canonicalBlocks := parseTopLevelYAMLBlocks(canonicalYAML)
	if len(canonicalBlocks) == 0 {
		return "", false
	}
	existingByKey := make(map[string]string, len(existingBlocks))
	canonicalKeys := make(map[string]struct{}, len(canonicalBlocks))
	for _, block := range existingBlocks {
		existingByKey[block.key] = block.text
	}

	parts := make([]string, 0, len(existingBlocks)+len(canonicalBlocks)+1)
	preamble := canonicalPreamble
	if preamble == "" {
		preamble = existingPreamble
	}
	if preamble != "" {
		parts = append(parts, preamble)
	}
	for _, block := range canonicalBlocks {
		canonicalKeys[block.key] = struct{}{}
		if existing, ok := existingByKey[block.key]; ok && !isSupersededYAMLBlock(block.key, existing) {
			parts = append(parts, mergeYAMLBlocks(existing, block.text))
		} else {
			parts = append(parts, block.text)
		}
	}
	for _, block := range existingBlocks {
		if _, ok := canonicalKeys[block.key]; !ok {
			parts = append(parts, block.text)
		}
	}
	return strings.TrimRight(strings.Join(parts, "\n"), "\n"), true
}

func mergeFrontmatter(existingFrontmatter, canonicalFrontmatter string) string {
	switch {
	case canonicalFrontmatter == "":
		return existingFrontmatter
	case existingFrontmatter == "":
		return canonicalFrontmatter
	}

	existingYAML := extractFrontmatterYAML(existingFrontmatter)
	canonicalYAML := extractFrontmatterYAML(canonicalFrontmatter)
	if existingYAML == "" || canonicalYAML == "" {
		return existingFrontmatter
	}
	mergedYAML, ok := mergeYAMLMappingContent(existingYAML, canonicalYAML)
	if !ok {
		return existingFrontmatter
	}
	return "---\n" + mergedYAML + "\n---"
}

func parseMarkdownBody(content string) (string, []markdownSection) {
	lines := strings.Split(normalizeLineEndings(content), "\n")
	type pos struct {
		index   int
		heading string
	}
	var headings []pos
	for i, line := range lines {
		if strings.HasPrefix(line, "## ") {
			headings = append(headings, pos{index: i, heading: line})
		}
	}
	if len(headings) == 0 {
		return strings.TrimSpace(content), nil
	}
	intro := strings.TrimSpace(strings.Join(lines[:headings[0].index], "\n"))
	sections := make([]markdownSection, 0, len(headings))
	for i, item := range headings {
		end := len(lines)
		if i+1 < len(headings) {
			end = headings[i+1].index
		}
		text := strings.TrimSpace(strings.Join(lines[item.index:end], "\n"))
		sections = append(sections, markdownSection{heading: item.heading, text: text})
	}
	return intro, sections
}

// supersededRuleLines lists exact lines Ballast once generated whose policy
// has since changed. A user-edited rule keeps its own text through the merge,
// so these legacy lines (frontmatter included) are rewritten in place; any
// line the user added is left alone.
var supersededRuleLines = [][2]string{
	{
		"Keep `tasks/todo.md` aligned with the structured execution template, and make sure outstanding work is resolved or promoted before a PR is completed.",
		"Keep `tasks/todo.md` aligned with the structured execution template, and consolidate outstanding work into the configured task system during the PR, then delete the file before merge.",
	},
	{
		"Manage `tasks/todo.md` during branch work. Triage all unchecked items before creating a PR.",
		"Manage `tasks/todo.md` during branch work. Consolidate unchecked items into the task system during the PR, then delete the file before merge.",
	},
	{
		"- **Branch TODO triage**: track branch work in `tasks/todo.md`; before creating a PR, resolve, promote (to the configured task system), or remove every unchecked item.",
		"- **Branch TODO consolidation**: track branch work in `tasks/todo.md`, one per branch; during the PR, resolve or remove obsolete items, promote still-relevant work to the configured tracker or an approved durable project artifact when no tracker is configured, retain the TODO until recorded, then delete the file before merge.",
	},
	{
		"**Severity:** <Critical|High|Medium|Low>",
		"**Severity:** <High|Medium|Low>",
	},
	{
		"- `tasks/todo.md` may merge into `main` as the record of branch work.",
		"- `tasks/todo.md` does not merge into the default branch; the PR description and linked issues are the durable record.",
	},
	{
		"- Items promoted to tracked issues should include the issue URL before the PR is merged.",
		"- Items promoted to tracked issues must have their issue URLs in the PR description before the PR is merged.",
	},
	{
		"description: 'Branch-local TODO tracking - manage tasks/todo.md and triage before PR'",
		"description: 'Branch-local TODO tracking - manage tasks/todo.md and consolidate it during the PR'",
	},
	{
		"description: Branch-local TODO tracking - manage tasks/todo.md and triage before PR",
		"description: Branch-local TODO tracking - manage tasks/todo.md and consolidate it during the PR",
	},
}

// supersededSection describes a Ballast-generated section that canonical
// output no longer carries. signature is a line of the generated body, so a
// user-authored section that merely reuses the heading is preserved.
// legacyLines are stripped and whatever a team added moves into carryTo;
// without legacyLines the whole section is dropped.
type supersededSection struct {
	heading     string
	signature   string
	legacyLines []string
	carryTo     string
}

var supersededSections = []supersededSection{
	{heading: "## Repository Tool Policy", signature: "Check `.rulesrc.json` `tools` before adding, installing, or running language tooling."},
	{
		heading:   "## Before Creating a PR",
		signature: "When preparing a PR, check `tasks/todo.md` for unchecked execution checklist items",
		legacyLines: []string{
			"When preparing a PR, check `tasks/todo.md` for unchecked execution checklist items, unresolved acceptance criteria, missing test evidence, and unfinished outcome notes.",
			"Do not proceed with the PR until each remaining item has been triaged:",
			"1. Resolve it now.",
			"2. Promote it to the configured task system and record the issue link.",
			"3. Remove it only if it is no longer relevant.",
		},
		carryTo: "## PR Consolidation and Cleanup",
	},
}

var excessBlankLines = regexp.MustCompile(`\n{3,}`)

func replaceSupersededLines(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		for _, pair := range supersededRuleLines {
			if line == pair[0] {
				lines[i] = pair[1]
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

// supersededRemnant reports whether a section is a superseded Ballast section
// and, if so, the team-added text left after stripping generated lines and
// where to carry it.
func supersededRemnant(heading, text string) (remnant, carryTo string, superseded bool) {
	for _, rule := range supersededSections {
		if heading != rule.heading || !strings.Contains(text, rule.signature) {
			continue
		}
		if len(rule.legacyLines) == 0 {
			return "", "", true
		}
		legacy := make(map[string]struct{}, len(rule.legacyLines))
		for _, line := range rule.legacyLines {
			legacy[line] = struct{}{}
		}
		lines := strings.Split(text, "\n")[1:]
		kept := make([]string, 0, len(lines))
		for _, line := range lines {
			if _, ok := legacy[strings.TrimRight(line, " \t")]; ok {
				continue
			}
			kept = append(kept, line)
		}
		remnant = strings.TrimSpace(excessBlankLines.ReplaceAllString(strings.Join(kept, "\n"), "\n\n"))
		return remnant, rule.carryTo, true
	}
	return "", "", false
}

func mergeMarkdownBodies(existing, canonical string) string {
	if strings.TrimSpace(existing) == "" {
		return normalizeLineEndings(canonical)
	}
	existing = normalizeLineEndings(existing)
	existingIntro, existingSections := parseMarkdownBody(existing)
	canonicalIntro, canonicalSections := parseMarkdownBody(canonical)
	existingByHeading := make(map[string]string, len(existingSections))
	canonicalHeadings := make(map[string]struct{}, len(canonicalSections))
	for _, section := range existingSections {
		existingByHeading[section.heading] = section.text
	}
	for _, section := range canonicalSections {
		canonicalHeadings[section.heading] = struct{}{}
	}

	// Drop stale Ballast-generated sections instead of preserving them like
	// user-authored ones, but carry any team additions into the replacement.
	carried := map[string][]string{}
	trailing := make([]string, 0, len(existingSections))
	for _, section := range existingSections {
		if _, ok := canonicalHeadings[section.heading]; ok {
			continue
		}
		remnant, carryTo, superseded := supersededRemnant(section.heading, section.text)
		if !superseded {
			trailing = append(trailing, section.text)
			continue
		}
		if remnant == "" {
			continue
		}
		if _, ok := canonicalHeadings[carryTo]; ok && carryTo != "" {
			carried[carryTo] = append(carried[carryTo], remnant)
		} else {
			trailing = append(trailing, section.heading+"\n\n"+remnant)
		}
	}

	parts := make([]string, 0, len(existingSections)+len(canonicalSections)+1)
	intro := existingIntro
	if intro == "" {
		intro = canonicalIntro
	}
	if intro != "" {
		parts = append(parts, intro)
	}
	for _, section := range canonicalSections {
		text := section.text
		if existingText, ok := existingByHeading[section.heading]; ok {
			text = existingText
		}
		if extra := carried[section.heading]; len(extra) > 0 {
			text = strings.Join(append([]string{text}, extra...), "\n\n")
		}
		parts = append(parts, text)
	}
	parts = append(parts, trailing...)
	return strings.TrimRight(strings.Join(parts, "\n\n"), "\n") + "\n"
}

func patchRuleContent(existing, canonical, target string) string {
	if strings.TrimSpace(existing) == "" {
		return normalizeLineEndings(canonical)
	}
	// A rule whose checksum marker still verifies has never been user-edited;
	// replace it wholesale so removed Ballast-generated sections do not linger
	// as preserved "user" sections. Only edited files get the section merge.
	// Verify against normalized line endings so a CRLF checkout (for example
	// via git autocrlf) still counts as pristine.
	if verifyRuleChecksum(normalizeLineEndings(existing)) {
		return normalizeLineEndings(canonical)
	}
	existing = replaceSupersededLines(normalizeLineEndings(existing))
	if target == "cursor" || target == "opencode" {
		existingFrontmatter, existingBody := splitFrontmatterDocument(existing)
		canonicalFrontmatter, canonicalBody := splitFrontmatterDocument(canonical)
		frontmatter := mergeFrontmatter(existingFrontmatter, canonicalFrontmatter)
		body := mergeMarkdownBodies(existingBody, canonicalBody)
		switch {
		case frontmatter != "":
			return frontmatter + "\n\n" + body
		default:
			return body
		}
	}
	return mergeMarkdownBodies(existing, canonical)
}

func findSectionRange(content, heading string) (int, int, bool) {
	ranges := findSectionRanges(content, heading)
	if len(ranges) == 0 {
		return 0, 0, false
	}
	return ranges[0].start, ranges[0].end, true
}

type sectionRange struct {
	start int
	end   int
}

func findSectionRanges(content, heading string) []sectionRange {
	normalized := normalizeLineEndings(content)
	lines := strings.SplitAfter(normalized, "\n")
	position := 0
	marker := "## " + heading
	inCodeFence := false
	type headingPosition struct {
		line  string
		start int
	}
	headings := []headingPosition{}

	for _, line := range lines {
		trimmed := strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(strings.TrimSpace(trimmed), "```") {
			inCodeFence = !inCodeFence
		}
		if !inCodeFence && strings.HasPrefix(trimmed, "## ") {
			headings = append(headings, headingPosition{line: trimmed, start: position})
		}
		position += len(line)
	}

	ranges := []sectionRange{}
	for index, headingPosition := range headings {
		if headingPosition.line != marker {
			continue
		}
		end := len(normalized)
		if index+1 < len(headings) {
			end = headings[index+1].start
		}
		ranges = append(ranges, sectionRange{start: headingPosition.start, end: end})
	}
	return ranges
}

func patchCodexAgentsMD(existing, canonical string) string {
	return patchCodexAgentsMDWithOptions(existing, canonical, true)
}

func hasBallastManagedNotice(section string) bool {
	return (strings.Contains(section, "Created by [Ballast]") || strings.Contains(section, "Created by Ballast.")) &&
		strings.Contains(section, "Do not edit this section.")
}

var repositoryFactLineRegex = regexp.MustCompile("^- ([^:`]+): `([^`]*)`$")

func isPlaceholderFactValue(value string) bool {
	return strings.HasPrefix(value, "<") && strings.HasSuffix(value, ">")
}

// fillPlaceholderRepositoryFacts fills still-unfilled `<placeholder>` fact
// lines in the existing Repository Facts section with discovered values from
// the canonical section. Lines a user has populated are never touched, and
// facts discovery could not resolve stay as placeholders.
func fillPlaceholderRepositoryFacts(existing, canonical string) string {
	existingStart, existingEnd, existingOK := findSectionRange(existing, "Repository Facts")
	canonicalStart, canonicalEnd, canonicalOK := findSectionRange(canonical, "Repository Facts")
	if !existingOK || !canonicalOK {
		return existing
	}

	discovered := map[string]string{}
	for _, line := range strings.Split(canonical[canonicalStart:canonicalEnd], "\n") {
		parts := repositoryFactLineRegex.FindStringSubmatch(line)
		if len(parts) != 3 || isPlaceholderFactValue(parts[2]) {
			continue
		}
		discovered[parts[1]] = line
	}
	if len(discovered) == 0 {
		return existing
	}

	lines := strings.Split(existing[existingStart:existingEnd], "\n")
	for i, line := range lines {
		parts := repositoryFactLineRegex.FindStringSubmatch(line)
		if len(parts) != 3 || !isPlaceholderFactValue(parts[2]) {
			continue
		}
		if replacement, ok := discovered[parts[1]]; ok {
			lines[i] = replacement
		}
	}
	return existing[:existingStart] + strings.Join(lines, "\n") + existing[existingEnd:]
}

func patchCodexAgentsMDWithOptions(existing, canonical string, replaceUnmanagedSections bool) string {
	if strings.TrimSpace(existing) == "" {
		return normalizeLineEndings(canonical)
	}
	existing = normalizeLineEndings(existing)
	canonical = normalizeLineEndings(canonical)
	current := fillPlaceholderRepositoryFacts(existing, canonical)
	for _, heading := range []string{"Installed agent rules", "Installed skills"} {
		canonicalStart, canonicalEnd, ok := findSectionRange(canonical, heading)
		if !ok {
			continue
		}
		canonicalSection := strings.TrimRight(canonical[canonicalStart:canonicalEnd], "\n")
		var existingRange sectionRange
		found := false
		for _, candidate := range findSectionRanges(current, heading) {
			if replaceUnmanagedSections || hasBallastManagedNotice(current[candidate.start:candidate.end]) {
				existingRange = candidate
				found = true
				break
			}
		}
		if !found {
			current = strings.TrimRight(current, "\n") + "\n\n" + canonicalSection + "\n"
			continue
		}
		current = joinSupportSectionParts(
			current[:existingRange.start],
			canonicalSection,
			current[existingRange.end:],
		)
	}
	return current
}

func joinSupportSectionParts(prefix, section, suffix string) string {
	return strings.TrimRight(
		strings.TrimRight(prefix, "\n")+"\n\n"+
			section+"\n\n"+
			strings.TrimLeft(suffix, "\n"),
		"\n",
	) + "\n"
}

func buildContent(agentID, target, language, suffix, hookMode, hookRunner, taskSystem, deploymentModel string, options ...buildOptions) (string, error) {
	content, err := readContent(agentID, language, suffix, hookMode, hookRunner, taskSystem, deploymentModel)
	if err != nil {
		return "", err
	}
	buildOpts := buildOptions{}
	if len(options) > 0 {
		buildOpts = options[0]
	}
	content = applyCoreCommandsGuidance(content, agentID, language, buildOpts.languages)
	content = applyConditionalTokenBlocks(content, "TARGET", func(name string) bool { return name == target })
	// Manifest-bearing targets (claude, codex, gemini) get the tool policy once
	// in their manifest's "Installed agent rules" section instead of per rule.
	withToolPolicy := func(rendered string) string {
		return insertRepositoryToolPolicy(rendered, buildOpts.tools)
	}
	switch target {
	case "cursor":
		front, err := readTemplate(agentID, language, "cursor-frontmatter.yaml", suffix)
		if err != nil {
			return "", err
		}
		front = applyHookTemplateVariables(front, agentID, language, hookMode)
		front = applyTaskSystemVariables(front, agentID, taskSystem)
		return addRuleMarker(withToolPolicy(front+"\n"+content), ruleMarkerID(agentID, language, suffix)), nil
	case "claude":
		header, err := readTemplate(agentID, language, "claude-header.md", suffix)
		if err != nil {
			return "", err
		}
		header = applyTaskSystemVariables(header, agentID, taskSystem)
		return addRuleMarker(header+content, ruleMarkerID(agentID, language, suffix)), nil
	case "gemini":
		header, err := readTemplate(agentID, language, "gemini-header.md", suffix)
		if err != nil {
			header, err = readTemplate(agentID, language, "claude-header.md", suffix)
			if err != nil {
				header, err = readTemplate(agentID, language, "codex-header.md", suffix)
				if err != nil {
					return "", err
				}
			}
		}
		header = applyTaskSystemVariables(header, agentID, taskSystem)
		return addRuleMarker(header+"\n---\n\n"+renderGeminiMandates()+content, ruleMarkerID(agentID, language, suffix)), nil
	case "opencode":
		front, err := readTemplate(agentID, language, "opencode-frontmatter.yaml", suffix)
		if err != nil {
			return "", err
		}
		front = applyTaskSystemVariables(front, agentID, taskSystem)
		return addRuleMarker(withToolPolicy(front+"\n"+content), ruleMarkerID(agentID, language, suffix)), nil
	case "codex":
		header, err := readTemplate(agentID, language, "codex-header.md", suffix)
		if err != nil {
			header, err = readTemplate(agentID, language, "claude-header.md", suffix)
			if err != nil {
				return "", err
			}
		}
		header = applyTaskSystemVariables(header, agentID, taskSystem)
		return addRuleMarker(header+content, ruleMarkerID(agentID, language, suffix)), nil
	default:
		return "", fmt.Errorf("unknown target: %s", target)
	}
}

func renderRepositoryToolPolicy(tools map[string][]string) string {
	normalized := normalizeLanguageTools(tools)
	if len(normalized) == 0 {
		return ""
	}
	languages := make([]string, 0, len(normalized))
	for language := range normalized {
		languages = append(languages, language)
	}
	sort.Strings(languages)

	formatted := make([]string, 0, len(languages))
	for _, language := range languages {
		formatted = append(formatted, language+"="+strings.Join(normalized[language], ","))
	}

	lines := []string{
		"## Repository Tool Policy",
		"",
		"- Check `.rulesrc.json` `tools` before adding, installing, or running language tooling.",
		"- Configured tools: " + strings.Join(formatted, "; ") + ".",
	}
	if slices.Contains(normalized["python"], "uv") {
		lines = append(lines, "- For Python commands, prefer `uv run <command>` and `uv add ...` over bare `python`, `pip`, `pytest`, `ruff`, or `mypy` when the command is project-scoped.")
	}
	if slices.Contains(normalized["typescript"], "pnpm") {
		lines = append(lines, "- For TypeScript commands, prefer `pnpm`/`pnpm exec` over `npm`/`npx` when the command is project-scoped.")
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n") + "\n"
}

func insertRepositoryToolPolicy(content string, tools map[string][]string) string {
	policy := renderRepositoryToolPolicy(tools)
	if policy == "" || strings.Contains(content, "## Repository Tool Policy") {
		return content
	}

	prefix := ""
	body := content
	if match := frontmatterRegex.FindString(content); match != "" {
		prefix = match
		body = strings.TrimPrefix(content, match)
	}
	insertAt := strings.Index(body, "\n## ")
	if insertAt == -1 {
		return prefix + policy + body
	}
	return prefix + body[:insertAt] + "\n\n" + policy + body[insertAt+1:]
}

// renderRepositoryToolPolicyManifestLines renders the tool policy as manifest
// lines nested under the managed "Installed agent rules" section (### heading
// so section patching keeps treating it as part of that section).
func renderRepositoryToolPolicyManifestLines(tools map[string][]string) []string {
	policy := renderRepositoryToolPolicy(tools)
	if policy == "" {
		return nil
	}
	lines := strings.Split(strings.TrimRight(policy, "\n"), "\n")
	lines[0] = "### Repository Tool Policy"
	return append(lines, "")
}

func ruleMarkerID(agentID, language, suffix string) string {
	parts := []string{language, agentID}
	if strings.TrimSpace(suffix) != "" {
		parts = append(parts, suffix)
	}
	return strings.Join(parts, "/")
}

func parseRuleMarker(content string) (*ruleMarker, bool) {
	matches := ruleMarkerRegex.FindStringSubmatch(content[ruleMarkerHeaderStart(content):])
	if len(matches) != 4 {
		return nil, false
	}
	return &ruleMarker{
		ruleID:   matches[1],
		version:  matches[2],
		checksum: strings.ToLower(matches[3]),
	}, true
}

func stripRuleMarker(content string) string {
	start := ruleMarkerHeaderStart(content)
	match := ruleMarkerRegex.FindStringIndex(content[start:])
	if match == nil || match[0] != 0 {
		return content
	}
	return content[:start] + content[start+match[1]:]
}

func ruleMarkerHeaderStart(content string) int {
	frontmatterRegex := regexp.MustCompile(`(?s)^---\r?\n.*?\r?\n---\r?\n?`)
	if match := frontmatterRegex.FindStringIndex(content); match != nil && match[0] == 0 {
		return match[1]
	}
	return 0
}

func calculateRuleChecksum(content string) string {
	sum := sha256.Sum256([]byte(stripRuleMarker(content)))
	return hex.EncodeToString(sum[:])
}

func verifyRuleChecksum(content string) bool {
	marker, ok := parseRuleMarker(content)
	return ok && calculateRuleChecksum(content) == marker.checksum
}

func addRuleMarker(content, ruleID string) string {
	body := stripRuleMarker(content)
	marker := fmt.Sprintf(
		`<!-- ballast:rule id="%s" version="%s" checksum="%s" -->`,
		ruleID,
		resolveVersion(),
		calculateRuleChecksum(body),
	)
	frontmatterRegex := regexp.MustCompile(`(?s)^---\r?\n.*?\r?\n---\r?\n?`)
	if match := frontmatterRegex.FindStringIndex(body); match != nil && match[0] == 0 {
		return body[:match[1]] + marker + "\n" + body[match[1]:]
	}
	return marker + "\n" + body
}

func renderGitHooksPreCommitGlob(agentID, language, hookMode string) string {
	if agentID != "git-hooks" {
		return ""
	}
	if language == "typescript" && hookMode == "husky" {
		return ""
	}
	return "  - '.pre-commit-config.yaml'"
}

// resolveCodeReviewer applies the same precedence as the other backends: an
// explicit flag, then the saved value, then an interactive prompt, then the
// default. Called only when the PR review-cycle skill is selected.
func resolveCodeReviewer(requested, saved string, nonInteractive bool, reader *bufio.Reader) (string, error) {
	if value := normalizeCodeReviewer(requested); value != "" {
		return value, nil
	}
	if value := normalizeCodeReviewer(saved); value != "" {
		return value, nil
	}
	if nonInteractive {
		return defaultCodeReviewer, nil
	}
	return promptCodeReviewer(reader)
}

// promptCodeReviewer cannot reuse promptRequiredInstallOption: that helper
// validates against a closed Allowed list, and "skill:<skill-name>" is open.
func promptCodeReviewer(reader *bufio.Reader) (string, error) {
	if reader == nil {
		reader = bufio.NewReader(os.Stdin)
	}
	allowed := strings.Join(codeReviewers, ", ")
	for {
		fmt.Printf("Code review agent for the PR review cycle [%s, or skill:<skill-name>] (default: %s): ", allowed, defaultCodeReviewer)
		response, err := reader.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) {
				if value := normalizeCodeReviewer(response); value != "" {
					return value, nil
				}
				if strings.TrimSpace(response) == "" {
					return defaultCodeReviewer, nil
				}
				fmt.Printf("Invalid code reviewer. Choose one of: %s, or skill:<skill-name>\n", allowed)
				return defaultCodeReviewer, nil
			}
			return "", err
		}
		if strings.TrimSpace(response) == "" {
			return defaultCodeReviewer, nil
		}
		if value := normalizeCodeReviewer(response); value != "" {
			return value, nil
		}
		fmt.Printf("Invalid code reviewer. Choose one of: %s, or skill:<skill-name>\n", allowed)
	}
}

// normalizeCodeReviewer lowercases a reviewer value and drops it when it is
// not usable, so a hand-edited config cannot fail the whole load.
func normalizeCodeReviewer(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if !validCodeReviewer(normalized) {
		return ""
	}
	return normalized
}

// validCodeReviewer accepts a built-in reviewer or a "skill:<name>" reference.
// A skill reference names something the user owns, so it is validated by shape
// rather than against the registry.
func validCodeReviewer(value string) bool {
	normalized := strings.ToLower(strings.TrimSpace(value))
	return contains(codeReviewers, normalized) || customCodeReviewerPattern.MatchString(normalized)
}

func normalizeDeploymentModel(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func normalizeRequiredInstallOptionValue(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func renderDeploymentModelGuidance(deploymentModel string) string {
	switch normalizeDeploymentModel(deploymentModel) {
	case "kubernetes":
		return strings.Join([]string{
			"Deployment guidance is active (`deploymentModel: kubernetes`). Apply web/API deployment workflow guidance for repositories that own this deployment model.",
			"",
			"Kubernetes deployment model:",
			"- Treat app deployment ownership as Kubernetes-native unless repo docs say otherwise.",
			"- Keep application Helm charts in the app repository under `charts/<app>/` with chart tests and schema validation.",
			"- Keep ArgoCD `Application` or `ApplicationSet` resources, environment values, and promotion state in the configured GitOps repository.",
			"- CI should publish immutable images and charts; GitOps changes should promote those versions by environment.",
		}, "\n")
	case "serverless":
		return strings.Join([]string{
			"Deployment guidance is active (`deploymentModel: serverless`). Apply web/API deployment workflow guidance for repositories that own this deployment model.",
			"",
			"Serverless deployment model:",
			"- Treat deployable apps as functions, jobs, queues, event rules, and managed cloud resources.",
			"- Keep infrastructure definitions close to the owning service unless the repo documents a shared infrastructure boundary.",
			"- CI should package immutable artifacts, run provider validation, and promote environment-specific configuration explicitly.",
		}, "\n")
	case "server":
		return strings.Join([]string{
			"Deployment guidance is active (`deploymentModel: server`). Apply web/API deployment workflow guidance for repositories that own this deployment model.",
			"",
			"Self-managed server deployment model:",
			"- Treat deployable apps as services on provisioned hosts, VMs, or bare-metal servers.",
			"- Keep systemd, process manager, reverse proxy, secrets, and rollback instructions aligned with the runtime environment.",
			"- CI should build immutable artifacts and deployment automation should perform health checks before traffic cutover.",
		}, "\n")
	case "docker":
		return strings.Join([]string{
			"Deployment guidance is active (`deploymentModel: docker`). Apply container image publishing and runtime handoff guidance for repositories that own Docker images.",
			"",
			"Docker deployment model:",
			"- Treat the Docker or OCI image as the primary deployable artifact.",
			"- Build images in CI from release tags or protected branches, publish immutable tags, and capture the digest for deployment handoff.",
			"- Support GHCR and Docker Hub explicitly; choose public or private visibility from repo policy and the image audience.",
			"- Run Dockerfile linting, image build smoke tests, and image vulnerability scans before publishing.",
			"- Do not assume systemd, SSH, Kubernetes, hosted-platform, or serverless rollout ownership unless repo docs explicitly add that layer.",
		}, "\n")
	case "hosted":
		return strings.Join([]string{
			"Deployment guidance is active (`deploymentModel: hosted`). Apply web/API deployment workflow guidance for repositories that own this deployment model.",
			"",
			"Hosted platform deployment model:",
			"- Treat deployable apps as hosted-platform workloads such as Vercel, Netlify, Railway, Render, Fly.io, or similar services.",
			"- Keep provider configuration, environment variables, preview environments, and production promotion rules documented with the app.",
			"- CI should validate builds and let the hosted platform own rollout mechanics unless the repo defines a separate release gate.",
		}, "\n")
	default:
		return "No app deployment model is configured (`deploymentModel: none`). Deployment guidance is reference-only. Deployment is inactive: keep library, SDK, CLI, and optional container publishing guidance active, but do not create deploy-on-main workflows, deployment-state updates, Kubernetes, serverless, hosted-platform, Docker registry, or self-managed server deployment ownership until the repository sets an active `deploymentModel`."
	}
}

var conditionalTokenRegexes = map[string]*regexp.Regexp{
	"TASK_SYSTEM": regexp.MustCompile("\\{\\{BALLAST_IF_TASK_SYSTEM:([a-z, -]+)\\}\\}\\r?\\n?([\\s\\S]*?)\\{\\{BALLAST_END_IF_TASK_SYSTEM\\}\\}\\r?\\n?"),
	"TARGET":      regexp.MustCompile("\\{\\{BALLAST_IF_TARGET:([a-z, -]+)\\}\\}\\r?\\n?([\\s\\S]*?)\\{\\{BALLAST_END_IF_TARGET\\}\\}\\r?\\n?"),
}

// applyConditionalTokenBlocks strips {{BALLAST_IF_<kind>:<names>}} blocks
// whose comma-separated name list does not satisfy the matcher.
func applyConditionalTokenBlocks(content, kind string, matches func(string) bool) string {
	if !strings.Contains(content, "{{BALLAST_IF_"+kind+":") {
		return content
	}
	re := conditionalTokenRegexes[kind]
	return re.ReplaceAllStringFunc(content, func(match string) string {
		parts := re.FindStringSubmatch(match)
		if len(parts) != 3 {
			return match
		}
		for _, name := range strings.Split(parts[1], ",") {
			if name = strings.TrimSpace(name); name != "" && matches(name) {
				return parts[2]
			}
		}
		return ""
	})
}

var deploymentConditionalRegex = regexp.MustCompile(`\{\{BALLAST_IF_DEPLOYMENT:([a-z, -]+)\}\}\r?\n?([\s\S]*?)\{\{BALLAST_END_IF_DEPLOYMENT\}\}\r?\n?`)

// applyDeploymentConditionalBlocks strips {{BALLAST_IF_DEPLOYMENT:<models>}}
// blocks whose model list does not match the configured deployment model. The
// special name "active" matches any model except "none".
func applyDeploymentConditionalBlocks(content, deploymentModel string) string {
	if !strings.Contains(content, "{{BALLAST_IF_DEPLOYMENT:") {
		return content
	}
	model := strings.ToLower(strings.TrimSpace(deploymentModel))
	if model == "" {
		model = "none"
	}
	return deploymentConditionalRegex.ReplaceAllStringFunc(content, func(match string) string {
		parts := deploymentConditionalRegex.FindStringSubmatch(match)
		if len(parts) != 3 {
			return match
		}
		for _, name := range strings.Split(parts[1], ",") {
			name = strings.TrimSpace(name)
			if name == model || (name == "active" && model != "none") {
				return parts[2]
			}
		}
		return ""
	})
}

func applyDeploymentModelGuidance(content, agentID, deploymentModel string) string {
	content = applyDeploymentConditionalBlocks(content, deploymentModel)
	if agentID != "publishing" || !strings.Contains(content, deploymentModelGuidanceToken) {
		return content
	}
	return strings.ReplaceAll(content, deploymentModelGuidanceToken, renderDeploymentModelGuidance(deploymentModel))
}

func applyTaskSystemVariables(content, agentID, taskSystem string) string {
	if agentID != "tasks" {
		return content
	}
	normalized := normalizeRequiredInstallOptionValue(taskSystem)
	if strings.Contains(content, taskSystemGuidanceToken) {
		if normalized == "none" {
			return content[:strings.Index(content, taskSystemGuidanceToken)] + strings.Join([]string{
				"## Activation",
				"",
				"External issue tracking is disabled (`taskSystem: none`). This repository has no external task system configured. Do not require GitHub Issues, Jira, Linear, or MCP-backed ticket creation for routine branch work.",
				"",
				"Use `tasks/todo.md` as the structured branch-local task artifact. If work must survive beyond the current branch, ask the user where they want durable follow-up tracked before creating external issues or tickets.",
				"",
				"## MCP Server Setup",
				"",
				"No task-system MCP server is required while `taskSystem` is `none`. Configure GitHub Issues, Jira, or Linear MCP only after the repository changes its saved `taskSystem` value or the user explicitly asks for that integration.",
				"",
				"## Using Work Items",
				"",
				"- Do not create external issues or tickets by default.",
				"- When preparing a PR, triage `tasks/todo.md` and either resolve items, keep them as branch-local evidence, or ask the user where durable follow-up belongs.",
				"- Keep credentials out of committed files; use environment variables or platform secret stores if a task-system integration is added later.",
			}, "\n")
		}
		content = strings.ReplaceAll(content, taskSystemGuidanceToken, strings.Join([]string{
			"## Activation",
			"",
			fmt.Sprintf("External issue tracking is active (`taskSystem: %s`). This repository uses **%s** as the system of record for all planned work, follow-up tasks, bugs, and feature requests. All durable work items must be created there, not left only in local notes or branch files.", normalized, taskSystemDisplayName(normalized)),
		}, "\n"))
	}
	if strings.Contains(content, taskSystemToken) {
		return strings.ReplaceAll(content, taskSystemToken, taskSystemDisplayName(normalized))
	}
	return content
}

func taskSystemDisplayName(taskSystem string) string {
	switch taskSystem {
	case "github":
		return "GitHub"
	case "jira":
		return "Jira"
	case "linear":
		return "Linear"
	default:
		return taskSystem
	}
}

func applyHookTemplateVariables(content, agentID, language, hookMode string) string {
	if !strings.Contains(content, gitHooksPreCommitGlobToken) {
		return content
	}
	return strings.ReplaceAll(content, gitHooksPreCommitGlobToken, renderGitHooksPreCommitGlob(agentID, language, hookMode))
}

var optInPublishingProfiles = []string{"apt", "brew"}

// deploymentPublishingProfiles are publishing variants whose guidance only
// applies once the repository owns a deployment target. With
// deploymentModel "none" these rules render an "inactive" banner over their
// full body, so they are excluded from the default profile set; an explicit
// publishingProfiles entry opts them back in.
var deploymentPublishingProfiles = []string{"web", "api"}

// filterPublishingSuffixes narrows publishing rule suffixes to the configured
// profiles, or excludes reference-only opt-in variants when no profiles are
// configured. When no deployment model is configured it also drops the
// deployment-only variants rather than emitting rules that declare themselves
// inactive.
func filterPublishingSuffixes(agentID string, suffixes, profiles []string, deploymentModel string) []string {
	if agentID != "publishing" {
		return suffixes
	}
	if len(profiles) > 0 {
		available := map[string]struct{}{}
		for _, suffix := range suffixes {
			available[suffix] = struct{}{}
		}
		// The shared release-pattern rule (empty suffix) is always emitted
		// alongside the selected variants.
		selected := make([]string, 0, len(profiles)+1)
		if _, ok := available[""]; ok {
			selected = append(selected, "")
		}
		for _, profile := range profiles {
			if _, ok := available[profile]; ok {
				selected = append(selected, profile)
			}
		}
		return selected
	}
	filtered := make([]string, 0, len(suffixes))
	for _, suffix := range suffixes {
		if contains(optInPublishingProfiles, suffix) {
			continue
		}
		if deploymentModel == "none" && contains(deploymentPublishingProfiles, suffix) {
			continue
		}
		filtered = append(filtered, suffix)
	}
	return filtered
}

func listRuleSuffixes(agentID, language string) ([]string, error) {
	dir := agentDir(agentID, language)
	entries, err := readDirEntries(dir)
	if err != nil {
		return nil, fmt.Errorf("agent %q has no content.md or content-*.md", agentID)
	}
	suffixes := make([]string, 0)
	if existsAgentFile(path.Join(dir, "content.md")) {
		suffixes = append(suffixes, "")
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "content-") || !strings.HasSuffix(name, ".md") {
			continue
		}
		suffix := strings.TrimSuffix(strings.TrimPrefix(name, "content-"), ".md")
		if suffix != "" {
			suffixes = append(suffixes, suffix)
		}
	}
	if len(suffixes) == 0 {
		return nil, fmt.Errorf("agent %q has no content.md or content-*.md", agentID)
	}
	sort.Strings(suffixes)
	return suffixes, nil
}

var includeSegmentRegex = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// isValidIncludePath accepts only relative, forward-slash-separated .md paths
// whose segments contain only safe characters — rejecting absolute paths,
// Windows drive or rooted paths, and traversal on every platform.
func isValidIncludePath(includePath string) bool {
	if !strings.HasSuffix(includePath, ".md") {
		return false
	}
	for _, segment := range strings.Split(includePath, "/") {
		if !includeSegmentRegex.MatchString(segment) || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func isKnownLanguage(value string) bool {
	return contains(languages, value)
}

const coreCommandsToken = "{{BALLAST_CORE_COMMANDS}}"

// renderCoreCommands renders per-language command summaries for the core rule
// from agents/<language>/fragments/core-commands.md; languages without a
// fragment are skipped.
func renderCoreCommands(languages []string) string {
	sections := make([]string, 0, len(languages))
	for _, language := range languages {
		// Language values come from .rulesrc.json; only known language ids may
		// be joined into the agents path (never user-controlled segments).
		if !isKnownLanguage(language) {
			continue
		}
		fragment, err := readAgentFile(path.Join("agents", language, "fragments", "core-commands.md"))
		if err != nil {
			continue
		}
		title := strings.ToUpper(language[:1]) + language[1:]
		sections = append(sections, "## Commands — "+title+"\n\n"+strings.TrimRight(string(fragment), " \t\r\n"))
	}
	return strings.Join(sections, "\n\n")
}

func applyCoreCommandsGuidance(content, agentID, language string, languages []string) string {
	if agentID != "core" || !strings.Contains(content, coreCommandsToken) {
		return content
	}
	effective := languages
	if len(effective) == 0 {
		effective = []string{language}
	}
	return strings.ReplaceAll(content, coreCommandsToken, renderCoreCommands(effective))
}

var includeTokenRegex = regexp.MustCompile(`\{\{include:([^}]+)\}\}`)

const maxIncludeDepth = 10

// resolveContentIncludes resolves {{include:<path>.md}} tokens against the
// agents content root. The fragment body is inserted with trailing whitespace
// trimmed so tokens can sit inline in a content file. Fragments may include
// other fragments; recursion and missing files fail the build with a clear
// error.
func resolveContentIncludes(content string, stack []string) (string, error) {
	if !strings.Contains(content, "{{include:") {
		return content, nil
	}
	var resolveErr error
	resolved := includeTokenRegex.ReplaceAllStringFunc(content, func(match string) string {
		if resolveErr != nil {
			return match
		}
		parts := includeTokenRegex.FindStringSubmatch(match)
		includePath := strings.TrimSpace(parts[1])
		if !isValidIncludePath(includePath) {
			resolveErr = fmt.Errorf("invalid include path %q: must be a relative, forward-slash .md path under agents/", includePath)
			return match
		}
		chain := strings.Join(append(slices.Clone(stack), includePath), " -> ")
		if contains(stack, includePath) {
			resolveErr = fmt.Errorf("recursive include detected for %q (chain: %s)", includePath, chain)
			return match
		}
		if len(stack) >= maxIncludeDepth {
			resolveErr = fmt.Errorf("include depth exceeded (max %d) at %q (chain: %s)", maxIncludeDepth, includePath, chain)
			return match
		}
		fragment, err := readAgentFile(path.Join("agents", includePath))
		if err != nil {
			resolveErr = fmt.Errorf("missing include fragment: %s", includePath)
			return match
		}
		expanded, err := resolveContentIncludes(string(fragment), append(slices.Clone(stack), includePath))
		if err != nil {
			resolveErr = err
			return match
		}
		return strings.TrimRight(expanded, " \t\r\n")
	})
	if resolveErr != nil {
		return "", resolveErr
	}
	return resolved, nil
}

func readContent(agentID, language, suffix, hookMode, hookRunner, taskSystem, deploymentModel string) (string, error) {
	name := "content.md"
	if suffix != "" {
		name = "content-" + suffix + ".md"
	}
	bytes, err := readAgentFile(path.Join(agentDir(agentID, language), name))
	if err != nil {
		return "", fmt.Errorf("agent %q has no %s", agentID, name)
	}
	raw, err := resolveContentIncludes(string(bytes), nil)
	if err != nil {
		return "", err
	}
	content := applyDeploymentModelGuidance(raw, agentID, deploymentModel)
	content = applyTaskSystemVariables(content, agentID, taskSystem)
	configuredTaskSystem := strings.ToLower(strings.TrimSpace(taskSystem))
	if configuredTaskSystem == "" {
		configuredTaskSystem = "github"
	}
	content = applyConditionalTokenBlocks(content, "TASK_SYSTEM", func(name string) bool { return name == configuredTaskSystem })
	if agentID == "git-hooks" && strings.Contains(content, gitHooksGuidanceToken) {
		content = strings.ReplaceAll(content, gitHooksGuidanceToken, renderGitHooksGuidance(language, hookMode, hookRunner))
	}
	return content, nil
}

func readTemplate(agentID, language, filename, suffix string) (string, error) {
	dir := path.Join(agentDir(agentID, language), "templates")
	if suffix != "" {
		ext := path.Ext(filename)
		base := strings.TrimSuffix(filename, ext)
		ruleFile := path.Join(dir, base+"-"+suffix+ext)
		if existsAgentFile(ruleFile) {
			bytes, err := readAgentFile(ruleFile)
			if err != nil {
				return "", err
			}
			return string(bytes), nil
		}
	}
	main := path.Join(dir, filename)
	bytes, err := readAgentFile(main)
	if err != nil {
		return "", fmt.Errorf("agent %q missing template: %s", agentID, filename)
	}
	return string(bytes), nil
}

// hookRunnerVocab holds the runner-specific commands in the git-hooks rule.
// prek reads the same .pre-commit-config.yaml as pre-commit, so only the
// commands differ -- a repository already standardized on prek should not be
// told it is noncompliant. The pre-commit entries reproduce the previously
// hard-coded lines exactly, so that path emits no new bytes.
type hookRunnerVocab struct {
	name               string
	install            []string
	configLine         func(verb, location string) string
	gitleaks           string
	update             string
	verify             string
	verifyAfterChanges string
	extra              []string
	nestedConfigs      string
	nestedConfigLine   string
}

func hookRunnerVocabulary(runner string) hookRunnerVocab {
	if runner == "prek" {
		return hookRunnerVocab{
			name: "`prek`",
			// prek installs only the pre-commit shim by default:
			// default_install_hook_types defaults to [pre-commit], and a hook's
			// own `stages: [pre-push]` does not install that shim.
			install: []string{
				"- Install hooks with `prek install`.",
				"- Install the pre-push hook with `prek install --hook-type pre-push`, or set `default_install_hook_types: [pre-commit, pre-push]` in the config so `prek install` covers both.",
			},
			// prek reads prek.toml in preference to .pre-commit-config.yaml when
			// both exist, so adding YAML beside an existing TOML config produces
			// a file whose hooks never run.
			configLine: func(verb, location string) string {
				return fmt.Sprintf("- %s the project config at %s: edit the existing `prek.toml` or `.pre-commit-config.yaml`, and create `.pre-commit-config.yaml` only when neither exists. prek uses `prek.toml` when both are present, so do not add YAML beside it.", verb, location)
			},
			gitleaks:           "- Add the official `gitleaks` hook to that config for secret detection; do not generate or call a repo-local no-secrets shell script.",
			update:             "- Keep pinned hook versions current with `prek update`.",
			verify:             "- Verify the hook configuration with `prek run --all-files`.",
			verifyAfterChanges: "- Re-run `prek run --all-files` after hook changes.",
			extra: []string{
				"- prek discovers nested workspace configs, but the root config is what installs the Git hooks.",
				"- Check the configuration itself with `prek validate-config`.",
			},
			nestedConfigs:    "through its own workspace discovery",
			nestedConfigLine: "- Let prek discover nested project configs in Go subprojects; no fan-out helper hook is required.",
		}
	}
	return hookRunnerVocab{
		name: "`pre-commit`",
		install: []string{
			"- Install hooks with `pre-commit install`.",
			"- Install the pre-push hook with `pre-commit install --hook-type pre-push`.",
		},
		configLine: func(verb, location string) string {
			return fmt.Sprintf("- %s `.pre-commit-config.yaml` at %s.", verb, location)
		},
		gitleaks:           "- Add the official `gitleaks` pre-commit hook in `.pre-commit-config.yaml` for secret detection; do not generate or call a repo-local no-secrets shell script.",
		update:             "- Keep the configuration current with `pre-commit autoupdate`.",
		verify:             "- Verify the hook configuration with `pre-commit run --all-files`.",
		verifyAfterChanges: "- Re-run `pre-commit run --all-files` after hook changes.",
		nestedConfigs:      "with `sub-pre-commit`",
		nestedConfigLine:   "- Use `sub-pre-commit` hooks to invoke nested `.pre-commit-config.yaml` files in Go subprojects.",
	}
}

func renderGitHooksGuidance(language, hookMode, hookRunner string) string {
	runner := hookRunnerVocabulary(hookRunner)
	gitleaksHookGuidance := runner.gitleaks
	switch language {
	case "typescript":
		if hookMode == "husky" {
			return strings.Join([]string{
				"- Use Husky for TypeScript-only repositories.",
				"- Install and initialize Husky.",
				"- Create `.husky/pre-commit` with the repo's fast lint command, such as `npx lint-staged`.",
				"- Create `.husky/pre-push` with the repo's unit test command, and for TypeScript repositories run the build before the tests when the test command depends on generated output.",
				"- Keep the hook file executable with `chmod +x .husky/pre-commit`.",
				"- Keep `.husky/pre-push` executable with `chmod +x .husky/pre-push`.",
				"- Keep the hook in sync with the repo's linting workflow whenever the command changes.",
			}, "\n")
		}
		return strings.Join([]string{
			fmt.Sprintf("- Use %s for this repository layout.", runner.name),
			runner.configLine("Create", "the repo root"),
			strings.Join(runner.install, "\n"),
			"- Configure `.pre-commit-config.yaml` so fast lint and format checks run on `pre-commit` and unit tests run on `pre-push`.",
			gitleaksHookGuidance,
			strings.Join(runner.extra, "\n"),
			runner.update,
			runner.verify,
		}, "\n")
	case "python":
		return strings.Join([]string{
			fmt.Sprintf("- Use %s for Python projects.", runner.name),
			runner.configLine("Create", "the repo root"),
			strings.Join(runner.install, "\n"),
			"- Configure `.pre-commit-config.yaml` so unit tests run on `pre-push`.",
			gitleaksHookGuidance,
			"- Keep Bandit and `pip-audit` in CI or explicit security-review workflows unless this repository opts into running them from hooks.",
			strings.Join(runner.extra, "\n"),
			runner.update,
			runner.verifyAfterChanges,
		}, "\n")
	case "go":
		return strings.Join([]string{
			fmt.Sprintf("- Use %s for Go projects, and fan out to language-local configs %s when needed.", runner.name, runner.nestedConfigs),
			runner.configLine("Create or update", "the repo root"),
			runner.nestedConfigLine,
			strings.Join(runner.install, "\n"),
			"- Configure the pre-push stage to run Go unit tests for each module.",
			gitleaksHookGuidance,
			"- Keep `govulncheck`, fuzzing, and `go test -race` in CI, pre-push, or explicit security-review workflows unless this repository opts into running them at commit time.",
			strings.Join(runner.extra, "\n"),
			runner.update,
			runner.verify,
		}, "\n")
	case "ansible":
		return strings.Join([]string{
			fmt.Sprintf("- Use %s for Ansible repositories.", runner.name),
			runner.configLine("Create or update", "the repo root"),
			strings.Join(runner.install, "\n"),
			"- Run `ansible-lint` and `yamllint` from the pre-commit stage.",
			"- Run `ansible-playbook --syntax-check` for representative top-level playbooks from the pre-push stage.",
			gitleaksHookGuidance,
			"- Prefer `ansible-lint --profile=safety` in CI or explicit security-review workflows when the repository is ready for safety-oriented rules.",
			"- Keep secrets out of logs and commits; prefer Ansible Vault or external secret stores.",
			strings.Join(runner.extra, "\n"),
			runner.update,
			runner.verifyAfterChanges,
		}, "\n")
	case "terraform":
		return strings.Join([]string{
			fmt.Sprintf("- Use %s for Terraform repositories.", runner.name),
			runner.configLine("Create or update", "the repo root"),
			"- Commit `.terraform-version` and use `tfenv install` plus `tfenv use` before running Terraform commands.",
			strings.Join(runner.install, "\n"),
			"- Run `terraform fmt -check -recursive`, `terraform init -backend=false`, `terraform validate`, `tflint --init`, `tflint --recursive`, and `trivy config .` from the hook configuration; keep `tfsec` only for legacy-compatible pipelines.",
			"- Keep `.terraform/`, state files, and plan files out of Git.",
			gitleaksHookGuidance,
			"- Keep deeper IaC static analysis, policy checks, and cloud/runtime posture scanning in CI or operational review workflows.",
			strings.Join(runner.extra, "\n"),
			runner.update,
			runner.verify,
		}, "\n")
	case "dart":
		return strings.Join([]string{
			fmt.Sprintf("- Use %s for Dart and Flutter repositories.", runner.name),
			runner.configLine("Create or update", "the Flutter app root or monorepo root"),
			strings.Join(runner.install, "\n"),
			"- Run `dart format --set-exit-if-changed .` and `flutter analyze` on `pre-commit`.",
			"- Run `flutter test` on `pre-push`; keep `flutter test integration_test` in CI or device-backed jobs when emulators are required.",
			"- Keep `.dart_tool/`, `build/`, and platform build output out of Git.",
			gitleaksHookGuidance,
			strings.Join(runner.extra, "\n"),
			runner.update,
			runner.verify,
		}, "\n")
	case "docker":
		return strings.Join([]string{
			fmt.Sprintf("- Use %s for Dockerfile and container configuration repositories.", runner.name),
			runner.configLine("Create or update", "the repo root"),
			strings.Join(runner.install, "\n"),
			"- Run `hadolint` for Dockerfiles and `docker compose config` for Compose files from the pre-commit stage.",
			"- Run image build and smoke checks from the pre-push stage only when they are deterministic and do not require registry credentials.",
			gitleaksHookGuidance,
			"- Keep image vulnerability scans in CI or pre-push when local Docker availability is reliable.",
			strings.Join(runner.extra, "\n"),
			runner.update,
			runner.verify,
		}, "\n")
	default:
		return ""
	}
}

// resolveHookRunner picks the hook runner. An explicit saved choice wins;
// otherwise a repository already standardized on prek is detected from
// prek.toml so Ballast does not tell it to migrate to pre-commit.
func resolveHookRunner(projectRoot string, config *rulesConfig) string {
	if config != nil {
		if runner := normalizeHookRunner(config.HookRunner); runner != "" {
			return runner
		}
	}
	if projectRoot != "" && exists(filepath.Join(projectRoot, "prek.toml")) {
		return "prek"
	}
	return "pre-commit"
}

func normalizeHookRunner(value string) string {
	runner := strings.ToLower(strings.TrimSpace(value))
	if runner == "pre-commit" || runner == "prek" {
		return runner
	}
	return ""
}

func resolveTsHookMode(projectRoot, language string) string {
	if language != "typescript" {
		return "pre-commit"
	}

	configPath := filepath.Join(projectRoot, ".rulesrc.json")
	if exists(configPath) {
		var raw struct {
			Languages []string            `json:"languages"`
			Paths     map[string][]string `json:"paths"`
		}
		if content, err := os.ReadFile(configPath); err == nil {
			if err := json.Unmarshal(content, &raw); err == nil {
				if len(raw.Languages) > 1 || len(raw.Paths) > 1 {
					return "pre-commit"
				}
			}
		}
	}

	return "husky"
}

func findProjectRoot(cwd string) (string, error) {
	start := cwd
	if start == "" {
		var err error
		start, err = os.Getwd()
		if err != nil {
			return "", err
		}
	}
	start = filepath.Clean(start)
	dir := start
	for {
		if exists(filepath.Join(dir, "package.json")) ||
			exists(filepath.Join(dir, "go.mod")) ||
			exists(filepath.Join(dir, "pyproject.toml")) ||
			exists(filepath.Join(dir, "ansible.cfg")) ||
			exists(filepath.Join(dir, "site.yml")) ||
			exists(filepath.Join(dir, "playbook.yml")) ||
			exists(filepath.Join(dir, "requirements.yml")) ||
			exists(filepath.Join(dir, "requirements.yaml")) ||
			exists(filepath.Join(dir, ".terraform-version")) ||
			exists(filepath.Join(dir, "main.tf")) ||
			exists(filepath.Join(dir, "providers.tf")) ||
			exists(filepath.Join(dir, "versions.tf")) ||
			exists(filepath.Join(dir, "terraform.tf")) ||
			exists(filepath.Join(dir, "pubspec.yaml")) ||
			exists(filepath.Join(dir, "analysis_options.yaml")) ||
			exists(filepath.Join(dir, ".metadata")) ||
			hasDockerfileMarker(dir) ||
			exists(filepath.Join(dir, "compose.yaml")) ||
			exists(filepath.Join(dir, "compose.yml")) ||
			exists(filepath.Join(dir, "docker-compose.yaml")) ||
			exists(filepath.Join(dir, "docker-compose.yml")) ||
			hasAnyRulesConfig(dir) {
			if dir != start && !isGitBoundary(dir) {
				return start, nil
			}
			return dir, nil
		}
		if isGitBoundary(dir) {
			return dir, nil
		}
		next := filepath.Dir(dir)
		if next == dir {
			break
		}
		dir = next
	}
	return start, nil
}

func hasDockerfileMarker(dir string) bool {
	for _, pattern := range []string{"Dockerfile*", "Containerfile*"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err == nil && len(matches) > 0 {
			return true
		}
	}
	return false
}

func isGitBoundary(dir string) bool {
	gitPath := filepath.Join(dir, ".git")
	info, err := os.Stat(gitPath)
	if err != nil {
		return false
	}
	if !info.IsDir() {
		return true
	}
	return exists(filepath.Join(gitPath, "HEAD")) || exists(filepath.Join(gitPath, "config"))
}

func hasAnyRulesConfig(dir string) bool {
	if exists(filepath.Join(dir, ".rulesrc.json")) || exists(filepath.Join(dir, ".rulesrc.ts.json")) {
		return true
	}
	for _, language := range languages {
		if exists(filepath.Join(dir, legacyRulesrcFilename(language))) {
			return true
		}
	}
	return false
}

func loadConfig(projectRoot, language string) *rulesConfig {
	file := filepath.Join(projectRoot, rulesrcFilename(language))
	if !exists(file) {
		file = filepath.Join(projectRoot, legacyRulesrcFilename(language))
	}
	if !exists(file) {
		return nil
	}
	bytes, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var raw rawRulesConfig
	if err := json.Unmarshal(bytes, &raw); err != nil {
		return nil
	}
	targets := normalizeTargets(append(append([]string{}, raw.Targets...), tolerantString(raw.Target)))
	if len(targets) == 0 || (len(raw.Agents) == 0 && len(raw.Skills) == 0) {
		return nil
	}
	return &rulesConfig{
		Targets:            targets,
		Agents:             raw.Agents,
		Skills:             raw.Skills,
		BallastVersion:     tolerantString(raw.BallastVersion),
		Languages:          raw.Languages,
		Paths:              raw.Paths,
		Tools:              normalizeLanguageTools(raw.Tools),
		Discovery:          normalizeDiscovery(raw.Discovery),
		TaskSystem:         normalizeRequiredInstallOptionValue(tolerantString(raw.TaskSystem)),
		DeploymentModel:    normalizeDeploymentModel(tolerantString(raw.DeploymentModel)),
		CodeReviewer:       normalizeCodeReviewer(tolerantString(raw.CodeReviewer)),
		HookRunner:         normalizeHookRunner(tolerantString(raw.HookRunner)),
		PublishingProfiles: normalizePublishingProfiles(raw.PublishingProfiles),
		RuleProfile:        normalizeRuleProfile(tolerantString(raw.RuleProfile)),
	}
}

func normalizeRuleProfile(value string) string {
	profile := strings.ToLower(strings.TrimSpace(value))
	if profile == "full" || profile == "minimal" {
		return profile
	}
	return ""
}

func normalizePublishingProfiles(values []string) []string {
	seen := map[string]struct{}{}
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		profile := strings.ToLower(strings.TrimSpace(value))
		if alias, ok := publishingProfileAliases[profile]; ok {
			profile = alias
		}
		if !contains(publishingProfiles, profile) {
			continue
		}
		if _, ok := seen[profile]; ok {
			continue
		}
		seen[profile] = struct{}{}
		normalized = append(normalized, profile)
	}
	return normalized
}

func saveConfig(projectRoot, language string, cfg rulesConfig) error {
	filePath := filepath.Join(projectRoot, rulesrcFilename(language))
	existing := loadConfig(projectRoot, language)
	cfg.Targets = normalizeTargets(cfg.Targets)
	if strings.TrimSpace(cfg.BallastVersion) == "" {
		cfg.BallastVersion = resolveVersion()
	}
	if existing != nil {
		if cfg.BallastVersion == "" {
			cfg.BallastVersion = existing.BallastVersion
		}
		if strings.TrimSpace(cfg.TaskSystem) == "" {
			cfg.TaskSystem = existing.TaskSystem
		}
		if strings.TrimSpace(cfg.DeploymentModel) == "" {
			cfg.DeploymentModel = existing.DeploymentModel
		}
		// The hook runner is a deliberate choice; dropping it here would let the
		// next regeneration silently migrate a prek repository back.
		if strings.TrimSpace(cfg.HookRunner) == "" {
			cfg.HookRunner = existing.HookRunner
		}
		if strings.TrimSpace(cfg.CodeReviewer) == "" {
			cfg.CodeReviewer = existing.CodeReviewer
		}
		if cfg.Discovery == nil {
			cfg.Discovery = existing.Discovery
		}
		if strings.TrimSpace(cfg.RuleProfile) == "" {
			cfg.RuleProfile = existing.RuleProfile
		}
		// publishingProfiles scopes which publishing rules load into every
		// session. Rebuilding the config without it silently restores the full
		// default publishing set.
		if len(cfg.PublishingProfiles) == 0 {
			cfg.PublishingProfiles = existing.PublishingProfiles
		}
		cfg.Targets = mergeStringLists(existing.Targets, cfg.Targets)
		cfg.Languages = mergeLanguageList(existing.Languages, cfg.Languages)
		cfg.Paths = mergeLanguagePaths(existing.Paths, cfg.Languages)
		cfg.Tools = mergeLanguageTools(existing.Tools, cfg.Tools, cfg.Languages)
	} else {
		cfg.Paths = mergeLanguagePaths(nil, cfg.Languages)
		cfg.Tools = mergeLanguageTools(nil, cfg.Tools, cfg.Languages)
	}
	cfg.DeploymentModel = normalizeDeploymentModel(cfg.DeploymentModel)
	cfg.TaskSystem = normalizeRequiredInstallOptionValue(cfg.TaskSystem)
	if cfg.TaskSystem != "" && !contains(taskSystems, cfg.TaskSystem) {
		return fmt.Errorf("invalid taskSystem %q; use one of: %s", cfg.TaskSystem, strings.Join(taskSystems, ", "))
	}
	if cfg.DeploymentModel != "" && !contains(deploymentModels, cfg.DeploymentModel) {
		return fmt.Errorf("invalid deploymentModel %q; use one of: %s", cfg.DeploymentModel, strings.Join(deploymentModels, ", "))
	}
	cfg.CodeReviewer = strings.ToLower(strings.TrimSpace(cfg.CodeReviewer))
	if cfg.CodeReviewer != "" && !validCodeReviewer(cfg.CodeReviewer) {
		return fmt.Errorf("invalid codeReviewer %q; use one of: %s, or skill:<skill-name>", cfg.CodeReviewer, strings.Join(codeReviewers, ", "))
	}
	bytes, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filePath, bytes, 0o644)
}

func normalizeDiscovery(raw json.RawMessage) *discoveryConfig {
	if len(raw) == 0 {
		return nil
	}
	var parsed struct {
		ExcludePaths      []string `json:"excludePaths"`
		IncludeSubmodules bool     `json:"includeSubmodules"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	excludePaths := uniqueToolList(parsed.ExcludePaths)
	if len(excludePaths) == 0 && !parsed.IncludeSubmodules {
		return nil
	}
	return &discoveryConfig{ExcludePaths: excludePaths, IncludeSubmodules: parsed.IncludeSubmodules}
}

func ensureGitignoreEntry(projectRoot, entry string) error {
	normalized := strings.TrimSpace(entry)
	if normalized == "" {
		return nil
	}
	gitignorePath := filepath.Join(projectRoot, ".gitignore")
	if info, err := os.Lstat(gitignorePath); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf(".gitignore is not a regular file: %s", gitignorePath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !exists(gitignorePath) {
		return os.WriteFile(gitignorePath, []byte(normalized+"\n"), 0o644)
	}
	content, err := os.ReadFile(gitignorePath)
	if err != nil {
		return err
	}
	lines := strings.Split(normalizeLineEndings(string(content)), "\n")
	for _, line := range lines {
		if strings.TrimSpace(line) == normalized {
			return nil
		}
	}
	separator := ""
	if len(content) > 0 && !strings.HasSuffix(string(content), "\n") {
		separator = "\n"
	}
	return os.WriteFile(gitignorePath, append(content, []byte(separator+normalized+"\n")...), 0o644)
}

func mergeLanguageList(existing, incoming []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	merged := make([]string, 0, len(existing)+len(incoming))
	for _, language := range existing {
		if _, ok := seen[language]; ok {
			continue
		}
		seen[language] = struct{}{}
		merged = append(merged, language)
	}
	for _, language := range incoming {
		if _, ok := seen[language]; ok {
			continue
		}
		seen[language] = struct{}{}
		merged = append(merged, language)
	}
	return merged
}

func mergeStringLists(existing, incoming []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	merged := make([]string, 0, len(existing)+len(incoming))
	for _, item := range existing {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		merged = append(merged, item)
	}
	for _, item := range incoming {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		merged = append(merged, item)
	}
	return merged
}

func mergeLanguagePaths(existing map[string][]string, languages []string) map[string][]string {
	merged := make(map[string][]string, len(existing)+len(languages))
	for key, paths := range existing {
		merged[key] = append([]string(nil), paths...)
	}
	for _, language := range languages {
		if len(merged[language]) == 0 {
			merged[language] = []string{"."}
		}
	}
	return merged
}

func mergeLanguageTools(existing map[string][]string, incoming map[string][]string, languages []string) map[string][]string {
	merged := normalizeLanguageTools(existing)
	for language, tools := range normalizeLanguageTools(incoming) {
		merged[language] = tools
	}
	for _, language := range languages {
		normalizedLanguage := strings.ToLower(strings.TrimSpace(language))
		if normalizedLanguage == "" || len(merged[normalizedLanguage]) > 0 {
			continue
		}
		merged[normalizedLanguage] = append([]string(nil), defaultLanguageTools[normalizedLanguage]...)
	}
	for language, tools := range merged {
		if len(tools) == 0 {
			delete(merged, language)
		}
	}
	return merged
}

func normalizeLanguageTools(raw map[string][]string) map[string][]string {
	normalized := make(map[string][]string, len(raw))
	for language, tools := range raw {
		normalizedLanguage := strings.ToLower(strings.TrimSpace(language))
		normalizedTools := uniqueToolList(tools)
		if normalizedLanguage == "" || len(normalizedTools) == 0 {
			continue
		}
		normalized[normalizedLanguage] = normalizedTools
	}
	return normalized
}

func uniqueToolList(values []string) []string {
	seen := map[string]struct{}{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.ToLower(strings.TrimSpace(value))
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		result = append(result, trimmed)
	}
	return result
}

func rulesrcFilename(language string) string {
	return ".rulesrc.json"
}

func legacyRulesrcFilename(language string) string {
	if language == "typescript" {
		return ".rulesrc.ts.json"
	}
	return ".rulesrc." + language + ".json"
}

func isCIMode() bool {
	return os.Getenv("CI") == "true" ||
		os.Getenv("CI") == "1" ||
		os.Getenv("TF_BUILD") == "true" ||
		os.Getenv("GITHUB_ACTIONS") == "true" ||
		os.Getenv("GITLAB_CI") == "true"
}

func isStdinInteractive() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

func promptTarget() (string, error) {
	reader := bufio.NewReader(os.Stdin)
	for {
		fmt.Printf("AI platform (%s): ", strings.Join(targets, ", "))
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
			if len(strings.TrimSpace(line)) == 0 {
				return "", err
			}
		}
		value := strings.ToLower(strings.TrimSpace(line))
		if contains(targets, value) {
			return value, nil
		}
		fmt.Printf("Invalid target. Choose one of: %s\n", strings.Join(targets, ", "))
	}
}

func promptTargets() ([]string, error) {
	allowed := strings.Join(targets, ", ")
	reader := bufio.NewReader(os.Stdin)
	for {
		fmt.Printf("AI platforms (comma-separated) [%s]: ", allowed)
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, os.ErrClosed) {
			if len(strings.TrimSpace(line)) == 0 {
				return nil, err
			}
		}
		trimmed := strings.TrimSpace(line)
		if strings.EqualFold(trimmed, "all") {
			return append([]string(nil), targets...), nil
		}
		resolved, invalid := normalizeTargetsDetailed(splitTargets(trimmed))
		if len(resolved) > 0 && len(invalid) == 0 {
			return resolved, nil
		}
		fmt.Printf("Invalid targets. Use comma-separated values from: %s\n", allowed)
	}
}

func promptAgents(language string) ([]string, error) {
	allowed := listAgents(language)
	reader := bufio.NewReader(os.Stdin)
	for {
		fmt.Printf("Agents (comma-separated or \"all\") [%s]: ", strings.Join(allowed, ", "))
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, os.ErrClosed) {
			if len(strings.TrimSpace(line)) == 0 {
				return nil, err
			}
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			return allowed, nil
		}
		resolved := resolveAgents(splitCSV(trimmed), language)
		if len(resolved) > 0 {
			return resolved, nil
		}
		fmt.Printf("Invalid agents. Use \"all\" or comma-separated: %s\n", strings.Join(allowed, ", "))
	}
}

func promptSkills(language string) ([]string, error) {
	allowed := listSkills(language)
	if len(allowed) == 0 {
		return nil, nil
	}
	reader := bufio.NewReader(os.Stdin)
	for {
		fmt.Printf("Skills (comma-separated, \"all\", or blank for none) [%s]: ", strings.Join(allowed, ", "))
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, os.ErrClosed) {
			if len(strings.TrimSpace(line)) == 0 {
				return nil, err
			}
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			return nil, nil
		}
		resolved := resolveSkills(splitCSV(trimmed), language)
		if len(resolved) > 0 {
			return resolved, nil
		}
		fmt.Printf("Invalid skills. Use \"all\" or comma-separated: %s\n", strings.Join(allowed, ", "))
	}
}

type requiredInstallOption struct {
	FieldName    string
	PromptLabel  string
	Allowed      []string
	DefaultValue string
}

type requiredInstallOptionResolution struct {
	Option         requiredInstallOption
	Requested      string
	Saved          string
	Selected       bool
	NonInteractive bool
	Reader         *bufio.Reader
}

func taskSystemRequiredOption() requiredInstallOption {
	return requiredInstallOption{
		FieldName:    "taskSystem",
		PromptLabel:  "Task system for tasks",
		Allowed:      taskSystems,
		DefaultValue: "github",
	}
}

func deploymentModelRequiredOption() requiredInstallOption {
	return requiredInstallOption{
		FieldName:    "deploymentModel",
		PromptLabel:  "App deployment model for publishing (use none for CLI/library/SDK-only projects)",
		Allowed:      deploymentModels,
		DefaultValue: "none",
	}
}

func resolveRequiredInstallOption(resolution requiredInstallOptionResolution) (string, error) {
	if resolution.Requested != "" {
		return resolution.Requested, nil
	}
	saved := normalizeRequiredInstallOptionValue(resolution.Saved)
	if saved != "" {
		if contains(resolution.Option.Allowed, saved) {
			return saved, nil
		}
		return "", fmt.Errorf("invalid %s %q; use one of: %s", resolution.Option.FieldName, resolution.Saved, strings.Join(resolution.Option.Allowed, ", "))
	}
	if !resolution.Selected {
		return "", nil
	}
	if resolution.NonInteractive {
		return resolution.Option.DefaultValue, nil
	}
	return promptRequiredInstallOption(resolution.Option, resolution.Reader)
}

func promptRequiredInstallOption(option requiredInstallOption, reader *bufio.Reader) (string, error) {
	if reader == nil {
		reader = bufio.NewReader(os.Stdin)
	}
	allowed := strings.Join(option.Allowed, ", ")
	for {
		fmt.Printf("%s [%s] (default: %s): ", option.PromptLabel, allowed, option.DefaultValue)
		response, err := reader.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) {
				if strings.TrimSpace(response) != "" {
					value := normalizeRequiredInstallOptionValue(response)
					if contains(option.Allowed, value) {
						return value, nil
					}
					fmt.Printf("Invalid %s. Choose one of: %s\n", option.FieldName, allowed)
					continue
				}
				return option.DefaultValue, nil
			}
			return "", err
		}
		value := normalizeRequiredInstallOptionValue(response)
		if value == "" {
			return option.DefaultValue, nil
		}
		if contains(option.Allowed, value) {
			return value, nil
		}
		fmt.Printf("Invalid %s. Choose one of: %s\n", option.FieldName, allowed)
	}
}

func configValue(config *rulesConfig, field string) string {
	if config == nil {
		return ""
	}
	switch field {
	case "taskSystem":
		return config.TaskSystem
	case "deploymentModel":
		return config.DeploymentModel
	case "codeReviewer":
		return config.CodeReviewer
	default:
		return ""
	}
}

func promptYesNo(question string, defaultAnswer bool) (bool, error) {
	reader := bufio.NewReader(os.Stdin)
	suffix := " [y/N]: "
	if defaultAnswer {
		suffix = " [Y/n]: "
	}
	fmt.Print(question + suffix)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, os.ErrClosed) {
		if len(strings.TrimSpace(line)) == 0 {
			return false, err
		}
	}
	value := strings.ToLower(strings.TrimSpace(line))
	if value == "" {
		return defaultAnswer, nil
	}
	return value == "y" || value == "yes", nil
}

func splitAgents(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return splitCSV(raw)
}

func splitTargets(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return splitCSV(raw)
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, item := range parts {
		v := strings.TrimSpace(item)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func normalizeTargets(values []string) []string {
	normalized, _ := normalizeTargetsDetailed(values)
	return normalized
}

func normalizeTargetsDetailed(values []string) ([]string, []string) {
	seen := map[string]struct{}{}
	invalidSeen := map[string]struct{}{}
	normalized := make([]string, 0, len(values))
	invalid := make([]string, 0)
	for _, raw := range values {
		for _, item := range splitTargets(raw) {
			target := strings.ToLower(strings.TrimSpace(item))
			if target == "" {
				continue
			}
			if !contains(targets, target) {
				if _, ok := invalidSeen[target]; !ok {
					invalidSeen[target] = struct{}{}
					invalid = append(invalid, target)
				}
				continue
			}
			if _, ok := seen[target]; ok {
				continue
			}
			seen[target] = struct{}{}
			normalized = append(normalized, target)
		}
	}
	return normalized, invalid
}

func resolveAgents(tokens []string, language string) []string {
	if len(tokens) == 0 {
		return nil
	}
	for _, token := range tokens {
		if token == "all" {
			return listAgents(language)
		}
	}
	out := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if isValidAgent(token, language) {
			out = append(out, token)
		}
	}
	return out
}

func resolveSkills(tokens []string, language string) []string {
	if len(tokens) == 0 {
		return nil
	}
	for _, token := range tokens {
		if token == "all" {
			return listSkills(language)
		}
	}
	out := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if isValidSkill(token, language) {
			out = append(out, token)
		}
	}
	return out
}

func listAgents(_ string) []string {
	agents := append([]string{}, commonAgents...)
	agents = append(agents, languageAgents...)
	return agents
}

func listSkills(_ string) []string {
	return append([]string{}, commonSkills...)
}

func isValidAgent(agentID, language string) bool {
	for _, agent := range listAgents(language) {
		if agent == agentID {
			return true
		}
	}
	return false
}

func isValidSkill(skillID, language string) bool {
	for _, skill := range listSkills(language) {
		if skill == skillID {
			return true
		}
	}
	return false
}

func agentDir(agentID, language string) string {
	if contains(commonAgents, agentID) {
		return path.Join("agents", "common", agentID)
	}
	return path.Join("agents", language, agentID)
}

func skillDir(skillID, language string) string {
	if contains(commonSkills, skillID) {
		return path.Join("skills", "common", skillID)
	}
	return path.Join("skills", language, skillID)
}

func readDirEntries(relativeDir string) ([]fs.DirEntry, error) {
	if overrideRoot := repoRootOverride(); overrideRoot != "" {
		entries, err := os.ReadDir(filepath.Join(overrideRoot, filepath.FromSlash(relativeDir)))
		if err != nil {
			return nil, err
		}
		out := make([]fs.DirEntry, 0, len(entries))
		for _, entry := range entries {
			out = append(out, entry)
		}
		return out, nil
	}
	return fs.ReadDir(embeddedAgentsFS, relativeDir)
}

func readAgentFile(relativePath string) ([]byte, error) {
	if overrideRoot := repoRootOverride(); overrideRoot != "" {
		return os.ReadFile(filepath.Join(overrideRoot, filepath.FromSlash(relativePath)))
	}
	return fs.ReadFile(embeddedAgentsFS, relativePath)
}

func readSkillFile(relativePath string) ([]byte, error) {
	if overrideRoot := repoRootOverride(); overrideRoot != "" {
		return os.ReadFile(filepath.Join(overrideRoot, filepath.FromSlash(relativePath)))
	}
	return fs.ReadFile(embeddedSkillsFS, relativePath)
}

func existsSkillFile(relativePath string) bool {
	if overrideRoot := repoRootOverride(); overrideRoot != "" {
		return exists(filepath.Join(overrideRoot, filepath.FromSlash(relativePath)))
	}
	_, err := fs.Stat(embeddedSkillsFS, relativePath)
	return err == nil
}

func existsAgentFile(relativePath string) bool {
	if overrideRoot := repoRootOverride(); overrideRoot != "" {
		return exists(filepath.Join(overrideRoot, filepath.FromSlash(relativePath)))
	}
	_, err := fs.Stat(embeddedAgentsFS, relativePath)
	return err == nil
}

func repoRootOverride() string {
	value := strings.TrimSpace(os.Getenv("BALLAST_REPO_ROOT"))
	if value == "" {
		return ""
	}
	abs, err := filepath.Abs(value)
	if err != nil {
		return ""
	}
	agentsPath := filepath.Join(abs, "agents")
	if !exists(agentsPath) {
		return ""
	}
	return abs
}

func validateRepoRootOverride() error {
	value := strings.TrimSpace(os.Getenv("BALLAST_REPO_ROOT"))
	if value == "" {
		return nil
	}
	abs, err := filepath.Abs(value)
	if err != nil {
		return fmt.Errorf("invalid BALLAST_REPO_ROOT: %w", err)
	}
	if !exists(filepath.Join(abs, "agents")) {
		return fmt.Errorf("BALLAST_REPO_ROOT does not contain agents/: %s", abs)
	}
	return nil
}

func destination(projectRoot, target, basename string) (string, string, error) {
	ruleSubdir, err := validatedRuleSubdir()
	if err != nil {
		return "", "", err
	}
	scopedBasename := basename
	if ruleSubdir != "" && ruleSubdir != "common" && !strings.HasPrefix(basename, ruleSubdir+"-") {
		scopedBasename = ruleSubdir + "-" + basename
	}
	switch target {
	case "cursor":
		dir := filepath.Join(projectRoot, ".cursor", "rules")
		if ruleSubdir != "" {
			dir = filepath.Join(dir, ruleSubdir)
		}
		return dir, filepath.Join(dir, scopedBasename+".mdc"), nil
	case "claude":
		dir := filepath.Join(projectRoot, ".claude", "rules")
		if ruleSubdir != "" {
			dir = filepath.Join(dir, ruleSubdir)
		}
		return dir, filepath.Join(dir, scopedBasename+".md"), nil
	case "opencode":
		dir := filepath.Join(projectRoot, ".opencode")
		if ruleSubdir != "" {
			dir = filepath.Join(dir, ruleSubdir)
		}
		return dir, filepath.Join(dir, scopedBasename+".md"), nil
	case "gemini":
		dir := filepath.Join(projectRoot, ".gemini", "rules")
		if ruleSubdir != "" {
			dir = filepath.Join(dir, ruleSubdir)
		}
		return dir, filepath.Join(dir, scopedBasename+".md"), nil
	default:
		dir := filepath.Join(projectRoot, ".codex", "rules")
		if ruleSubdir != "" {
			dir = filepath.Join(dir, ruleSubdir)
		}
		return dir, filepath.Join(dir, scopedBasename+".md"), nil
	}
}

func skillDestination(projectRoot, target, skillID string) (string, string, error) {
	root := filepath.Clean(projectRoot)
	switch target {
	case "cursor":
		dir := filepath.Join(root, ".cursor", "rules")
		return dir, filepath.Join(dir, skillID+".mdc"), nil
	case "claude":
		// Claude Code discovers project skills at .claude/skills/<name>/SKILL.md
		// and exposes each as /<name>; the old <name>.skill zip was never read.
		dir := filepath.Join(root, ".claude", "skills", skillID)
		return dir, filepath.Join(dir, "SKILL.md"), nil
	case "opencode":
		dir := filepath.Join(root, ".opencode", "skills")
		return dir, filepath.Join(dir, skillID+".md"), nil
	case "codex":
		dir := filepath.Join(root, ".codex", "skills", skillID)
		return dir, filepath.Join(dir, "SKILL.md"), nil
	case "gemini":
		dir := filepath.Join(root, ".gemini", "rules")
		return dir, filepath.Join(dir, skillID+".md"), nil
	default:
		return "", "", fmt.Errorf("unknown target: %s", target)
	}
}

// removeLegacyClaudeSkillArchive deletes the pre-directory
// .claude/skills/<name>.skill bundle. Claude Code ignores it, but leaving it
// behind shows the skill twice and nothing would prune it, since the archive
// path is no longer in the expected set.
func removeLegacyClaudeSkillArchive(projectRoot, skillID string) error {
	legacy := filepath.Join(filepath.Clean(projectRoot), ".claude", "skills", skillID+".skill")
	info, err := os.Stat(legacy)
	if err != nil {
		// A missing archive is the normal case. Any other stat failure means
		// the migration could not be verified, so surface it rather than
		// reporting a successful install over a surviving bundle.
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if info.IsDir() {
		return nil
	}
	if err := os.Remove(legacy); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func legacyCodexSkillDestination(projectRoot, skillID string) string {
	return filepath.Join(filepath.Clean(projectRoot), ".codex", "rules", skillID+".md")
}

func validatedRuleSubdir() (string, error) {
	ruleSubdir := strings.TrimSpace(os.Getenv("BALLAST_RULE_SUBDIR"))
	if ruleSubdir == "" {
		return "", nil
	}
	if matched := regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(ruleSubdir); !matched {
		return "", fmt.Errorf("invalid BALLAST_RULE_SUBDIR %q: only [A-Za-z0-9_-] are allowed", ruleSubdir)
	}
	return ruleSubdir, nil
}

func ruleBaseName(agentID, language, suffix string) string {
	base := agentID
	if suffix != "" {
		base = agentID + "-" + suffix
	}
	if slices.Contains(commonAgents, agentID) {
		return base
	}
	return language + "-" + base
}

func codexAgentsMDPath(projectRoot string) string {
	return filepath.Join(projectRoot, "AGENTS.md")
}

func claudeMDPath(projectRoot string) string {
	return filepath.Join(projectRoot, "CLAUDE.md")
}

func geminiMDPath(projectRoot string) string {
	return filepath.Join(projectRoot, "GEMINI.md")
}

func geminiRuleDir(projectRoot string) string {
	return filepath.Join(projectRoot, ".gemini", "rules")
}

func contains(items []string, value string) bool {
	for _, item := range items {
		if item == value {
			return true
		}
	}
	return false
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func trimCommand(args []string) []string {
	if len(args) > 0 && args[0] == "install" {
		return args[1:]
	}
	return args
}

func sortedKeys(input map[string]struct{}) []string {
	out := make([]string, 0, len(input))
	for key := range input {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

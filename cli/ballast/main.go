package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type language string

const (
	langTypeScript language = "typescript"
	langPython     language = "python"
	langGo         language = "go"
	langAnsible    language = "ansible"
	langTerraform  language = "terraform"
	langDart       language = "dart"
	langDocker     language = "docker"
)

var (
	supportedLanguages          = []language{langTypeScript, langPython, langGo, langAnsible, langTerraform, langDart, langDocker}
	installableBackendLanguages = []language{langTypeScript, langPython, langGo}
	supportedTargets            = []string{"cursor", "claude", "opencode", "codex", "gemini"}
)

type toolConfig struct {
	binary string
	// installCommand returns the argv used to install the backend by running
	// an external package manager.
	installCommand func(version string, projectRoot string) ([]string, error)
	// install, when set, fully owns installation for this tool and replaces
	// the installCommand path. Backends that install themselves without
	// depending on external shell tooling use this instead.
	install func(version string, projectRoot string) error
}

func (tool toolConfig) hasInstaller() bool {
	return tool.install != nil || tool.installCommand != nil
}

func localSourceRoot() string {
	return findBallastSourceRoot()
}

func preferredSourceRoot(projectRoot string) string {
	for root := filepath.Clean(projectRoot); root != "" && root != string(filepath.Separator); {
		if isBallastSourceRoot(root) {
			return root
		}
		parent := filepath.Dir(root)
		if parent == root {
			break
		}
		root = parent
	}
	return localSourceRoot()
}

// sourceRepositoryVersion reads the monorepo version from the TypeScript
// package manifest, which is the version the release workflow bumps first and
// the one the TypeScript and Python backends stamp onto their own output.
func sourceRepositoryVersion(sourceRoot string) string {
	data, err := os.ReadFile(filepath.Join(sourceRoot, "packages", "ballast-typescript", "package.json"))
	if err != nil {
		return ""
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return ""
	}
	return releaseVersion(strings.TrimSpace(manifest.Version))
}

// resolveRecordedVersion is the version written into .rulesrc.json and stamped
// onto generated output. A wrapper built from source reports "dev", which is
// meaningless to record, so fall back to the repository version when running
// inside a Ballast source checkout. Backend source-vs-release selection still
// keys off the binary's own version, so this does not change install behavior.
func resolveRecordedVersion(projectRoot string) string {
	resolved := resolveVersion()
	if releaseVersion(resolved) != "" {
		return resolved
	}
	if sourceRoot := preferredSourceRoot(projectRoot); sourceRoot != "" {
		if repoVersion := sourceRepositoryVersion(sourceRoot); repoVersion != "" {
			return repoVersion
		}
	}
	return resolved
}

func preferredInstallSourceRoot(projectRoot string, version string) string {
	if releaseVersion(version) != "" {
		return ""
	}
	return preferredSourceRoot(projectRoot)
}

var typeScriptTool = toolConfig{
	binary:  "ballast-typescript",
	install: installTypeScriptBackend,
}

var pythonTool = toolConfig{
	binary: "ballast-python",
	installCommand: func(version string, projectRoot string) ([]string, error) {
		binDir := filepath.Join(projectRoot, ".ballast", "bin")
		toolDir := filepath.Join(projectRoot, ".ballast", "tools", "python")
		release := releaseVersion(version)
		if sourceRoot := preferredInstallSourceRoot(projectRoot, version); sourceRoot != "" {
			return []string{"env", "UV_TOOL_DIR=" + toolDir, "UV_TOOL_BIN_DIR=" + binDir, "uv", "tool", "install", "--reinstall", filepath.Join(sourceRoot, "packages", "ballast-python")}, nil
		}
		if release == "" {
			release = releaseVersion(resolveVersion())
			if release == "" {
				return nil, errors.New("ballast-python install requires a release version or a ballast source checkout")
			}
		}
		wheel := fmt.Sprintf(
			"https://github.com/everydaydevopsio/ballast/releases/download/v%s/ballast_python-%s-py3-none-any.whl",
			release,
			release,
		)
		return []string{"env", "UV_TOOL_DIR=" + toolDir, "UV_TOOL_BIN_DIR=" + binDir, "uv", "tool", "install", "--reinstall", "--from", wheel, "ballast-python"}, nil
	},
}

var goTool = toolConfig{
	binary:  "ballast-go",
	install: installGoBackend,
}

// installGoBackend builds ballast-go from a source checkout when one is
// available and otherwise installs the published release archive. The release
// path runs in-process instead of shelling out, so it does not require curl,
// tar, openssl, install, or PowerShell to be present.
func installGoBackend(version string, projectRoot string) error {
	if sourceRoot := preferredInstallSourceRoot(projectRoot, version); sourceRoot != "" {
		command := goSourceBuildCommand(sourceRoot, projectRoot)
		return runCommandFunc(command[0], command[1:])
	}
	return installReleasedGoBinary(version, projectRoot)
}

func goSourceBuildCommand(sourceRoot string, projectRoot string) []string {
	moduleRoot := filepath.Join(sourceRoot, "packages", "ballast-go")
	command := []string{"go", "build", "-C", moduleRoot}
	// Stamp the repository version so rules emitted by a source-built backend
	// match the version the other backends report, instead of falling back to
	// the "dev" default.
	if repoVersion := sourceRepositoryVersion(sourceRoot); repoVersion != "" {
		command = append(command, "-ldflags", "-X main.ballastVersion="+repoVersion)
	}
	return append(command, "-o", filepath.Join(projectRoot, ".ballast", "bin", "ballast-go"), "./cmd/ballast-go")
}

var toolsByLanguage = map[language]toolConfig{
	langTypeScript: typeScriptTool,
	langPython:     pythonTool,
	langGo:         goTool,
	langAnsible:    goTool,
	langTerraform:  goTool,
	langDart:       goTool,
	langDocker:     goTool,
}

var version = "dev"

var (
	ensureInstalledFunc         = ensureInstalled
	execToolFunc                = execTool
	walkDirFunc                 = filepath.WalkDir
	osExecutableFunc            = os.Executable
	execLookPathFunc            = exec.LookPath
	runCommandFunc              = runCommand
	runCommandOutputFunc        = runCommandOutput
	resolveInstalledVersionFunc = resolveInstalledVersion
	collectDoctorBackendsFunc   = collectDoctorBackends
)

var (
	supportedTaskSystems      = []string{"github", "jira", "linear", "none"}
	supportedDeploymentModels = []string{"none", "kubernetes", "serverless", "server", "docker", "hosted"}
	// Built-in code review agents. A repository may also name its own reviewer
	// skill as "skill:<skill-name>", which is why this list is not the whole of
	// the valid value space -- see validCodeReviewer.
	supportedCodeReviewers      = []string{"copilot", "bosun", "none"}
	customCodeReviewerPattern   = regexp.MustCompile(`^skill:[a-z0-9][a-z0-9-]*$`)
	supportedPublishingProfiles = []string{"cli", "apps", "web", "api", "libraries", "sdks", "apt", "brew"}
	publishingProfileAliases    = map[string]string{
		"app":     "apps",
		"library": "libraries",
		"sdk":     "sdks",
	}
)

var defaultLanguageTools = map[string][]string{
	"python":     {"uv", "pyenv"},
	"typescript": {"pnpm", "corepack"},
	"go":         {"go", "gofumpt", "golangci-lint"},
	"terraform":  {"tfenv", "tflint", "trivy"},
	"ansible":    {"ansible-lint", "molecule"},
	"dart":       {"flutter", "fvm"},
	"docker":     {"docker", "hadolint", "trivy"},
}

type monorepoConfig struct {
	Target             string              `json:"target,omitempty"`
	Targets            []string            `json:"targets,omitempty"`
	Agents             []string            `json:"agents,omitempty"`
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
	// IncludeSubmodules re-enables scanning into Git submodules. Discovery
	// skips them by default because a submodule is third-party code, and a
	// language marker inside one says nothing about the parent repository.
	IncludeSubmodules bool `json:"includeSubmodules,omitempty"`
}

// rawMonorepoConfig mirrors monorepoConfig for reading only. Scalar policy
// fields are json.RawMessage so one mistyped value degrades to "that field is
// unset" instead of failing the whole document. monorepoConfig itself keeps
// plain strings because it is also what gets marshalled back out.
type rawMonorepoConfig struct {
	Target             json.RawMessage     `json:"target,omitempty"`
	Targets            []string            `json:"targets,omitempty"`
	Agents             []string            `json:"agents,omitempty"`
	Skills             []string            `json:"skills,omitempty"`
	BallastVersion     json.RawMessage     `json:"ballastVersion,omitempty"`
	Languages          []string            `json:"languages,omitempty"`
	Paths              map[string][]string `json:"paths,omitempty"`
	Tools              map[string][]string `json:"tools,omitempty"`
	Discovery          *discoveryConfig    `json:"discovery,omitempty"`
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

// decodeMonorepoConfig parses .rulesrc.json into the writable config shape.
// Only a structurally broken document is an error; a wrong-typed scalar drops
// just that field.
func decodeMonorepoConfig(data []byte, path string) (*monorepoConfig, error) {
	var raw rawMonorepoConfig
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}

	config := monorepoConfig{
		Target:             tolerantString(raw.Target),
		Targets:            raw.Targets,
		Agents:             raw.Agents,
		Skills:             raw.Skills,
		BallastVersion:     tolerantString(raw.BallastVersion),
		Languages:          raw.Languages,
		Paths:              raw.Paths,
		Tools:              raw.Tools,
		Discovery:          raw.Discovery,
		TaskSystem:         tolerantString(raw.TaskSystem),
		DeploymentModel:    tolerantString(raw.DeploymentModel),
		CodeReviewer:       tolerantString(raw.CodeReviewer),
		HookRunner:         tolerantString(raw.HookRunner),
		PublishingProfiles: raw.PublishingProfiles,
		RuleProfile:        tolerantString(raw.RuleProfile),
	}
	if len(config.Targets) == 0 && strings.TrimSpace(config.Target) != "" {
		config.Targets = []string{strings.TrimSpace(config.Target)}
	}
	return &config, nil
}

type repoProfile struct {
	Language language
	Paths    []string
}

type backendInvocation struct {
	Language language
	Binary   string
	Dir      string
	Env      map[string]string
	Args     []string
}

type doctorBackendStatus struct {
	Name     string
	Version  string
	Location string
	Found    bool
}

type ballastLocalState struct {
	RootStatus  string
	BinStatus   string
	ToolsStatus string
}

type doctorConfigDrift struct {
	MissingConfiguredPaths  []string
	MisconfiguredProfiles   []string
	StaleConfiguredProfiles []string
	UntrackedProfiles       []string
	UntrackedLanguages      []string
	// SkippedSubmodules names the third-party checkouts detection passed over.
	// It is explanatory, not drift: skipping a submodule is correct behaviour,
	// but an unexplained empty profile list is not actionable.
	SkippedSubmodules []string
	ScanError         error
}

const (
	localStatePresent    = "present"
	localStateMissing    = "missing"
	localStateUnreadable = "unreadable"
)

type monorepoPlan struct {
	Invocations []backendInvocation
	Config      monorepoConfig
	Targets     []string
	Common      []string
	Language    []string
	Removed     []string
	Previous    *monorepoConfig
}

type repositoryFactsPayload struct {
	Version                int      `json:"version"`
	RepositoryFactsSection []string `json:"repositoryFactsSection"`
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	selectedLanguage, forwardedArgs, err := parseLanguageArg(args)
	if err != nil {
		fmt.Println(err)
		printUsage()
		return 1
	}

	if len(forwardedArgs) > 0 && forwardedArgs[0] == "install-cli" {
		return runInstallCLI(selectedLanguage, forwardedArgs[1:])
	}
	if len(forwardedArgs) > 0 && forwardedArgs[0] == "doctor" {
		return runDoctor(selectedLanguage, forwardedArgs[1:])
	}
	if len(forwardedArgs) > 0 && forwardedArgs[0] == "upgrade" {
		return runUpgrade(selectedLanguage, forwardedArgs[1:])
	}
	if len(forwardedArgs) > 0 && forwardedArgs[0] == "update" {
		return runUpdate(forwardedArgs[1:])
	}
	if len(forwardedArgs) > 0 && forwardedArgs[0] == "setup-dev" {
		return runSetupDev(forwardedArgs[1:])
	}
	if len(forwardedArgs) > 0 && forwardedArgs[0] == "setup" {
		return runSetup(forwardedArgs[1:])
	}
	if len(forwardedArgs) > 0 && forwardedArgs[0] == "mcp" {
		return runMCP(forwardedArgs[1:])
	}
	if len(forwardedArgs) > 0 && forwardedArgs[0] == "user-skill" {
		return runUserSkill(forwardedArgs[1:])
	}
	if len(forwardedArgs) > 0 && forwardedArgs[0] == "user-rules" {
		return runUserRules(forwardedArgs[1:])
	}

	if hasVersionFlag(forwardedArgs) {
		printVersion()
		return 0
	}

	if isVersionCommand(forwardedArgs) {
		printVersion()
		return 0
	}

	if len(forwardedArgs) == 0 {
		printUsage()
		return 0
	}

	if isHelpCommand(forwardedArgs) {
		printUsage()
		return 0
	}

	root := findProjectRoot("")
	repositoryFactsEnv, cleanupRepositoryFacts, err := prepareRepositoryFactsEnv(root)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	defer cleanupRepositoryFacts()
	refreshConfigRequested := len(forwardedArgs) > 0 && forwardedArgs[0] == "install" && hasFlag(forwardedArgs, "--refresh-config", "")
	normalizedArgs, err := normalizeInstallArgs(forwardedArgs, root)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	forwardedArgs = normalizedArgs

	if selectedLanguage == "" {
		plan, err := resolveMonorepoPlan(root, forwardedArgs)
		if err != nil {
			fmt.Println(err)
			return 1
		}
		if plan != nil {
			ensuredLanguages := map[language]bool{}
			for _, invocation := range plan.Invocations {
				tool, ok := toolsByLanguage[invocation.Language]
				if !ok {
					fmt.Printf("Unsupported language: %s\n", invocation.Language)
					return 1
				}
				if refreshConfigRequested {
					invocation.Env = cloneEnvMap(invocation.Env)
					invocation.Env["BALLAST_REFRESH_SKILLS"] = "1"
					invocation.Env["BALLAST_REFRESH_TASK_RULES"] = "1"
				}
				invocation.Env = mergeResolvedEnv(invocation.Env, repositoryFactsEnv)
				resolved := resolveBackendCommand(invocation.Language, tool, invocation.Args, invocation.Env)
				// A pinned .ballast/ backend older than the wrapper silently
				// emits stale rules and skills, so check its version too —
				// once per language, not once per invocation.
				needsEnsure := !resolved.UseLocal ||
					(resolved.FromProjectLocal && !ensuredLanguages[invocation.Language])
				if needsEnsure {
					if err := ensureInstalledFunc(tool); err != nil {
						fmt.Println(err)
						return 1
					}
					ensuredLanguages[invocation.Language] = true
					resolved = resolveBackendCommand(invocation.Language, tool, invocation.Args, invocation.Env)
				}
				exitCode, err := execToolFunc(resolved.Binary, resolved.Args, invocation.Dir, resolved.Env)
				if err != nil {
					fmt.Println(err)
					return 1
				}
				if exitCode != 0 {
					return exitCode
				}
			}
			if err := cleanupRemovedMonorepoTargets(root, plan); err != nil {
				fmt.Println(err)
				return 1
			}
			if err := cleanupStaleManagedSelections(root, plan); err != nil {
				fmt.Println(err)
				return 1
			}
			if err := updateMonorepoSupportFiles(root, plan, forwardedArgs); err != nil {
				fmt.Println(err)
				return 1
			}
			// Merge taskSystem written by backend invocations (e.g. on a fresh
			// install where plan.Config.TaskSystem starts empty).
			if plan.Config.TaskSystem == "" {
				plan.Config.TaskSystem = readTaskSystem(root)
			}
			if plan.Config.DeploymentModel == "" {
				plan.Config.DeploymentModel = readDeploymentModel(root)
			}
			if plan.Config.CodeReviewer == "" {
				plan.Config.CodeReviewer = readCodeReviewer(root)
			}
			if err := saveMonorepoConfig(root, plan.Config); err != nil {
				fmt.Println(err)
				return 1
			}
			return 0
		}

		// A single-language .rulesrc.json is an explicit Ballast selection.
		// The legacy detector scores that filename as TypeScript, which can
		// otherwise turn a saved Go project into TypeScript on upgrade.
		configured, err := loadMonorepoConfig(root)
		if err != nil {
			fmt.Println(err)
			return 1
		}
		if configured != nil && len(configured.Languages) == 1 && isSupportedLanguage(language(configured.Languages[0])) {
			selectedLanguage = language(configured.Languages[0])
		} else {
			selectedLanguage = detectLanguage(root)
		}
		if selectedLanguage == "" {
			fmt.Printf(
				"Could not detect repository language. Use --language %s.\n",
				strings.Join(languageNames(), "|"),
			)
			return 1
		}
	}

	tool, ok := toolsByLanguage[selectedLanguage]
	if !ok {
		fmt.Printf("Unsupported language: %s\n", selectedLanguage)
		return 1
	}

	singleEnv := map[string]string(nil)
	if refreshConfigRequested {
		singleEnv = map[string]string{
			"BALLAST_REFRESH_SKILLS":     "1",
			"BALLAST_REFRESH_TASK_RULES": "1",
		}
	}
	singleEnv = mergeResolvedEnv(singleEnv, repositoryFactsEnv)
	resolved := resolveBackendCommand(selectedLanguage, tool, forwardedArgs, singleEnv)
	// A pinned .ballast/ backend older than the wrapper silently emits stale
	// rules and skills, so check its version as well as its presence.
	if !resolved.UseLocal || resolved.FromProjectLocal {
		if err := ensureInstalledFunc(tool); err != nil {
			fmt.Println(err)
			return 1
		}
		resolved = resolveBackendCommand(selectedLanguage, tool, forwardedArgs, singleEnv)
	}

	exitCode, err := execToolFunc(resolved.Binary, resolved.Args, "", resolved.Env)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	if exitCode == 0 && refreshConfigRequested {
		if err := cleanupSingleLanguageManagedSelections(root, selectedLanguage); err != nil {
			fmt.Println(err)
			return 1
		}
	}
	return exitCode
}

func parseLanguageArg(args []string) (language, []string, error) {
	var selected language
	forwarded := make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--help" || arg == "-h" {
			printUsage()
			os.Exit(0)
		}
		if strings.HasPrefix(arg, "--language=") {
			raw := strings.TrimSpace(strings.TrimPrefix(arg, "--language="))
			lang := language(strings.ToLower(raw))
			if !isSupportedLanguage(lang) {
				return "", nil, fmt.Errorf("invalid --language: %s", raw)
			}
			selected = lang
			continue
		}
		if arg == "--language" || arg == "-l" {
			if i+1 >= len(args) {
				return "", nil, errors.New("missing value for --language")
			}
			raw := strings.TrimSpace(args[i+1])
			lang := language(strings.ToLower(raw))
			if !isSupportedLanguage(lang) {
				return "", nil, fmt.Errorf("invalid --language: %s", raw)
			}
			selected = lang
			i++
			continue
		}
		forwarded = append(forwarded, arg)
	}

	return selected, forwarded, nil
}

func printUsage() {
	fmt.Println("ballast installs AI agent rules for Cursor, Claude Code, OpenCode, Codex, and Gemini CLI.")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  ballast [flags] <command> [command flags]")
	fmt.Println()
	fmt.Println("Commands:")
	fmt.Println("  install     Install agent rules for the detected or selected language (`--refresh-config` reuses saved .rulesrc.json settings)")
	fmt.Println("  install-cli Install or upgrade backend CLIs (latest by default, or a specific --version)")
	fmt.Println("  setup-dev   Prepare the repository development environment before agent work")
	fmt.Println("  setup       Bootstrap portable user SDLC rules, Ballast management skill, and local stdio MCP for detected Claude Code and Codex agents")
	fmt.Println("  mcp serve   Run Ballast's local stdio MCP server for agent-driven repository inspection and management")
	fmt.Println("  doctor      Check local Ballast CLI versions and .rulesrc.json metadata (`--fix` installs/upgrades CLIs and refreshes config; add `--patch` with `--fix` to merge backend file updates during refresh)")
	fmt.Println("  upgrade     Rewrite .rulesrc.json to the running ballast version and sync backend CLIs (`--patch` and `--force` forward to the backend refresh)")
	fmt.Println("  update      Upgrade the ballast CLI itself via Homebrew (`brew update && brew upgrade ...`)")
	fmt.Println("  user-skill  Install, remove, or show the user-level `ballast` skill for Claude Code and Codex (`install|remove|status`, `--target claude,codex`, `--force`)")
	fmt.Println("  user-rules  Install, remove, or show portable user-level SDLC guidance for Claude Code and Codex")
	fmt.Println("  help        Show help for ballast")
	fmt.Println("  version     Print the ballast wrapper version")
	fmt.Println()
	fmt.Println("Flags:")
	fmt.Printf("  -l, --language string   Force the language backend (%s)\n", strings.Join(languageNames(), "|"))
	fmt.Println("  -h, --help              Show help")
	fmt.Println("  -v, --version           Print version")
	fmt.Println()
	fmt.Println("Common install flags:")
	fmt.Println("  -t, --target string     AI platform(s): cursor, claude, opencode, codex, gemini")
	fmt.Println("  -a, --agent string      Agent(s) to install, comma-separated or repeated")
	fmt.Println("  -s, --skill string      Skill(s) to install, comma-separated or repeated")
	fmt.Println("                          (ballast-audit is installed by default with every install)")
	fmt.Println("      --all               Install all agents")
	fmt.Println("      --all-skills        Install all skills")
	fmt.Println("      --yes               Run non-interactively")
	fmt.Println()
	fmt.Println("Examples:")
	fmt.Println("  ballast")
	fmt.Println("  ballast install --target cursor --all")
	fmt.Println("  ballast install --target codex --all-skills")
	fmt.Println("  ballast install --target cursor,claude --all")
	fmt.Println("  ballast install --target gemini --all")
	fmt.Println("  ballast install --remove-target codex")
	fmt.Println("  ballast install --remove-language python")
	fmt.Println("  ballast install --target claude --skill owasp-security-scan")
	fmt.Println("  ballast install --target codex --agent publishing --deployment-model kubernetes")
	fmt.Println("  ballast install --refresh-config")
	fmt.Println("  ballast install-cli --language python")
	fmt.Println("  ballast setup-dev")
	fmt.Println("  ballast setup")
	fmt.Println("  ballast setup --status")
	fmt.Println("  ballast doctor")
	fmt.Println("  ballast doctor --fix")
	fmt.Println("  ballast update")
	fmt.Println("  ballast user-skill install")
	fmt.Println("  ballast user-rules install")
	fmt.Println("  ballast user-rules remove --target codex")
	fmt.Println("  ballast user-rules audit --no-provider-paths")
	fmt.Println("  ballast upgrade")
	fmt.Println("  ballast upgrade --patch")
	fmt.Println("  ballast upgrade --force")
	fmt.Println("  ballast install-cli --language go --version 5.0.2")
	fmt.Println("  ballast install --target cursor --all --yes   # auto-detect and install across a TypeScript/Python/Go/Ansible/Terraform/Dart/Docker repo")
	fmt.Println("  ballast --language python install --target codex --agent linting")
	fmt.Println("  ballast --language ansible install --target cursor --all")
	fmt.Println("  ballast --language terraform install --target cursor --all")
	fmt.Println("  ballast --version")
	fmt.Println()
	fmt.Println("When --language is omitted, ballast detects the repository layout.")
	fmt.Println("Install target behavior: `--target` adds to the saved targets in `.rulesrc.json`; use `--remove-target` to stop managing a target and clean up Ballast-managed files for it.")
	fmt.Println("Install language behavior: `--remove-language` removes languages from `.rulesrc.json`, removes their `paths`, and prunes stale Ballast-managed rule files.")
	fmt.Println("Publishing deployment model behavior: `--deployment-model` stores app/service deployment guidance as one of none, kubernetes, serverless, server, docker, or hosted. Use `none` for CLI, library, or SDK-only projects.")
	fmt.Printf("Publishing scope behavior: set `publishingProfiles` in `.rulesrc.json` to limit which publishing rules load into every session (%s). Unset emits every variant except `apt` and `brew`, which are always opt-in, and `web`/`api`, which are excluded when `deploymentModel` is `none`. Listing a profile explicitly overrides both exclusions. Example: \"publishingProfiles\": [\"cli\", \"libraries\"] for a repo that ships a CLI and libraries but no web app or API.\n", strings.Join(supportedPublishingProfiles, ", "))
	fmt.Println("Single-language repos are forwarded to the matching backend CLI.")
	fmt.Println("Mixed TypeScript/Python/Go/Ansible/Terraform/Dart repos install all rules at the repo root under per-language directories (for example `.claude/rules/typescript/`, `.gemini/rules/python/`, and `.codex/rules/dart/`).")
}

func printVersion() {
	fmt.Println(resolveVersion())
}

func resolveVersion() string {
	if strings.TrimSpace(version) != "" && version != "dev" {
		return version
	}

	info, ok := debug.ReadBuildInfo()
	if ok {
		if strings.TrimSpace(info.Main.Version) != "" && info.Main.Version != "(devel)" {
			return info.Main.Version
		}
	}

	return version
}

func releaseVersion(raw string) string {
	trimmed := normalizeVersion(raw)
	if trimmed == "" || trimmed == "dev" || trimmed == "(devel)" {
		return ""
	}
	return trimmed
}

func normalizeVersion(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "v")
	return trimmed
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

func isSupportedLanguage(lang language) bool {
	for _, candidate := range supportedLanguages {
		if candidate == lang {
			return true
		}
	}
	return false
}

func languageNames() []string {
	names := make([]string, 0, len(supportedLanguages))
	for _, lang := range supportedLanguages {
		names = append(names, string(lang))
	}
	return names
}

// runToolInstall installs one backend. Tools that install themselves in-process
// take precedence over tools that shell out to an external package manager, so
// both the install-cli and auto-install paths agree on how a backend arrives.
func runToolInstall(tool toolConfig, version string, projectRoot string) error {
	if tool.install != nil {
		return tool.install(version, projectRoot)
	}
	if tool.installCommand == nil {
		return fmt.Errorf("no installer is configured for %s", tool.binary)
	}

	command, err := tool.installCommand(version, projectRoot)
	if err != nil {
		return fmt.Errorf("prepare install for %s: %w", tool.binary, err)
	}
	if len(command) == 0 {
		return fmt.Errorf("no installer is configured for %s", tool.binary)
	}
	return runCommandFunc(command[0], command[1:])
}

func ensureInstalled(tool toolConfig) error {
	root := findProjectRoot("")
	lang, ok := languageForBinary(tool.binary)
	if !ok {
		return fmt.Errorf("unsupported tool binary: %s", tool.binary)
	}
	local := projectLocalBackendCommand(root, lang)
	desiredVersion := resolveVersion()
	desiredRelease := releaseVersion(desiredVersion)
	if local.Binary != "" {
		if desiredRelease == "" {
			// A dev wrapper has no release to pin against, but inside a Ballast
			// source checkout the repository version is what the backend must
			// match. Without this a stale .ballast/ backend silently wins over
			// the working tree, and an agent or skill the source added reads
			// back as "Unknown" rather than as a version mismatch.
			sourceRoot := preferredInstallSourceRoot(root, desiredVersion)
			if sourceRoot == "" {
				return nil
			}
			repositoryVersion := sourceRepositoryVersion(sourceRoot)
			if repositoryVersion == "" {
				return nil
			}
			currentVersion, versionErr := resolveCommandVersion(local.Binary)
			if versionErr == nil && normalizeVersion(currentVersion) == normalizeVersion(repositoryVersion) {
				return nil
			}
			if versionErr == nil {
				fmt.Printf(
					"%s %s does not match this checkout (%s). Rebuilding from source...\n",
					tool.binary,
					currentVersion,
					repositoryVersion,
				)
			} else {
				fmt.Printf(
					"Could not determine %s version (%v). Rebuilding from source to match this checkout (%s)...\n",
					tool.binary,
					versionErr,
					repositoryVersion,
				)
			}
		} else {
			currentVersion, versionErr := resolveCommandVersion(local.Binary)
			if versionErr == nil && normalizeVersion(currentVersion) == normalizeVersion(desiredRelease) {
				return nil
			}
			if versionErr == nil {
				fmt.Printf(
					"%s %s does not match ballast %s. Reinstalling...\n",
					tool.binary,
					currentVersion,
					desiredRelease,
				)
			} else {
				fmt.Printf(
					"Could not determine %s version (%v). Reinstalling to match ballast %s...\n",
					tool.binary,
					versionErr,
					desiredRelease,
				)
			}
		}
	} else {
		fmt.Printf("%s not found in %s. Installing...\n", tool.binary, filepath.Join(root, ".ballast"))
	}

	if !tool.hasInstaller() {
		return fmt.Errorf("%s is not installed and no installer is configured", tool.binary)
	}

	if err := ensureLocalToolDirs(root); err != nil {
		return err
	}

	if err := runToolInstall(tool, desiredVersion, root); err != nil {
		return fmt.Errorf("failed to install %s: %w", tool.binary, err)
	}

	local = projectLocalBackendCommand(root, lang)
	if local.Binary == "" {
		return fmt.Errorf("installed dependencies but %s is still not available in %s", tool.binary, filepath.Join(root, ".ballast"))
	}
	return nil
}

func runInstallCLI(selectedLanguage language, args []string) int {
	requestedVersion, err := parseInstallCLIVersion(args)
	if err != nil {
		fmt.Println(err)
		return 1
	}

	root := findProjectRoot("")
	version, err := resolveInstallCLIVersion(root, requestedVersion)
	if err != nil {
		fmt.Println(err)
		return 1
	}

	return installCLIs(selectedLanguage, version)
}

func installCLIs(selectedLanguage language, version string) int {
	root := findProjectRoot("")
	if err := ensureLocalToolDirs(root); err != nil {
		fmt.Println(err)
		return 1
	}
	var languagesToInstall []language
	if selectedLanguage != "" {
		languagesToInstall = []language{selectedLanguage}
	} else {
		languagesToInstall = slices.Clone(installableBackendLanguages)
	}

	for _, lang := range languagesToInstall {
		tool, ok := toolsByLanguage[lang]
		if !ok {
			fmt.Printf("Unsupported language: %s\n", lang)
			return 1
		}
		if err := runToolInstall(tool, version, root); err != nil {
			fmt.Printf("failed to install %s: %v\n", tool.binary, err)
			return 1
		}
	}

	return 0
}

func resolveInstallCLIVersion(root string, requestedVersion string) (string, error) {
	if strings.TrimSpace(requestedVersion) != "" {
		return requestedVersion, nil
	}
	if sourceModeInstall(root) {
		return "", nil
	}
	config, err := loadDoctorConfig(root)
	if err != nil {
		return "", err
	}
	if config == nil {
		return "", nil
	}
	requiredVersion := releaseVersion(config.BallastVersion)
	if requiredVersion == "" {
		return "", nil
	}
	currentVersion := releaseVersion(resolveVersion())
	if currentVersion != "" && compareVersions(currentVersion, requiredVersion) < 0 {
		return "", fmt.Errorf(".rulesrc.json requires Ballast %s but this ballast is %s. Update Ballast before running install-cli", requiredVersion, currentVersion)
	}
	return requiredVersion, nil
}

func compareVersions(left string, right string) int {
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
		number, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		parsed = append(parsed, number)
	}
	return parsed, true
}

type setupDevCommand struct {
	Name        string
	Args        []string
	Remediation string
}

func runSetupDev(args []string) int {
	if len(args) > 0 {
		fmt.Printf("setup-dev does not accept arguments: %s\n", strings.Join(args, " "))
		return 1
	}

	root := findProjectRoot("")
	commands := setupDevCommands(root)
	fmt.Printf("Preparing development environment in %s\n", root)
	if len(commands) == 0 {
		fmt.Println("No setup steps detected for this repository.")
		return 0
	}
	fmt.Printf("Detected package manager: %s\n", commands[len(commands)-1].Name)

	previousDir, err := os.Getwd()
	if err != nil {
		fmt.Printf("setup-dev could not read current directory: %v\n", err)
		return 1
	}
	if err := os.Chdir(root); err != nil {
		fmt.Printf("setup-dev could not enter project root %s: %v\n", root, err)
		return 1
	}
	defer func() {
		if err := os.Chdir(previousDir); err != nil {
			fmt.Printf("warning: could not restore working directory %s: %v\n", previousDir, err)
		}
	}()

	for _, command := range commands {
		fmt.Printf("Running: %s\n", formatCommand(command.Name, command.Args))
		if err := runCommandFunc(command.Name, command.Args); err != nil {
			fmt.Printf("setup command failed: %s\n", formatCommand(command.Name, command.Args))
			fmt.Printf("Error: %v\n", err)
			if command.Remediation != "" {
				fmt.Printf("Manual remediation: %s\n", command.Remediation)
			}
			return 1
		}
	}
	fmt.Println("Development environment setup complete.")
	return 0
}

func setupDevCommands(root string) []setupDevCommand {
	manager, declared := detectNodePackageManager(root)
	if manager == "" {
		manager = configuredPackageManager(root, "typescript")
	}
	if manager == "" {
		return nil
	}

	commands := []setupDevCommand{}
	if declared && corepackManagedPackageManager(manager) {
		commands = append(commands, setupDevCommand{
			Name:        "corepack",
			Args:        []string{"enable"},
			Remediation: "run `corepack enable`, then rerun `ballast setup-dev`.",
		})
	}
	commands = append(commands, setupDevCommand{
		Name:        manager,
		Args:        []string{"install"},
		Remediation: fmt.Sprintf("install `%s` or run `%s install` from the project root after fixing the package manager.", manager, manager),
	})
	return commands
}

func configuredPackageManager(root string, lang string) string {
	config, err := loadDoctorConfig(root)
	if err != nil || config == nil {
		return ""
	}
	normalizedLanguage := strings.ToLower(strings.TrimSpace(lang))
	for language, tools := range config.Tools {
		if strings.ToLower(strings.TrimSpace(language)) != normalizedLanguage {
			continue
		}
		for _, tool := range tools {
			manager := packageManagerName(tool)
			if safeNodePackageManager(manager) {
				return manager
			}
		}
	}
	return ""
}

func detectNodePackageManager(root string) (string, bool) {
	metadata, ok := loadPackageJSONMetadata(root)
	hasDeclaredPackageManager := false
	if ok {
		if manager := packageManagerName(metadata.PackageManager); manager != "" {
			hasDeclaredPackageManager = true
			if safeNodePackageManager(manager) {
				return manager, true
			}
		}
	}
	switch {
	case fileExists(filepath.Join(root, "pnpm-lock.yaml")):
		return "pnpm", false
	case fileExists(filepath.Join(root, "yarn.lock")):
		return "yarn", false
	case fileExists(filepath.Join(root, "package-lock.json")):
		return "npm", false
	case ok && !hasDeclaredPackageManager:
		return "npm", false
	default:
		return "", false
	}
}

func packageManagerName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if index := strings.Index(trimmed, "@"); index > 0 {
		trimmed = strings.TrimSpace(trimmed[:index])
	}
	return strings.ToLower(trimmed)
}

func safeNodePackageManager(manager string) bool {
	switch manager {
	case "npm", "pnpm", "yarn":
		return true
	default:
		return false
	}
}

func corepackManagedPackageManager(manager string) bool {
	switch manager {
	case "pnpm", "yarn":
		return true
	default:
		return false
	}
}

func formatCommand(name string, args []string) string {
	parts := append([]string{name}, args...)
	return strings.Join(parts, " ")
}

func runDoctor(selectedLanguage language, args []string) int {
	fix, patch, err := parseDoctorFix(args)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	root := findProjectRoot("")
	printDoctorSummary(root, selectedLanguage, fix)

	if fix {
		return runDoctorFix(root, selectedLanguage, patch, false)
	}
	return 0
}

func runUpdate(args []string) int {
	if len(args) > 0 {
		fmt.Printf("unknown update option: %s\n", args[0])
		return 1
	}
	if !detectBrewInstall() {
		fmt.Println("ballast update is only supported for Homebrew installations.")
		fmt.Println("To upgrade a non-Homebrew install, download the latest release from GitHub.")
		return 1
	}
	if runtime.GOOS == "darwin" {
		if wrong, err := detectWrongBrewCask(); err == nil && wrong {
			fmt.Println("WARNING: The core Homebrew cask \"ballast\" (an unrelated audio-balance app) is installed.")
			fmt.Println("This conflicts with everydaydevopsio/ballast. Fixing automatically...")
			if err := runCommandFunc("brew", []string{"uninstall", "--cask", "ballast"}); err != nil {
				fmt.Printf("brew uninstall of wrong cask failed: %v\n", err)
				return 1
			}
			fmt.Println("Installing the correct cask from everydaydevopsio/ballast tap...")
			if err := runCommandFunc("brew", []string{"install", "--cask", "everydaydevopsio/ballast/ballast"}); err != nil {
				fmt.Printf("brew install failed: %v\n", err)
				return 1
			}
			fmt.Println("ballast reinstalled from the correct tap. Run `ballast upgrade` to update .rulesrc.json and sync backend CLIs.")
			return 0
		}
	}
	fmt.Println("Updating Homebrew...")
	if err := runCommandFunc("brew", []string{"update"}); err != nil {
		fmt.Printf("brew update failed: %v\n", err)
		return 1
	}
	fmt.Println("Upgrading ballast via Homebrew...")
	if err := runCommandFunc("brew", brewUpgradeArgs()); err != nil {
		fmt.Printf("brew upgrade failed: %v\n", err)
		return 1
	}
	fmt.Println("ballast upgraded. Run `ballast upgrade` to update .rulesrc.json and sync backend CLIs.")
	return 0
}

// ballastManagedGitPaths lists the repository-relative paths an upgrade may
// rewrite: each configured target's directory, its manifest, and .rulesrc.json.
// Scoped deliberately -- unrelated uncommitted work must not block an upgrade.
func ballastManagedGitPaths(root string, config *monorepoConfig) []string {
	seen := map[string]bool{}
	var paths []string
	add := func(abs string) {
		rel, err := filepath.Rel(root, abs)
		if err != nil || rel == "" || strings.HasPrefix(rel, "..") {
			return
		}
		if _, statErr := os.Stat(abs); statErr != nil {
			return
		}
		if seen[rel] {
			return
		}
		seen[rel] = true
		paths = append(paths, rel)
	}
	add(filepath.Join(root, ".rulesrc.json"))
	if config != nil {
		for _, target := range config.Targets {
			add(targetRootDir(root, target))
			add(supportFilePath(root, target))
		}
	}
	sort.Strings(paths)
	return paths
}

// pendingBallastChanges returns `git status --porcelain` lines for the given
// paths. A non-nil error means git could not answer, which includes the project
// not being a git repository at all.
func pendingBallastChanges(root string, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	args := append([]string{"-C", root, "status", "--porcelain", "--"}, paths...)
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("git status failed: %s", strings.TrimSpace(string(out)))
	}
	var changes []string
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			changes = append(changes, line)
		}
	}
	return changes, nil
}

// verifyUpgradePreconditions refuses to start an upgrade that could not be
// undone. An upgrade applies target by target and aborts on the first backend
// error, so a failed run can leave targets on different content versions. From
// a clean tree that is recoverable with `git checkout`; from a dirty one, or
// with no git at all, it is not. --force accepts that risk.
func verifyUpgradePreconditions(root string, config *monorepoConfig, force bool) error {
	if force {
		return nil
	}
	if !insideGitRepository(root) {
		return fmt.Errorf(
			"upgrade needs a git repository so a partial upgrade can be undone with git checkout.\n"+
				"%s is not tracked by git.\n"+
				"Initialise one, or re-run with --force to upgrade anyway.", root)
	}
	changes, err := pendingBallastChanges(root, ballastManagedGitPaths(root, config))
	if err != nil {
		return fmt.Errorf("%v\nRe-run with --force to upgrade anyway.", err)
	}
	if len(changes) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("upgrade needs a clean starting point for Ballast-managed files.\n")
	b.WriteString("An upgrade that fails part-way leaves targets on different content versions;\n")
	b.WriteString("from a clean tree that is recoverable with git checkout, but these changes\n")
	b.WriteString("would be lost:\n")
	for _, change := range changes {
		b.WriteString("  " + change + "\n")
	}
	b.WriteString("Commit or stash them, or re-run with --force to upgrade anyway.")
	return errors.New(b.String())
}

// insideGitRepository reports whether root is tracked by git, including when the
// repository root is an ancestor of root.
func insideGitRepository(root string) bool {
	out, err := exec.Command("git", "-C", root, "rev-parse", "--is-inside-work-tree").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

func runUpgrade(selectedLanguage language, args []string) int {
	patch, force, err := parseUpgradeOptions(args)
	if err != nil {
		fmt.Println(err)
		return 1
	}

	root := findProjectRoot("")
	config, err := loadDoctorConfig(root)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	if config == nil {
		fmt.Println("upgrade requires an existing .rulesrc.json; run ballast install first")
		return 1
	}

	if err := verifyUpgradePreconditions(root, config, force); err != nil {
		fmt.Println(err)
		return 1
	}

	configPath := filepath.Join(root, ".rulesrc.json")
	originalConfig, err := os.ReadFile(configPath)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	configInfo, err := os.Stat(configPath)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	config.BallastVersion = normalizeVersion(resolveRecordedVersion(root))
	if err := saveMonorepoConfig(root, *config); err != nil {
		fmt.Println(err)
		return 1
	}
	printDoctorSummary(root, selectedLanguage, true)
	installVersion := config.BallastVersion
	if preferredSourceRoot(root) != "" {
		installVersion = ""
	}
	fix := runDoctorFixWithVersion
	if doctorFixForUpgrade != nil {
		fix = doctorFixForUpgrade
	}
	code := fix(root, selectedLanguage, patch, force, installVersion)
	if code != 0 {
		if err := os.WriteFile(configPath, originalConfig, configInfo.Mode().Perm()); err != nil {
			fmt.Printf("failed to restore .rulesrc.json after upgrade failure: %v\n", err)
		}
	}
	return code
}

var doctorFixForUpgrade func(string, language, bool, bool, string) int

func runDoctorFix(root string, selectedLanguage language, patch bool, force bool) int {
	return runDoctorFixWithVersion(
		root,
		selectedLanguage,
		patch,
		force,
		normalizeVersion(desiredDoctorInstallVersion(root)),
	)
}

func runDoctorFixWithVersion(root string, selectedLanguage language, patch bool, force bool, desiredVersion string) int {
	for _, backend := range doctorFixBackends(root, selectedLanguage) {
		if exitCode := installCLIs(backend, desiredVersion); exitCode != 0 {
			return exitCode
		}
	}
	if !fileExists(filepath.Join(root, ".rulesrc.json")) {
		return 0
	}
	configPath := filepath.Join(root, ".rulesrc.json")
	originalConfig, err := os.ReadFile(configPath)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	configInfo, err := os.Stat(configPath)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	if err := refreshDoctorConfigProfiles(root, selectedLanguage); err != nil {
		fmt.Println(err)
		return 1
	}

	refreshArgs := []string{"install", "--refresh-config"}
	if patch {
		refreshArgs = append(refreshArgs, "--patch")
	}
	if force {
		refreshArgs = append(refreshArgs, "--force")
	}
	if selectedLanguage != "" {
		refreshArgs = append([]string{"--language", string(selectedLanguage)}, refreshArgs...)
	}
	exitCode := run(refreshArgs)
	if exitCode != 0 {
		if err := os.WriteFile(configPath, originalConfig, configInfo.Mode().Perm()); err != nil {
			fmt.Println(err)
		}
		return exitCode
	}
	if persisted := doctorConfigVersionToPersist(root, desiredVersion); persisted != "" {
		if err := rewriteDoctorConfigVersion(root, persisted); err != nil {
			fmt.Println(err)
			return 1
		}
	}
	return 0
}

func doctorFixBackends(root string, selectedLanguage language) []language {
	if selectedLanguage != "" {
		return []language{selectedLanguage}
	}
	// A configured repair or upgrade needs only its selected backends. An
	// unconfigured doctor run retains the all-backend recovery behavior.
	return configuredDoctorBackendLanguages(root)
}

// sourceModeInstall reports whether backends should be built from a local
// checkout rather than downloaded. This keys off the wrapper binary and the
// source root only -- never the version recorded in .rulesrc.json, which during
// a release bump names a version that is not published yet.
func sourceModeInstall(root string) bool {
	return releaseVersion(resolveVersion()) == "" && preferredSourceRoot(root) != ""
}

// doctorConfigVersionToPersist separates the install-path version from the one
// written to .rulesrc.json. In source mode the install version is the wrapper's
// own "dev", which must never be persisted; record the repository version
// instead.
func doctorConfigVersionToPersist(root string, desiredVersion string) string {
	if releaseVersion(desiredVersion) != "" {
		return desiredVersion
	}
	return releaseVersion(resolveRecordedVersion(root))
}

func desiredDoctorInstallVersion(root string) string {
	if sourceModeInstall(root) {
		return resolveVersion()
	}
	config, err := loadDoctorConfig(root)
	if err == nil && config != nil {
		if release := releaseVersion(config.BallastVersion); release != "" {
			return release
		}
	}
	return resolveVersion()
}

func rewriteDoctorConfigVersion(root string, version string) error {
	config, err := loadDoctorConfig(root)
	if err != nil {
		return err
	}
	if config == nil {
		return nil
	}
	config.BallastVersion = normalizeVersion(version)
	return saveMonorepoConfig(root, *config)
}

func printDoctorSummary(root string, selectedLanguage language, fix bool) {
	fmt.Println("Ballast doctor")
	fmt.Printf("Project root: %s\n", root)
	if selectedLanguage != "" {
		fmt.Printf("Fix target: %s\n", selectedLanguage)
	}
	if fix {
		fmt.Println("Mode: fix")
	}
	fmt.Println()

	fmt.Println("Installed backends:")
	for _, status := range collectDoctorBackendsFunc(root) {
		if !status.Found {
			fmt.Printf("- %s: not found\n", status.Name)
			continue
		}
		version := status.Version
		if strings.TrimSpace(version) == "" {
			version = "unknown"
		}
		fmt.Printf("- %s: %s (%s)\n", status.Name, version, status.Location)
	}
	fmt.Println()

	printDoctorLocalState(root)
	printDoctorBrewCaskWarning()
	printDoctorUserSkill()

	fmt.Println("Config:")
	configPath := filepath.Join(root, ".rulesrc.json")
	config, err := loadDoctorConfig(root)
	if err != nil {
		fmt.Printf("- .rulesrc.json: unreadable (%v)\n", err)
		fmt.Println()
		printDoctorLanguageDetection(root, nil)
		return
	}
	if config == nil {
		fmt.Println("- .rulesrc.json: not found")
		fmt.Println()
		// A repository with no config is exactly where this matters most: it is
		// the state someone is in before their first install, and if every
		// language marker lives in a submodule they would otherwise be told
		// nothing about why nothing was detected.
		printDoctorLanguageDetection(root, nil)
		return
	}
	fmt.Printf("- file: %s\n", configPath)
	if strings.TrimSpace(config.BallastVersion) == "" {
		fmt.Println("- ballastVersion: missing")
	} else {
		fmt.Printf("- ballastVersion: %s\n", config.BallastVersion)
	}
	if len(config.Targets) > 0 {
		fmt.Printf("- targets: %s\n", strings.Join(config.Targets, ", "))
	}
	if len(config.Agents) > 0 {
		fmt.Printf("- agents: %s\n", strings.Join(config.Agents, ", "))
	}
	if len(config.Skills) > 0 {
		fmt.Printf("- skills: %s\n", strings.Join(config.Skills, ", "))
	}
	if len(config.Languages) > 0 {
		fmt.Printf("- languages: %s\n", strings.Join(config.Languages, ", "))
	}
	if formattedPaths := formatDoctorConfigPaths(config.Languages, config.Paths); formattedPaths != "" {
		fmt.Printf("- paths: %s\n", formattedPaths)
	}
	if formattedTools := formatDoctorConfigPaths(config.Languages, config.Tools); formattedTools != "" {
		fmt.Printf("- tools: %s\n", formattedTools)
	}
	if config.Discovery != nil && len(config.Discovery.ExcludePaths) > 0 {
		fmt.Printf("- discovery.excludePaths: %s\n", strings.Join(config.Discovery.ExcludePaths, ","))
	}
	if strings.TrimSpace(config.TaskSystem) != "" {
		fmt.Printf("- taskSystem: %s\n", config.TaskSystem)
	}
	if strings.TrimSpace(config.CodeReviewer) != "" {
		fmt.Printf("- codeReviewer: %s\n", config.CodeReviewer)
	}
	if strings.TrimSpace(config.HookRunner) != "" {
		fmt.Printf("- hookRunner: %s\n", config.HookRunner)
	}
	if strings.TrimSpace(config.DeploymentModel) != "" {
		fmt.Printf("- deploymentModel: %s\n", config.DeploymentModel)
	}
	if len(config.PublishingProfiles) > 0 {
		fmt.Printf("- publishingProfiles: %s\n", strings.Join(config.PublishingProfiles, ", "))
	}
	printDoctorConfigDrift(root, config)
	fmt.Println()
	printDoctorLanguageDetection(root, config)
}

// printDoctorLanguageDetection explains what detection passed over. It runs
// whether or not a config exists, because a skipped submodule is a property of
// the repository rather than of the saved configuration.
func printDoctorLanguageDetection(root string, config *monorepoConfig) {
	_, skippedSubmodules, err := detectRepoProfilesReportingSkips(root, config)
	if err != nil {
		return
	}
	lines := skippedSubmoduleReport(skippedSubmodules)
	if len(lines) == 0 {
		return
	}
	fmt.Println("Language detection:")
	for _, line := range lines {
		fmt.Println(line)
	}
	fmt.Println()
}

func printDoctorConfigDrift(root string, config *monorepoConfig) {
	drift := analyzeDoctorConfigDrift(root, config)
	if !drift.hasDrift() && drift.ScanError == nil {
		return
	}
	fmt.Println()
	fmt.Println("Config drift:")
	if drift.ScanError != nil {
		fmt.Printf("- scan error: %v\n", drift.ScanError)
		return
	}
	for _, item := range drift.MissingConfiguredPaths {
		fmt.Printf("- missing configured path: %s\n", item)
	}
	for _, item := range drift.MisconfiguredProfiles {
		fmt.Printf("- misconfigured profile: %s\n", item)
	}
	for _, item := range drift.StaleConfiguredProfiles {
		fmt.Printf("- stale configured profile: %s\n", item)
	}
	for _, item := range drift.UntrackedProfiles {
		fmt.Printf("- untracked detected profile: %s\n", item)
	}
	for _, item := range drift.UntrackedLanguages {
		fmt.Printf("- untracked detected language: %s\n", item)
	}
	if len(drift.MissingConfiguredPaths) > 0 ||
		len(drift.StaleConfiguredProfiles) > 0 ||
		len(drift.UntrackedProfiles) > 0 ||
		len(drift.UntrackedLanguages) > 0 {
		fmt.Println("- remediation: Run `ballast doctor --fix` to refresh saved languages and paths from current repository detection.")
	}
	if len(drift.MisconfiguredProfiles) > 0 {
		fmt.Println("- remediation: Run `ballast install --remove-language typescript --yes` if this is not a TypeScript project, or add tsconfig.json when it should be managed as TypeScript.")
	}
}

func (drift doctorConfigDrift) hasDrift() bool {
	return len(drift.MissingConfiguredPaths) > 0 ||
		len(drift.MisconfiguredProfiles) > 0 ||
		len(drift.StaleConfiguredProfiles) > 0 ||
		len(drift.UntrackedProfiles) > 0 ||
		len(drift.UntrackedLanguages) > 0
}

func analyzeDoctorConfigDrift(root string, config *monorepoConfig) doctorConfigDrift {
	if config == nil {
		return doctorConfigDrift{}
	}
	detected, skippedSubmodules, err := detectRepoProfilesReportingSkips(root, config)
	if err != nil {
		return doctorConfigDrift{ScanError: err}
	}
	detectedPaths := profileRelativePathMap(root, detected)
	configuredPaths := normalizedConfigPathMap(config)
	configuredLanguages := configuredLanguageSet(config)
	drift := doctorConfigDrift{}

	for _, lang := range orderedConfigPathLanguages(config) {
		for _, configuredPath := range configuredPaths[lang] {
			if !fileExists(filepath.Join(root, configuredPath)) {
				drift.MissingConfiguredPaths = append(drift.MissingConfiguredPaths, string(lang)+"="+configuredPath)
				continue
			}
			if issue := configuredProfileIssue(root, lang, configuredPath); issue != "" {
				drift.MisconfiguredProfiles = append(drift.MisconfiguredProfiles, issue)
				continue
			}
			if !stringSliceContains(detectedPaths[lang], configuredPath) {
				drift.StaleConfiguredProfiles = append(drift.StaleConfiguredProfiles, string(lang)+"="+configuredPath)
			}
		}
	}

	for _, profile := range detected {
		paths := detectedPaths[profile.Language]
		if !configuredLanguages[profile.Language] {
			drift.UntrackedLanguages = append(drift.UntrackedLanguages, string(profile.Language)+"="+strings.Join(paths, ","))
			continue
		}
		for _, detectedPath := range paths {
			if !stringSliceContains(configuredPaths[profile.Language], detectedPath) {
				drift.UntrackedProfiles = append(drift.UntrackedProfiles, string(profile.Language)+"="+detectedPath)
			}
		}
	}
	drift.SkippedSubmodules = skippedSubmodules
	return drift
}

func configuredProfileIssue(root string, lang language, configuredPath string) string {
	if lang != langTypeScript {
		return ""
	}
	absolutePath := filepath.Join(root, configuredPath)
	if fileExists(filepath.Join(absolutePath, "tsconfig.json")) {
		return ""
	}
	metadata, ok := loadPackageJSONMetadata(absolutePath)
	if !ok || !looksLikeJavaScriptComponent(metadata) {
		return ""
	}
	return fmt.Sprintf("%s=%s looks like a JavaScript package without tsconfig.json", lang, configuredPath)
}

func refreshDoctorConfigProfiles(root string, selectedLanguage language) error {
	config, err := loadDoctorConfig(root)
	if err != nil {
		return err
	}
	if config == nil {
		return nil
	}
	detected, err := detectRepoProfilesWithConfig(root, config)
	if err != nil {
		return err
	}
	if len(detected) == 0 {
		return nil
	}
	if selectedLanguage == "" {
		config.Languages = make([]string, 0, len(detected))
		config.Paths = map[string][]string{}
	} else {
		normalizeDoctorConfigProfiles(config)
	}
	for _, profile := range detected {
		if selectedLanguage != "" && profile.Language != selectedLanguage {
			continue
		}
		if selectedLanguage != "" && !slices.Contains(config.Languages, string(profile.Language)) {
			config.Languages = append(config.Languages, string(profile.Language))
		}
		if config.Paths == nil {
			config.Paths = map[string][]string{}
		}
		if selectedLanguage == "" {
			config.Languages = append(config.Languages, string(profile.Language))
		}
		config.Paths[string(profile.Language)] = relativePaths(root, profile.Paths)
	}
	return saveMonorepoConfig(root, *config)
}

func normalizeDoctorConfigProfiles(config *monorepoConfig) {
	if config == nil {
		return
	}
	languages := make([]string, 0, len(config.Languages))
	seenLanguages := map[string]bool{}
	for _, rawLanguage := range config.Languages {
		lang := language(strings.ToLower(strings.TrimSpace(rawLanguage)))
		if !isSupportedLanguage(lang) || seenLanguages[string(lang)] {
			continue
		}
		languages = append(languages, string(lang))
		seenLanguages[string(lang)] = true
	}
	paths := map[string][]string{}
	for rawLanguage, rawPaths := range config.Paths {
		lang := language(strings.ToLower(strings.TrimSpace(rawLanguage)))
		if !isSupportedLanguage(lang) {
			continue
		}
		for _, rawPath := range rawPaths {
			normalizedPath, ok := normalizeConfigRelativePath(rawPath)
			if !ok {
				continue
			}
			paths[string(lang)] = append(paths[string(lang)], normalizedPath)
		}
		paths[string(lang)] = uniqueStrings(paths[string(lang)])
		if !seenLanguages[string(lang)] {
			languages = append(languages, string(lang))
			seenLanguages[string(lang)] = true
		}
	}
	config.Languages = languages
	config.Paths = paths
}

func profileRelativePathMap(root string, profiles []repoProfile) map[language][]string {
	paths := map[language][]string{}
	for _, profile := range profiles {
		paths[profile.Language] = relativePaths(root, profile.Paths)
	}
	return paths
}

func normalizedConfigPathMap(config *monorepoConfig) map[language][]string {
	paths := map[language][]string{}
	if config == nil {
		return paths
	}
	for rawLanguage, rawPaths := range config.Paths {
		lang := language(strings.ToLower(strings.TrimSpace(rawLanguage)))
		if !isSupportedLanguage(lang) {
			continue
		}
		for _, rawPath := range rawPaths {
			normalizedPath, ok := normalizeConfigRelativePath(rawPath)
			if !ok {
				continue
			}
			paths[lang] = append(paths[lang], normalizedPath)
		}
		paths[lang] = uniqueStrings(paths[lang])
	}
	return paths
}

func normalizeConfigRelativePath(rawPath string) (string, bool) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || filepath.IsAbs(trimmed) {
		return "", false
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", false
	}
	return cleaned, true
}

func discoveryConfigFromConfig(config *monorepoConfig) *discoveryConfig {
	if config == nil {
		return nil
	}
	if config.Discovery == nil {
		return nil
	}
	excludePaths := make([]string, 0, len(config.Discovery.ExcludePaths))
	for _, rawPath := range config.Discovery.ExcludePaths {
		normalizedPath, ok := normalizeConfigRelativePath(rawPath)
		if !ok || normalizedPath == "." {
			continue
		}
		excludePaths = append(excludePaths, normalizedPath)
	}
	excludePaths = uniqueStrings(excludePaths)
	includeSubmodules := config.Discovery.IncludeSubmodules
	if len(excludePaths) == 0 && !includeSubmodules {
		return nil
	}
	return &discoveryConfig{ExcludePaths: excludePaths, IncludeSubmodules: includeSubmodules}
}

func isDiscoveryExcluded(root string, currentPath string, discovery *discoveryConfig) bool {
	if discovery == nil || len(discovery.ExcludePaths) == 0 {
		return false
	}
	relativePath, err := filepath.Rel(root, currentPath)
	if err != nil {
		return false
	}
	relativePath = filepath.Clean(relativePath)
	for _, excludedPath := range discovery.ExcludePaths {
		if relativePath == excludedPath || strings.HasPrefix(relativePath, excludedPath+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// gitSubmodulePaths returns the repository-relative paths Git tracks as
// submodules, read from .gitmodules. A submodule is third-party code, so a
// language marker inside one says nothing about what the parent repository is
// written in -- a dotfiles repo that vendors dotbot is not a Python project.
//
// .gitmodules is the authoritative declaration and is present whether or not
// the worktree has been initialized, so this works for both states without
// shelling out to git.
func gitSubmodulePaths(root string) map[string]bool {
	paths := map[string]bool{}
	content, err := readProjectFile(filepath.Join(root, ".gitmodules"), 1024*1024)
	if err != nil {
		return paths
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		key, value, found := strings.Cut(trimmed, "=")
		if !found || strings.TrimSpace(strings.ToLower(key)) != "path" {
			continue
		}
		normalizedPath, ok := normalizeConfigRelativePath(parseGitConfigValue(value))
		if !ok || normalizedPath == "." {
			continue
		}
		paths[normalizedPath] = true
	}
	return paths
}

// parseGitConfigValue applies Git's config value rules to the right-hand side
// of a "key = value" line. Double quotes group a value, so a path may contain
// spaces or a "#" that would otherwise open a comment; a backslash escapes the
// next character; and an unquoted "#" or ";" begins a comment.
//
// Trailing whitespace is trimmed even when it was quoted. Git would preserve
// it, but a submodule path that ends in a space is not a real case, and getting
// comments and quoting right is what actually matters here.
func parseGitConfigValue(raw string) string {
	var builder strings.Builder
	inQuotes := false
	escaped := false

	for _, char := range strings.TrimSpace(raw) {
		if escaped {
			builder.WriteRune(char)
			escaped = false
			continue
		}
		switch {
		case char == '\\':
			escaped = true
		case char == '"':
			inQuotes = !inQuotes
		case !inQuotes && (char == '#' || char == ';'):
			return strings.TrimSpace(builder.String())
		default:
			builder.WriteRune(char)
		}
	}
	return strings.TrimSpace(builder.String())
}

// isSubmoduleWorktree reports whether dir is an initialized submodule checkout.
// Git writes a .git *file* there pointing into the parent's modules directory,
// where a standalone clone would have a .git directory. This catches a
// submodule that .gitmodules does not declare, such as one added but not yet
// committed.
func isSubmoduleWorktree(dir string) bool {
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil {
		return false
	}
	return info.Mode().IsRegular()
}

// isGitSubmodule reports whether currentPath is a submodule root.
func isGitSubmodule(root string, currentPath string, submodulePaths map[string]bool) bool {
	if currentPath == root {
		return false
	}
	relativePath, err := filepath.Rel(root, currentPath)
	if err != nil {
		return false
	}
	if submodulePaths[filepath.Clean(relativePath)] {
		return true
	}
	return isSubmoduleWorktree(currentPath)
}

func configuredLanguageSet(config *monorepoConfig) map[language]bool {
	languages := map[language]bool{}
	if config == nil {
		return languages
	}
	for _, rawLanguage := range config.Languages {
		lang := language(strings.ToLower(strings.TrimSpace(rawLanguage)))
		if isSupportedLanguage(lang) {
			languages[lang] = true
		}
	}
	for rawLanguage := range config.Paths {
		lang := language(strings.ToLower(strings.TrimSpace(rawLanguage)))
		if isSupportedLanguage(lang) {
			languages[lang] = true
		}
	}
	return languages
}

func orderedConfigPathLanguages(config *monorepoConfig) []language {
	if config == nil {
		return nil
	}
	paths := normalizedConfigPathMap(config)
	ordered := []language{}
	seen := map[language]bool{}
	for _, rawLanguage := range config.Languages {
		lang := language(strings.ToLower(strings.TrimSpace(rawLanguage)))
		if !isSupportedLanguage(lang) || len(paths[lang]) == 0 || seen[lang] {
			continue
		}
		ordered = append(ordered, lang)
		seen[lang] = true
	}
	remaining := []string{}
	for lang, values := range paths {
		if seen[lang] || len(values) == 0 {
			continue
		}
		remaining = append(remaining, string(lang))
	}
	sort.Strings(remaining)
	for _, rawLanguage := range remaining {
		ordered = append(ordered, language(rawLanguage))
	}
	return ordered
}

func stringSliceContains(values []string, needle string) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}

// brewCaskCollisionWarning returns the doctor warning lines for the hijacked
// Homebrew cask token, or nil when the collision does not apply. The core tap
// ships an unrelated app also called "ballast", so the bare token resolves
// there once that cask is tapped, and `brew upgrade --cask ballast` then
// targets the wrong package entirely. Inputs are injected so the message logic
// is testable off macOS.
func brewCaskCollisionWarning(
	isDarwin bool,
	brewInstalled func() bool,
	wrongCask func() (bool, error),
) []string {
	if !isDarwin || !brewInstalled() {
		return nil
	}
	wrong, err := wrongCask()
	if err != nil || !wrong {
		return nil
	}
	return []string{
		"Homebrew:",
		`- warning: the cask token "ballast" resolves to homebrew/cask, an unrelated audio-balance app.`,
		"- Upgrading by the bare token targets that package, not this CLI.",
		"- remediation: Run `ballast update`, or fully qualify the tap:",
		"    brew upgrade --cask everydaydevopsio/ballast/ballast",
	}
}

func printDoctorBrewCaskWarning() {
	lines := brewCaskCollisionWarning(runtime.GOOS == "darwin", detectBrewInstall, detectWrongBrewCask)
	if len(lines) == 0 {
		return
	}
	for _, line := range lines {
		fmt.Println(line)
	}
	fmt.Println()
}

func printDoctorLocalState(root string) {
	state := inspectBallastLocalState(root)
	fmt.Println("Local state:")
	switch {
	case state.RootStatus == localStateMissing:
		fmt.Println("- .ballast: missing")
	case state.RootStatus == localStateUnreadable || state.BinStatus == localStateUnreadable || state.ToolsStatus == localStateUnreadable:
		fmt.Println("- .ballast: unreadable")
	case state.BinStatus == localStatePresent && state.ToolsStatus == localStatePresent:
		fmt.Println("- .ballast: present")
	default:
		fmt.Println("- .ballast: incomplete")
	}
	printLocalStatePath(".ballast/bin", state.BinStatus)
	printLocalStatePath(".ballast/tools", state.ToolsStatus)
	if state.RootStatus == localStateMissing || state.BinStatus == localStateMissing || state.ToolsStatus == localStateMissing {
		fmt.Println("- remediation: Run `ballast doctor --fix` or `ballast install-cli` to recreate generated .ballast/ tool state.")
	}
	if state.RootStatus == localStateUnreadable || state.BinStatus == localStateUnreadable || state.ToolsStatus == localStateUnreadable {
		fmt.Println("- remediation: Check the .ballast/ filesystem path and permissions before reinstalling local tool state.")
	}
	fmt.Println()
}

func printLocalStatePath(path string, status string) {
	fmt.Printf("- %s: %s\n", path, status)
}

func inspectBallastLocalState(root string) ballastLocalState {
	return ballastLocalState{
		RootStatus:  localStatePathStatus(filepath.Join(root, ".ballast")),
		BinStatus:   localStatePathStatus(filepath.Join(root, ".ballast", "bin")),
		ToolsStatus: localStatePathStatus(filepath.Join(root, ".ballast", "tools")),
	}
}

func localStatePathStatus(path string) string {
	info, err := os.Stat(path)
	return localStateStatusFromStat(info, err)
}

func localStateStatusFromStat(info os.FileInfo, err error) string {
	if err == nil && info.IsDir() {
		return localStatePresent
	}
	if errors.Is(err, os.ErrNotExist) {
		return localStateMissing
	}
	return localStateUnreadable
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

func parseDoctorFix(args []string) (bool, bool, error) {
	fix := false
	patch := false
	for _, arg := range args {
		switch arg {
		case "--fix":
			fix = true
		case "--patch":
			patch = true
		default:
			return false, false, fmt.Errorf("unknown doctor option: %s", arg)
		}
	}
	if patch && !fix {
		return false, false, errors.New("--patch requires --fix")
	}
	return fix, patch, nil
}

func parseUpgradeOptions(args []string) (bool, bool, error) {
	patch := false
	force := false
	for _, arg := range args {
		switch arg {
		case "--patch":
			patch = true
		case "--force":
			force = true
		default:
			return false, false, fmt.Errorf("unknown upgrade option: %s", arg)
		}
	}
	return patch, force, nil
}

func parseInstallCLIVersion(args []string) (string, error) {
	version := ""
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case strings.HasPrefix(arg, "--version="):
			version = strings.TrimSpace(strings.TrimPrefix(arg, "--version="))
		case arg == "--version":
			if index+1 >= len(args) {
				return "", errors.New("missing value for --version")
			}
			version = strings.TrimSpace(args[index+1])
			index++
		default:
			return "", fmt.Errorf("unknown install-cli option: %s", arg)
		}
	}
	return version, nil
}

func normalizeInstallArgs(args []string, root string) ([]string, error) {
	if len(args) == 0 || args[0] != "install" {
		return args, nil
	}

	filtered := []string{args[0]}
	refreshConfig := false
	for index := 1; index < len(args); index++ {
		arg := args[index]
		if arg == "--refresh-config" {
			refreshConfig = true
			continue
		}
		filtered = append(filtered, arg)
	}

	if !refreshConfig {
		return filtered, nil
	}
	if !fileExists(filepath.Join(root, ".rulesrc.json")) {
		return nil, errors.New("--refresh-config requires an existing .rulesrc.json")
	}
	if len(findFlagValues(filtered, "--target", "-t")) == 0 && !hasFlag(filtered, "--yes", "-y") {
		filtered = append(filtered, "--yes")
	}
	return filtered, nil
}

func parseRemoveLanguageValues(args []string) []string {
	values := findFlagValues(args, "--remove-language", "")
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		token := strings.ToLower(strings.TrimSpace(value))
		if token == "" {
			continue
		}
		normalized = append(normalized, token)
	}
	return uniqueStrings(normalized)
}

func validateSelectedLanguages(values []string) error {
	if len(values) == 0 {
		return nil
	}
	allowed := map[string]struct{}{}
	for _, lang := range supportedLanguages {
		allowed[string(lang)] = struct{}{}
	}
	for _, value := range values {
		if _, ok := allowed[value]; !ok {
			return fmt.Errorf(
				"invalid --remove-language: %s (valid: %s)",
				value,
				strings.Join(languageNames(), ", "),
			)
		}
	}
	return nil
}

func filterProfilesByLanguage(profiles []repoProfile, removed []string) []repoProfile {
	if len(removed) == 0 {
		return profiles
	}
	removedSet := map[string]struct{}{}
	for _, lang := range removed {
		removedSet[lang] = struct{}{}
	}
	filtered := make([]repoProfile, 0, len(profiles))
	for _, profile := range profiles {
		if _, remove := removedSet[string(profile.Language)]; remove {
			continue
		}
		filtered = append(filtered, profile)
	}
	return filtered
}

func ensureLocalToolDirs(root string) error {
	if err := ensureGitignoreEntry(root, ".ballast/"); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not update .gitignore for .ballast/: %v\n", err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".ballast", "bin"), 0o755); err != nil {
		return fmt.Errorf("create local ballast bin dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".ballast", "tools"), 0o755); err != nil {
		return fmt.Errorf("create local ballast tools dir: %w", err)
	}
	return nil
}

func ensureGitignoreEntry(root string, entry string) error {
	normalized := strings.TrimSpace(entry)
	if normalized == "" {
		return nil
	}
	gitignorePath := filepath.Join(root, ".gitignore")
	if info, err := os.Lstat(gitignorePath); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf(".gitignore is not a regular file: %s", gitignorePath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !fileExists(gitignorePath) {
		return os.WriteFile(gitignorePath, []byte(normalized+"\n"), 0o644)
	}
	content, err := os.ReadFile(gitignorePath)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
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

func hasFlag(args []string, longFlag string, shortFlag string) bool {
	for _, arg := range args {
		if arg == longFlag || arg == shortFlag {
			return true
		}
	}
	return false
}

func runCommand(name string, args []string) error {
	cmd := exec.Command(name, args...)
	// Corepack chooses pnpm's version from the process working directory,
	// before pnpm can interpret --dir. Source installs may start in an
	// unrelated project, so select the source packageManager first.
	if name == "pnpm" && len(args) >= 2 && args[0] == "--dir" {
		cmd.Dir = args[1]
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

func runCommandOutput(name string, args []string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	return strings.TrimSpace(string(out)), err
}

// detectBrewInstall reports whether the running ballast binary was installed
// via Homebrew by checking that (a) brew is on PATH and (b) the resolved
// executable path lives under the Homebrew prefix.
func detectBrewInstall() bool {
	if _, err := execLookPathFunc("brew"); err != nil {
		return false
	}
	prefix, err := runCommandOutputFunc("brew", []string{"--prefix"})
	if err != nil || prefix == "" {
		return false
	}
	execPath, err := osExecutableFunc()
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(execPath); err == nil {
		execPath = resolved
	}
	prefix = filepath.Clean(prefix)
	execPath = filepath.Clean(execPath)
	return execPath == prefix || strings.HasPrefix(execPath, prefix+string(os.PathSeparator))
}

// detectWrongBrewCask checks whether the core Homebrew cask "ballast" (an
// unrelated audio-balance app) is installed instead of the tap cask.  It
// runs `brew info --cask ballast` and inspects both the installed status
// and the "From:" line; the core cask comes from homebrew/homebrew-cask
// while the correct one comes from everydaydevopsio/homebrew-ballast.
func detectWrongBrewCask() (bool, error) {
	out, err := runCommandOutputFunc("brew", []string{"info", "--cask", "ballast"})
	if err != nil {
		return false, err
	}
	lines := strings.Split(out, "\n")
	installed := false
	fromCore := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Not installed") {
			return false, nil
		}
		if strings.HasPrefix(trimmed, "Installed") {
			installed = true
		}
		if strings.HasPrefix(trimmed, "From:") {
			if strings.Contains(trimmed, "homebrew/homebrew-cask") || strings.Contains(trimmed, "Homebrew/homebrew-cask") {
				fromCore = true
			}
		}
	}
	return installed && fromCore, nil
}

// brewUpgradeArgs returns the brew subcommand arguments needed to upgrade
// the ballast CLI: formula on Linux, cask on macOS.  Both paths use the
// fully-qualified tap name so Homebrew never resolves to the unrelated
// core cask "ballast" (an audio-balance app).
func brewUpgradeArgs() []string {
	if runtime.GOOS == "darwin" {
		return []string{"upgrade", "--cask", "everydaydevopsio/ballast/ballast"}
	}
	return []string{"upgrade", "--formula", "everydaydevopsio/ballast/ballast"}
}

func resolveCommandVersion(binary string) (string, error) {
	output, err := exec.Command(binary, "--version").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("run --version: %w", err)
	}
	versionText := strings.TrimSpace(string(output))
	if versionText == "" {
		return "", errors.New("empty version output")
	}
	return versionText, nil
}

func resolveInstalledVersion(tool toolConfig) (string, error) {
	return resolveCommandVersion(tool.binary)
}

func resolveCommandVersionWithArgs(binary string, args []string, env map[string]string) (string, error) {
	cmd := exec.Command(binary, append(append([]string(nil), args...), "--version")...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), envPairs(env)...)
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("run --version: %w", err)
	}
	versionText := strings.TrimSpace(string(output))
	if versionText == "" {
		return "", errors.New("empty version output")
	}
	return versionText, nil
}

func collectDoctorBackends(root string) []doctorBackendStatus {
	languages := configuredDoctorBackendLanguages(root)
	statuses := make([]doctorBackendStatus, 0, len(languages))
	for _, lang := range languages {
		tool := toolsByLanguage[lang]
		resolved := resolveBackendCommand(lang, tool, nil, nil)
		statuses = append(statuses, detectDoctorBackendStatus(resolved, tool))
	}
	return statuses
}

func configuredDoctorBackendLanguages(root string) []language {
	config, err := loadDoctorConfig(root)
	if err != nil || config == nil || len(config.Languages) == 0 {
		return slices.Clone(installableBackendLanguages)
	}

	languages := make([]language, 0, len(config.Languages))
	seen := map[language]bool{}
	for _, configured := range config.Languages {
		lang := backendLanguageForConfiguredLanguage(language(strings.ToLower(strings.TrimSpace(configured))))
		if lang == "" || seen[lang] {
			continue
		}
		languages = append(languages, lang)
		seen[lang] = true
	}
	if len(languages) == 0 {
		return slices.Clone(installableBackendLanguages)
	}
	return languages
}

func backendLanguageForConfiguredLanguage(lang language) language {
	switch lang {
	case langTypeScript, langPython, langGo:
		return lang
	case langAnsible, langTerraform, langDart, langDocker:
		return langGo
	default:
		return ""
	}
}

func detectDoctorBackendStatus(resolved resolvedBackendCommand, tool toolConfig) doctorBackendStatus {
	location := resolvedCommandLocation(resolved)
	if resolved.UseLocal {
		version, err := resolveCommandVersionWithArgs(resolved.Binary, resolved.Args, resolved.Env)
		if err != nil {
			return doctorBackendStatus{Name: tool.binary, Version: "", Location: location, Found: true}
		}
		return doctorBackendStatus{Name: tool.binary, Version: version, Location: location, Found: true}
	}

	binaryPath, err := execLookPathFunc(resolved.Binary)
	if err != nil {
		return doctorBackendStatus{Name: tool.binary}
	}

	version, err := resolveCommandVersionWithArgs(resolved.Binary, resolved.Args, resolved.Env)
	if err != nil {
		return doctorBackendStatus{Name: tool.binary, Version: "", Location: binaryPath, Found: true}
	}
	return doctorBackendStatus{Name: tool.binary, Version: version, Location: binaryPath, Found: true}
}

func resolvedCommandLocation(resolved resolvedBackendCommand) string {
	switch resolved.Binary {
	case "node":
		if len(resolved.Args) > 0 {
			return resolved.Args[0]
		}
	case "python3":
		if pythonPath := strings.TrimSpace(resolved.Env["PYTHONPATH"]); pythonPath != "" {
			return pythonPath
		}
	}
	return resolved.Binary
}

func execTool(binary string, args []string, dir string, env map[string]string) (int, error) {
	cmd := exec.Command(binary, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if strings.TrimSpace(dir) != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), envPairs(env)...)
	}
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 1, fmt.Errorf("failed to run %s: %w", binary, err)
	}
	return 0, nil
}

func loadDoctorConfig(root string) (*monorepoConfig, error) {
	path := filepath.Join(root, ".rulesrc.json")
	data, err := readProjectFile(path, 1024*1024)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	config, err := decodeMonorepoConfig(data, path)
	if err != nil {
		return nil, err
	}
	config.PublishingProfiles = normalizePublishingProfiles(config.PublishingProfiles)
	return config, nil
}

func normalizePublishingProfiles(values []string) []string {
	seen := map[string]struct{}{}
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		profile := strings.ToLower(strings.TrimSpace(value))
		if alias, ok := publishingProfileAliases[profile]; ok {
			profile = alias
		}
		if !slices.Contains(supportedPublishingProfiles, profile) {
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

type resolvedBackendCommand struct {
	Binary   string
	Args     []string
	Env      map[string]string
	UseLocal bool
	// FromProjectLocal marks a backend resolved from the project's .ballast/
	// directory, which is version-pinned and can fall behind the wrapper. The
	// ballast source tree also sets UseLocal but must never be reinstalled.
	FromProjectLocal bool
}

func resolveBackendCommand(lang language, tool toolConfig, args []string, env map[string]string) resolvedBackendCommand {
	mergedEnv := cloneEnvMap(env)
	dispatchedArgs := backendArgs(lang, args)
	repoRoot := findBallastSourceRoot()
	if repoRoot == "" {
		projectRoot := findProjectRoot("")
		local := projectLocalBackendCommand(projectRoot, lang)
		if local.Binary != "" {
			local.Args = append(local.Args, dispatchedArgs...)
			local.Env = mergeResolvedEnv(mergedEnv, local.Env)
			local.UseLocal = true
			local.FromProjectLocal = true
			return local
		}
		return resolvedBackendCommand{
			Binary: tool.binary,
			Args:   append([]string(nil), dispatchedArgs...),
			Env:    mergedEnv,
		}
	}

	local := resolveLocalBackendCommand(repoRoot, lang)
	if local.Binary == "" {
		return resolvedBackendCommand{
			Binary: tool.binary,
			Args:   append([]string(nil), dispatchedArgs...),
			Env:    mergedEnv,
		}
	}

	projectRoot := findProjectRoot("")
	projectLocal := projectLocalBackendCommand(projectRoot, lang)
	if projectLocal.Binary != "" {
		projectLocal.Args = append(projectLocal.Args, dispatchedArgs...)
		projectLocal.Env = mergeResolvedEnv(mergedEnv, projectLocal.Env)
		projectLocal.UseLocal = true
		projectLocal.FromProjectLocal = true
		return projectLocal
	}

	if mergedEnv == nil {
		mergedEnv = map[string]string{}
	}
	mergedEnv["BALLAST_REPO_ROOT"] = repoRoot
	for key, value := range local.Env {
		mergedEnv[key] = value
	}

	return resolvedBackendCommand{
		Binary:   local.Binary,
		Args:     append(append([]string(nil), local.Args...), dispatchedArgs...),
		Env:      mergedEnv,
		UseLocal: true,
	}
}

func backendArgs(lang language, args []string) []string {
	dispatched := append([]string(nil), args...)
	if lang != langAnsible && lang != langTerraform && lang != langDart && lang != langDocker {
		return dispatched
	}
	languageName := string(lang)
	for i := 0; i < len(dispatched); i++ {
		arg := dispatched[i]
		if arg == "--language" || arg == "-l" {
			return dispatched
		}
		if strings.HasPrefix(arg, "--language=") {
			return dispatched
		}
	}
	if len(dispatched) > 0 && !strings.HasPrefix(dispatched[0], "-") {
		return append([]string{dispatched[0], "--language", languageName}, dispatched[1:]...)
	}
	return append([]string{"--language", languageName}, dispatched...)
}

func mergeResolvedEnv(base map[string]string, extra map[string]string) map[string]string {
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	merged := cloneEnvMap(base)
	if merged == nil {
		merged = map[string]string{}
	}
	for key, value := range extra {
		merged[key] = value
	}
	return merged
}

func mergeLanguageTools(config *monorepoConfig, languages []string) map[string][]string {
	merged := map[string][]string{}
	languageSet := map[string]struct{}{}
	for _, language := range languages {
		normalizedLanguage := strings.ToLower(strings.TrimSpace(language))
		if normalizedLanguage != "" {
			languageSet[normalizedLanguage] = struct{}{}
		}
	}
	if config != nil {
		for language, tools := range config.Tools {
			normalizedLanguage := strings.ToLower(strings.TrimSpace(language))
			normalizedTools := uniqueNonEmptyStrings(tools)
			if normalizedLanguage == "" || len(normalizedTools) == 0 {
				continue
			}
			if len(languageSet) > 0 {
				if _, ok := languageSet[normalizedLanguage]; !ok {
					continue
				}
			}
			merged[normalizedLanguage] = normalizedTools
		}
	}
	for _, language := range languages {
		normalizedLanguage := strings.ToLower(strings.TrimSpace(language))
		if normalizedLanguage == "" || len(merged[normalizedLanguage]) > 0 {
			continue
		}
		merged[normalizedLanguage] = slices.Clone(defaultLanguageTools[normalizedLanguage])
	}
	return merged
}

func uniqueNonEmptyStrings(values []string) []string {
	seen := map[string]struct{}{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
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

func resolveLocalBackendCommand(repoRoot string, lang language) resolvedBackendCommand {
	if siblingBinary, ok := siblingBackendBinary(lang); ok {
		return resolvedBackendCommand{
			Binary: siblingBinary,
		}
	}
	switch lang {
	case langTypeScript:
		cliPath := filepath.Join(repoRoot, "packages", "ballast-typescript", "dist", "cli.js")
		if fileExists(cliPath) {
			return resolvedBackendCommand{
				Binary: "node",
				Args:   []string{cliPath},
			}
		}
	case langPython:
		modulePath := filepath.Join(repoRoot, "packages", "ballast-python", "ballast", "__main__.py")
		if fileExists(modulePath) {
			return resolvedBackendCommand{
				Binary: "python3",
				Args:   []string{"-m", "ballast"},
				Env: map[string]string{
					"PYTHONPATH": filepath.Join(repoRoot, "packages", "ballast-python"),
				},
			}
		}
	case langGo:
		binaryPath := filepath.Join(repoRoot, "packages", "ballast-go", "ballast-go")
		if fileExists(binaryPath) {
			return resolvedBackendCommand{
				Binary: binaryPath,
			}
		}
	case langAnsible:
		binaryPath := filepath.Join(repoRoot, "packages", "ballast-go", "ballast-go")
		if fileExists(binaryPath) {
			return resolvedBackendCommand{
				Binary: binaryPath,
			}
		}
	case langTerraform, langDart, langDocker:
		binaryPath := filepath.Join(repoRoot, "packages", "ballast-go", "ballast-go")
		if fileExists(binaryPath) {
			return resolvedBackendCommand{
				Binary: binaryPath,
			}
		}
	}
	return resolvedBackendCommand{}
}

func projectLocalBackendCommand(projectRoot string, lang language) resolvedBackendCommand {
	switch lang {
	case langTypeScript:
		binary := filepath.Join(projectRoot, ".ballast", "tools", "typescript", "node_modules", ".bin", "ballast-typescript")
		if fileExists(binary) {
			return resolvedBackendCommand{Binary: binary}
		}
	case langPython:
		binary := filepath.Join(projectRoot, ".ballast", "bin", "ballast-python")
		if fileExists(binary) {
			return resolvedBackendCommand{Binary: binary}
		}
	case langGo:
		binary := filepath.Join(projectRoot, ".ballast", "bin", "ballast-go")
		if fileExists(binary) {
			return resolvedBackendCommand{Binary: binary}
		}
	case langAnsible:
		binary := filepath.Join(projectRoot, ".ballast", "bin", "ballast-go")
		if fileExists(binary) {
			return resolvedBackendCommand{Binary: binary}
		}
	case langTerraform, langDart, langDocker:
		binary := filepath.Join(projectRoot, ".ballast", "bin", "ballast-go")
		if fileExists(binary) {
			return resolvedBackendCommand{Binary: binary}
		}
	}
	return resolvedBackendCommand{}
}

func languageForBinary(binary string) (language, bool) {
	switch binary {
	case "ballast-typescript":
		return langTypeScript, true
	case "ballast-python":
		return langPython, true
	case "ballast-go":
		return langGo, true
	default:
		return "", false
	}
}

func siblingBackendBinary(lang language) (string, bool) {
	executable, err := osExecutableFunc()
	if err != nil {
		return "", false
	}
	dir := filepath.Dir(executable)
	var name string
	switch lang {
	case langTypeScript:
		name = "ballast-typescript"
	case langPython:
		name = "ballast-python"
	case langGo:
		name = "ballast-go"
	case langAnsible:
		name = "ballast-go"
	case langTerraform, langDart:
		name = "ballast-go"
	default:
		return "", false
	}
	path := filepath.Join(dir, name)
	if !fileExists(path) {
		return "", false
	}
	return path, true
}

func findBallastSourceRoot() string {
	if root := strings.TrimSpace(os.Getenv("BALLAST_REPO_ROOT")); root != "" {
		if abs, err := filepath.Abs(root); err == nil && isBallastSourceRoot(abs) {
			return abs
		}
	}
	executable, err := osExecutableFunc()
	if err != nil {
		return ""
	}
	current := filepath.Dir(executable)
	for {
		if isBallastSourceRoot(current) {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}

func isBallastSourceRoot(root string) bool {
	return fileExists(filepath.Join(root, "packages", "ballast-typescript", "package.json")) &&
		fileExists(filepath.Join(root, "packages", "ballast-python", "pyproject.toml")) &&
		fileExists(filepath.Join(root, "packages", "ballast-go", "go.mod"))
}

func cloneEnvMap(env map[string]string) map[string]string {
	if len(env) == 0 {
		return nil
	}
	cloned := make(map[string]string, len(env))
	for key, value := range env {
		cloned[key] = value
	}
	return cloned
}

func prepareRepositoryFactsEnv(root string) (map[string]string, func(), error) {
	section := discoverRepositoryFactsSection(root)
	payload := repositoryFactsPayload{
		Version:                1,
		RepositoryFactsSection: section,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, func() {}, fmt.Errorf("marshal repository facts payload: %w", err)
	}
	file, err := os.CreateTemp("", "ballast-repository-facts-*.json")
	if err != nil {
		return nil, func() {}, fmt.Errorf("create repository facts file: %w", err)
	}
	path := file.Name()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, func() {}, fmt.Errorf("write repository facts file: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return nil, func() {}, fmt.Errorf("close repository facts file: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = os.Remove(path)
		return nil, func() {}, fmt.Errorf("set repository facts file permissions: %w", err)
	}
	return map[string]string{"BALLAST_REPOSITORY_FACTS_FILE": path}, func() {
		_ = os.Remove(path)
	}, nil
}

func discoverRepositoryFactsSection(root string) []string {
	canonicalRepo := detectCanonicalRepo(root)
	defaultBranch := detectDefaultBranch(root)
	packageManager := detectPackageManager(root)
	versionFiles := detectVersionFiles(root)
	configFiles := detectConfigFiles(root)
	ciWorkflows, releaseWorkflows := detectWorkflows(root)
	preferredCommands := detectPreferredCommands(root)
	coverageThreshold := detectCoverageThreshold(root)
	generatedPaths := detectGeneratedPaths(root)

	withPlaceholder := func(value string, placeholder string) string {
		if strings.TrimSpace(value) == "" {
			return "<" + placeholder + ">"
		}
		return value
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
		fmt.Sprintf("- Canonical GitHub repo: `%s`", withPlaceholder(canonicalRepo, "OWNER/REPO")),
		fmt.Sprintf("- Default branch: `%s`", withPlaceholder(defaultBranch, "main")),
		fmt.Sprintf("- Primary package manager: `%s`", withPlaceholder(packageManager, "pnpm | npm | yarn | uv | go")),
		fmt.Sprintf("- Version-file locations agents should check first: `%s`", withPlaceholder(versionFiles, ".nvmrc, packageManager, pyproject.toml, go.mod, etc.")),
		fmt.Sprintf("- Canonical config files: `%s`", withPlaceholder(configFiles, "paths agents should read before falling back to discovery")),
		fmt.Sprintf("- Primary CI workflows: `%s`", withPlaceholder(ciWorkflows, "workflow filenames")),
		fmt.Sprintf("- Primary release/publish workflows: `%s`", withPlaceholder(releaseWorkflows, "workflow filenames")),
		"- Deployment owner and promotion target: `<team, GitOps repository, and environments, or none>`",
		fmt.Sprintf("- Preferred build/test/lint/format/coverage commands: `%s`", withPlaceholder(preferredCommands, "commands")),
		fmt.Sprintf("- Coverage threshold: `%s`", withPlaceholder(coverageThreshold, "value")),
		fmt.Sprintf("- Generated or protected paths agents should avoid editing directly: `%s`", withPlaceholder(generatedPaths, "paths")),
		"",
		"Update this section when those facts change. If live runtime state is required, discover it separately instead of treating it as a durable repo fact.",
	}
}

func detectCanonicalRepo(root string) string {
	output, err := runCommandOutputFunc("git", []string{"-C", root, "remote", "get-url", "origin"})
	if err != nil {
		return ""
	}
	url := strings.TrimSpace(output)
	url = strings.TrimSuffix(url, ".git")
	if strings.HasPrefix(url, "git@github.com:") {
		return strings.TrimPrefix(url, "git@github.com:")
	}
	if strings.HasPrefix(url, "https://github.com/") {
		return strings.TrimPrefix(url, "https://github.com/")
	}
	if strings.HasPrefix(url, "ssh://git@github.com/") {
		return strings.TrimPrefix(url, "ssh://git@github.com/")
	}
	return ""
}

func detectDefaultBranch(root string) string {
	output, err := runCommandOutputFunc("git", []string{"-C", root, "symbolic-ref", "refs/remotes/origin/HEAD"})
	if err != nil {
		return ""
	}
	trimmed := strings.TrimSpace(output)
	const prefix = "refs/remotes/origin/"
	if strings.HasPrefix(trimmed, prefix) {
		return strings.TrimPrefix(trimmed, prefix)
	}
	return trimmed
}

func detectPackageManager(root string) string {
	switch {
	case fileExists(filepath.Join(root, "pnpm-lock.yaml")):
		return "pnpm"
	case fileExists(filepath.Join(root, "yarn.lock")):
		return "yarn"
	case fileExists(filepath.Join(root, "package-lock.json")):
		return "npm"
	case fileExists(filepath.Join(root, "uv.lock")):
		return "uv"
	case fileExists(filepath.Join(root, "go.mod")):
		return "go"
	}
	metadata, ok := loadPackageJSONMetadata(root)
	if !ok {
		return ""
	}
	packageManager := strings.TrimSpace(metadata.PackageManager)
	if packageManager == "" {
		return ""
	}
	if index := strings.Index(packageManager, "@"); index > 0 {
		return strings.TrimSpace(packageManager[:index])
	}
	return packageManager
}

func detectVersionFiles(root string) string {
	candidates := []string{".nvmrc", "package.json", "pyproject.toml", "uv.lock", "go.mod", ".python-version"}
	found := []string{}
	for _, candidate := range candidates {
		if fileExists(filepath.Join(root, candidate)) {
			found = append(found, candidate)
		}
	}
	return strings.Join(found, ", ")
}

func detectConfigFiles(root string) string {
	candidates := []string{"eslint.config.mjs", ".eslintrc", ".prettierrc", "tsconfig.json", "pyproject.toml", "ruff.toml", "go.mod"}
	found := []string{}
	for _, candidate := range candidates {
		if fileExists(filepath.Join(root, candidate)) {
			found = append(found, candidate)
		}
	}
	return strings.Join(found, ", ")
}

func detectWorkflows(root string) (string, string) {
	workflowDir := filepath.Join(root, ".github", "workflows")
	entries, err := os.ReadDir(workflowDir)
	if err != nil {
		return "", ""
	}
	ci := []string{}
	release := []string{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := strings.ToLower(entry.Name())
		if strings.Contains(name, "ci") || strings.Contains(name, "test") || strings.Contains(name, "lint") || strings.Contains(name, "build") {
			ci = append(ci, entry.Name())
		}
		if strings.Contains(name, "release") || strings.Contains(name, "publish") {
			release = append(release, entry.Name())
		}
	}
	sort.Strings(ci)
	sort.Strings(release)
	return strings.Join(ci, ", "), strings.Join(release, ", ")
}

func detectPreferredCommands(root string) string {
	commands := []string{}
	targets := parseMakeTargets(root)
	for _, target := range []string{"test", "lint", "build"} {
		if containsString(targets, target) {
			commands = append(commands, "make "+target)
		}
	}
	if metadata, ok := loadPackageJSONMetadata(root); ok {
		for _, script := range []string{"test", "lint", "build", "format"} {
			if _, exists := metadata.Scripts[script]; exists {
				commands = append(commands, "package.json:"+script)
			}
		}
	}
	return strings.Join(uniqueStrings(commands), ", ")
}

func detectCoverageThreshold(root string) string {
	for _, candidate := range []string{
		filepath.Join(root, "vitest.config.ts"),
		filepath.Join(root, "vitest.config.js"),
		filepath.Join(root, "jest.config.ts"),
		filepath.Join(root, "jest.config.js"),
	} {
		content, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		if threshold := parseCoverageThreshold(string(content)); threshold != "" {
			return threshold
		}
	}
	return ""
}

func parseCoverageThreshold(content string) string {
	for _, pattern := range []string{
		`(?m)lines\s*:\s*([0-9]{1,3})`,
		`(?m)statements\s*:\s*([0-9]{1,3})`,
		`(?m)functions\s*:\s*([0-9]{1,3})`,
	} {
		match := regexp.MustCompile(pattern).FindStringSubmatch(content)
		if len(match) == 2 {
			return match[1] + "%"
		}
	}
	return ""
}

func parseMakeTargets(root string) []string {
	content, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		return nil
	}
	targets := []string{}
	for _, line := range strings.Split(string(content), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ".") || strings.Contains(trimmed, "=") {
			continue
		}
		index := strings.Index(trimmed, ":")
		if index <= 0 {
			continue
		}
		name := strings.TrimSpace(trimmed[:index])
		if name == "" || strings.Contains(name, " ") {
			continue
		}
		targets = append(targets, name)
	}
	return uniqueStrings(targets)
}

func containsString(values []string, value string) bool {
	for _, current := range values {
		if current == value {
			return true
		}
	}
	return false
}

func detectGeneratedPaths(root string) string {
	candidates := []string{"dist/", "build/", "coverage/", "generated/", ".ballast/"}
	found := []string{}
	for _, candidate := range candidates {
		if fileExists(filepath.Join(root, strings.TrimSuffix(candidate, "/"))) {
			found = append(found, candidate)
		}
	}
	return strings.Join(found, ", ")
}

type packageJSONMetadata struct {
	Type                 string         `json:"type"`
	Scripts              map[string]any `json:"scripts"`
	PackageManager       string         `json:"packageManager"`
	Dependencies         map[string]any `json:"dependencies"`
	DevDependencies      map[string]any `json:"devDependencies"`
	PeerDependencies     map[string]any `json:"peerDependencies"`
	OptionalDependencies map[string]any `json:"optionalDependencies"`
	Main                 string         `json:"main"`
	Module               string         `json:"module"`
	Browser              any            `json:"browser"`
	Bin                  any            `json:"bin"`
	Exports              any            `json:"exports"`
}

func loadPackageJSONMetadata(root string) (packageJSONMetadata, bool) {
	packageJSONPath := filepath.Join(root, "package.json")
	if !fileExists(packageJSONPath) {
		return packageJSONMetadata{}, false
	}
	content, err := os.ReadFile(packageJSONPath)
	if err != nil {
		return packageJSONMetadata{}, false
	}
	var metadata packageJSONMetadata
	if err := json.Unmarshal(content, &metadata); err != nil {
		return packageJSONMetadata{}, false
	}
	return metadata, true
}

func javascriptComponentWarning(root string) string {
	if fileExists(filepath.Join(root, "tsconfig.json")) {
		return ""
	}

	packageJSONPath := filepath.Join(root, "package.json")
	if !fileExists(packageJSONPath) {
		return ""
	}

	content, err := os.ReadFile(packageJSONPath)
	if err != nil {
		return ""
	}

	var metadata packageJSONMetadata
	if err := json.Unmarshal(content, &metadata); err != nil {
		return ""
	}

	if !looksLikeJavaScriptComponent(metadata) {
		return ""
	}

	return "detected a JavaScript package.json-based component or app without tsconfig.json; convert it to TypeScript or add tsconfig.json so Ballast can track it as a TypeScript profile."
}

func looksLikeJavaScriptComponent(metadata packageJSONMetadata) bool {
	if metadata.Type == "module" || metadata.Type == "commonjs" {
		return true
	}
	if len(metadata.Scripts) > 0 {
		return true
	}
	if len(metadata.Dependencies) > 0 ||
		len(metadata.DevDependencies) > 0 ||
		len(metadata.PeerDependencies) > 0 ||
		len(metadata.OptionalDependencies) > 0 {
		return true
	}
	if strings.TrimSpace(metadata.Main) != "" || strings.TrimSpace(metadata.Module) != "" {
		return true
	}
	if metadata.Browser != nil || metadata.Bin != nil || metadata.Exports != nil {
		return true
	}
	return false
}

func profilesIncludeLanguage(profiles []repoProfile, target language) bool {
	for _, profile := range profiles {
		if profile.Language == target {
			return true
		}
	}
	return false
}

func resolveMonorepoPlan(root string, args []string) (*monorepoPlan, error) {
	if len(args) == 0 || args[0] != "install" {
		return nil, nil
	}

	taskSystemOption := requiredInstallOption{
		FieldName:    "taskSystem",
		FlagName:     "--task-system",
		PromptLabel:  "Task system for tasks",
		Allowed:      supportedTaskSystems,
		DefaultValue: "github",
	}
	deploymentModelOption := requiredInstallOption{
		FieldName:    "deploymentModel",
		FlagName:     "--deployment-model",
		PromptLabel:  "App deployment model for publishing (use none for CLI/library/SDK-only projects)",
		Allowed:      supportedDeploymentModels,
		DefaultValue: "none",
	}

	requestedTaskSystem, err := parseRequiredInstallOptionFlag(args, taskSystemOption)
	if err != nil {
		return nil, err
	}
	requestedDeploymentModel, err := parseRequiredInstallOptionFlag(args, deploymentModelOption)
	if err != nil {
		return nil, err
	}
	// Parsed directly rather than through requiredInstallOption: the value
	// space is open-ended ("skill:<name>"), so it cannot be prompted from a
	// fixed allowed list.
	requestedCodeReviewer, err := parseCodeReviewerFlag(args)
	if err != nil {
		return nil, err
	}
	promptReader := bufio.NewReader(os.Stdin)

	config, err := loadMonorepoConfig(root)
	if err != nil {
		return nil, err
	}

	detectedProfiles, err := detectRepoProfilesWithConfig(root, config)
	if err != nil {
		return nil, err
	}

	profiles := detectedProfiles
	if config != nil && len(config.Languages) > 0 {
		configProfiles, err := profilesFromConfig(root, *config)
		if err != nil {
			return nil, err
		}
		if len(detectedProfiles) == 0 || profilesMatchRepo(detectedProfiles, configProfiles) {
			profiles = configProfiles
		}
	}
	removeLanguages := parseRemoveLanguageValues(args)
	if err := validateSelectedLanguages(removeLanguages); err != nil {
		return nil, err
	}
	profiles = filterProfilesByLanguage(profiles, removeLanguages)

	if len(profiles) < 2 {
		allowLanguageRemovalPlan := len(removeLanguages) > 0 && config != nil && len(config.Languages) > 0
		if !allowLanguageRemovalPlan {
			return nil, nil
		}
	}
	if warning := javascriptComponentWarning(root); warning != "" && !profilesIncludeLanguage(profiles, langTypeScript) {
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}

	installTargets := findFlagValues(args, "--target", "-t")
	removeTargets := findFlagValues(args, "--remove-target", "")
	if err := validateSelectedTargets(removeTargets); err != nil {
		return nil, err
	}
	installAgents, installAll, installSkills, installAllSkills := parseInstallSelection(args)
	explicitAgentSelection := len(installAgents) > 0 || installAll
	explicitSkillSelection := len(installSkills) > 0 || installAllSkills
	existingTargets := []string{}
	if config != nil {
		existingTargets = slices.Clone(config.Targets)
	}
	if err := validateSelectedTargets(installTargets); err != nil {
		return nil, err
	}
	requestedTargets := installTargets
	if len(requestedTargets) == 0 && config != nil {
		requestedTargets = slices.Clone(config.Targets)
	}
	requestedTargets = subtractStrings(requestedTargets, removeTargets)
	if err := validateSelectedTargets(requestedTargets); err != nil {
		return nil, err
	}
	savedTargets := subtractStrings(uniqueStrings(append(slices.Clone(existingTargets), installTargets...)), removeTargets)
	if err := validateSelectedTargets(savedTargets); err != nil {
		return nil, err
	}
	if !explicitAgentSelection && config != nil {
		installAgents = slices.Clone(config.Agents)
		if !explicitSkillSelection {
			installSkills = slices.Clone(config.Skills)
		}
	}
	cleanupOnly := len(removeTargets) > 0 && len(requestedTargets) == 0 && !explicitAgentSelection && !explicitSkillSelection
	languageCleanupOnly := len(removeLanguages) > 0 && len(installTargets) == 0 && len(removeTargets) == 0 && !explicitAgentSelection && !explicitSkillSelection
	if !cleanupOnly && !languageCleanupOnly && (len(requestedTargets) == 0 || ((len(installAgents) == 0 && !installAll) && (len(installSkills) == 0 && !installAllSkills))) {
		return nil, errors.New("monorepo install requires --target and at least one of --agent/--all or --skill/--all-skills, or a root .rulesrc.json with target, agents/skills, languages, and paths")
	}

	selectedAgents := installAgents
	if installAll {
		selectedAgents = append(commonAgentIDs(), languageAgentIDs()...)
	}
	selectedSkills := installSkills
	if installAllSkills {
		selectedSkills = supportedSkillIDs()
	}
	// Default-install skills ride along with any real install so every managed
	// repository can audit its own Ballast state. Cleanup-only invocations are
	// exempt: they exist to remove managed files, not to add them.
	if !cleanupOnly && !languageCleanupOnly {
		selectedSkills = uniqueStrings(append(slices.Clone(selectedSkills), defaultSkillIDs()...))
	}
	if err := validateSelectedAgents(selectedAgents); err != nil {
		return nil, err
	}
	for _, agent := range selectedAgents {
		if w := deprecationWarningForAgent(agent); w != "" {
			fmt.Fprintln(os.Stderr, "warning:", w)
		}
	}
	for _, skill := range selectedSkills {
		if w := deprecationWarningForSkill(skill); w != "" {
			fmt.Fprintln(os.Stderr, "warning:", w)
		}
	}

	// Compute agents and skills to persist: merge explicit selection with existing
	// config so that installing only agents never drops saved skills and vice versa.
	persistAgents := selectedAgents
	if !installAll && config != nil {
		persistAgents = uniqueStrings(append(slices.Clone(config.Agents), selectedAgents...))
	}
	persistSkills := selectedSkills
	if !installAllSkills && config != nil {
		persistSkills = uniqueStrings(append(slices.Clone(config.Skills), selectedSkills...))
	}

	// Validate merged agents and skills before saving to prevent re-persisting
	// typos or unsupported entries from the existing config.
	if err := validateSelectedAgents(persistAgents); err != nil {
		return nil, err
	}
	if err := validateSelectedSkills(persistSkills); err != nil {
		return nil, err
	}

	savedTaskSystem, err := resolveRequiredInstallOption(requiredInstallOptionResolution{
		Option:         taskSystemOption,
		Requested:      requestedTaskSystem,
		Saved:          configValue(config, taskSystemOption.FieldName),
		Selected:       slices.Contains(persistAgents, "tasks"),
		NonInteractive: !isInteractiveInstall(args),
		Reader:         promptReader,
	})
	if err != nil {
		return nil, err
	}
	savedDeploymentModel, err := resolveRequiredInstallOption(requiredInstallOptionResolution{
		Option:         deploymentModelOption,
		Requested:      requestedDeploymentModel,
		Saved:          configValue(config, deploymentModelOption.FieldName),
		Selected:       slices.Contains(persistAgents, "publishing"),
		NonInteractive: !isInteractiveInstall(args),
		Reader:         promptReader,
	})
	if err != nil {
		return nil, err
	}
	savedCodeReviewer := requestedCodeReviewer
	if savedCodeReviewer == "" && config != nil {
		savedCodeReviewer = strings.ToLower(strings.TrimSpace(config.CodeReviewer))
	}
	if savedCodeReviewer != "" && !validCodeReviewer(savedCodeReviewer) {
		savedCodeReviewer = ""
	}

	configToSave := monorepoConfig{
		Targets:         savedTargets,
		Agents:          persistAgents,
		Skills:          persistSkills,
		BallastVersion:  normalizeVersion(resolveRecordedVersion(root)),
		Languages:       make([]string, 0, len(profiles)),
		Paths:           map[string][]string{},
		Tools:           mergeLanguageTools(config, nil),
		Discovery:       discoveryConfigFromConfig(config),
		TaskSystem:      savedTaskSystem,
		DeploymentModel: savedDeploymentModel,
		CodeReviewer:    savedCodeReviewer,
	}
	if config != nil {
		// The hook runner is a deliberate choice; rebuilding the config without
		// it would silently migrate a prek repository back to pre-commit.
		configToSave.HookRunner = normalizeHookRunner(config.HookRunner)
		configToSave.RuleProfile = normalizeWrapperRuleProfile(config.RuleProfile)
		// publishingProfiles scopes which publishing rules reach the
		// always-loaded rule set. Rebuilding the config without it silently
		// erases the setting and re-emits every publishing variant.
		configToSave.PublishingProfiles = normalizePublishingProfiles(config.PublishingProfiles)
	}
	for _, profile := range profiles {
		configToSave.Languages = append(configToSave.Languages, string(profile.Language))
		configToSave.Paths[string(profile.Language)] = relativePaths(root, profile.Paths)
	}
	if languageCleanupOnly && config != nil {
		// Removal must not adopt newly detected profiles or discard saved paths
		// that detection cannot currently recognize.
		configToSave.Languages = nil
		for _, savedLanguage := range config.Languages {
			if !slices.Contains(removeLanguages, strings.ToLower(strings.TrimSpace(savedLanguage))) {
				configToSave.Languages = append(configToSave.Languages, savedLanguage)
			}
		}
		configToSave.Paths = maps.Clone(config.Paths)
		for savedLanguage := range configToSave.Paths {
			if slices.Contains(removeLanguages, strings.ToLower(strings.TrimSpace(savedLanguage))) {
				delete(configToSave.Paths, savedLanguage)
			}
		}
	}
	configToSave.Tools = mergeLanguageTools(config, configToSave.Languages)
	if languageCleanupOnly && len(configToSave.Languages) == 0 {
		configToSave.Tools = map[string][]string{}
	}
	for _, removedLanguage := range removeLanguages {
		delete(configToSave.Tools, removedLanguage)
	}
	// Every Ballast-managed repository gets the SDLC tool guidance. Persist it
	// here so the common pass installs it and stale-rule cleanup keeps it; the
	// backends add it the same way for single-language installs. Removal-only
	// runs invoke no backend, so adding it there would advertise a rule that
	// was never written; the next install adds it.
	if !cleanupOnly && !languageCleanupOnly && len(configToSave.Agents) > 0 && !slices.Contains(configToSave.Agents, "sdlc-tools") {
		configToSave.Agents = append(configToSave.Agents, "sdlc-tools")
	}
	commonSelection := filterAgents(configToSave.Agents, commonAgentIDs())
	languageSelection := filterAgents(configToSave.Agents, languageAgentIDs())
	if normalizeWrapperRuleProfile(configToSave.RuleProfile) == "minimal" {
		// Minimal profile: only the compiled core rule is emitted; the
		// configured agent set stays in .rulesrc.json.
		commonSelection = []string{"core"}
		languageSelection = nil
	}
	if cleanupOnly || languageCleanupOnly {
		return &monorepoPlan{
			Invocations: nil,
			Config:      configToSave,
			Targets:     requestedTargets,
			Common:      commonSelection,
			Language:    languageSelection,
			Removed:     removeTargets,
			Previous:    config,
		}, nil
	}
	if len(profiles) == 0 {
		return nil, errors.New("no languages remain after --remove-language; run with only --remove-language to clean up and persist config, or select a language with --language for single-language installs")
	}

	baseArgs := withTargetSelection(stripMonorepoFlags(args), requestedTargets)
	plan := make([]backendInvocation, 0, len(profiles)+1)
	commonArgs := withSkillSelection(withAgentSelection(baseArgs, commonSelection), selectedSkills)
	if savedTaskSystem != "" && slices.Contains(configToSave.Agents, "tasks") {
		commonArgs = append(commonArgs, "--task-system", savedTaskSystem)
	}
	if savedDeploymentModel != "" && slices.Contains(configToSave.Agents, "publishing") {
		commonArgs = append(commonArgs, "--deployment-model", savedDeploymentModel)
	}
	if savedCodeReviewer != "" {
		commonArgs = append(commonArgs, "--code-reviewer", savedCodeReviewer)
	}
	if len(commonSelection) > 0 || len(selectedSkills) > 0 {
		commonLanguage := profiles[0].Language
		if hasLanguage(profiles, langTypeScript) {
			commonLanguage = langTypeScript
		}
		tool := toolsByLanguage[commonLanguage]
		env := monorepoInvocationEnv("common")
		if savedTaskSystem != "" && slices.Contains(commonSelection, "tasks") && savedTaskSystem != configValue(config, taskSystemOption.FieldName) {
			env["BALLAST_REFRESH_TASK_RULES"] = "1"
		}
		plan = append(plan, backendInvocation{
			Language: commonLanguage,
			Binary:   tool.binary,
			Dir:      root,
			Env:      env,
			Args:     commonArgs,
		})
	}
	for _, profile := range profiles {
		if len(languageSelection) == 0 {
			continue
		}
		tool := toolsByLanguage[profile.Language]
		plan = append(plan, backendInvocation{
			Language: profile.Language,
			Binary:   tool.binary,
			Dir:      root,
			Env:      monorepoInvocationEnv(string(profile.Language)),
			Args:     withSkillSelection(withAgentSelection(baseArgs, languageSelection), nil),
		})
	}

	if len(plan) == 0 {
		return nil, fmt.Errorf(
			"no supported agents selected for monorepo install; supported agents: %s",
			strings.Join(supportedAgentIDs(), ", "),
		)
	}

	return &monorepoPlan{
		Invocations: plan,
		Config:      configToSave,
		Targets:     requestedTargets,
		Common:      commonSelection,
		Language:    languageSelection,
		Removed:     removeTargets,
		Previous:    config,
	}, nil
}

func loadMonorepoConfig(root string) (*monorepoConfig, error) {
	path := filepath.Join(root, ".rulesrc.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	config, err := decodeMonorepoConfig(data, path)
	if err != nil {
		return nil, err
	}
	if len(config.Languages) == 0 || len(config.Paths) == 0 {
		return nil, nil
	}
	return config, nil
}

func cleanupSingleLanguageManagedSelections(root string, selectedLanguage language) error {
	config, err := loadDoctorConfig(root)
	if err != nil {
		return err
	}
	if config == nil {
		return nil
	}
	if len(config.Targets) == 0 {
		return nil
	}
	if len(config.Languages) == 0 && selectedLanguage != "" {
		config.Languages = []string{string(selectedLanguage)}
	}
	for _, target := range config.Targets {
		// Single-language repositories are forwarded straight to their backend,
		// which writes rules flat under the rules root. Accept both layouts so a
		// refresh never deletes the rules the same command just installed.
		if err := removeStaleManagedFilesForLayout(root, target, nil, config, ruleLayoutEither); err != nil {
			return err
		}
	}
	return nil
}

// readTaskSystem reads only the taskSystem field from .rulesrc.json.
// It does not validate Languages/Paths so it works on configs written by a
// single-language backend invocation during a fresh monorepo install.
func readTaskSystem(root string) string {
	data, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		return ""
	}
	var raw struct {
		TaskSystem json.RawMessage `json:"taskSystem"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return ""
	}
	return tolerantString(raw.TaskSystem)
}

// parseCodeReviewerFlag reads --code-reviewer in both "--flag value" and
// "--flag=value" forms and rejects an unusable value up front, so the backend
// is never handed something it will refuse.
func parseCodeReviewerFlag(args []string) (string, error) {
	value := ""
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--code-reviewer":
			if i+1 >= len(args) {
				return "", errors.New("--code-reviewer requires a value")
			}
			value = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--code-reviewer="):
			value = strings.TrimPrefix(args[i], "--code-reviewer=")
		default:
			continue
		}
	}
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" {
		return "", nil
	}
	if !validCodeReviewer(normalized) {
		return "", fmt.Errorf("invalid --code-reviewer value %q: choose one of %s, or skill:<skill-name>",
			value, strings.Join(supportedCodeReviewers, ", "))
	}
	return normalized, nil
}

// validCodeReviewer accepts a built-in reviewer or a "skill:<name>" reference.
// A skill reference names something the user owns, so it is validated by shape
// rather than against the registry.
func validCodeReviewer(value string) bool {
	normalized := strings.ToLower(strings.TrimSpace(value))
	return slices.Contains(supportedCodeReviewers, normalized) ||
		customCodeReviewerPattern.MatchString(normalized)
}

// readCodeReviewer reads only the codeReviewer field from .rulesrc.json.
func readCodeReviewer(root string) string {
	data, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		return ""
	}
	var raw struct {
		CodeReviewer json.RawMessage `json:"codeReviewer"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return ""
	}
	value := strings.ToLower(strings.TrimSpace(tolerantString(raw.CodeReviewer)))
	if !validCodeReviewer(value) {
		return ""
	}
	return value
}

// readDeploymentModel reads only the deploymentModel field from .rulesrc.json.
// It does not validate Languages/Paths so it works on configs written by a
// single-language backend invocation during a fresh monorepo install.
func readDeploymentModel(root string) string {
	data, err := os.ReadFile(filepath.Join(root, ".rulesrc.json"))
	if err != nil {
		return ""
	}
	var raw struct {
		DeploymentModel json.RawMessage `json:"deploymentModel"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return ""
	}
	value := strings.ToLower(strings.TrimSpace(tolerantString(raw.DeploymentModel)))
	if !slices.Contains(supportedDeploymentModels, value) {
		return ""
	}
	return value
}

func saveMonorepoConfig(root string, config monorepoConfig) error {
	bytes, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal monorepo config: %w", err)
	}
	return os.WriteFile(filepath.Join(root, ".rulesrc.json"), append(bytes, '\n'), 0o644)
}

func profilesFromConfig(root string, config monorepoConfig) ([]repoProfile, error) {
	profiles := make([]repoProfile, 0, len(config.Languages))
	for _, rawLanguage := range config.Languages {
		lang := language(strings.ToLower(strings.TrimSpace(rawLanguage)))
		if !isSupportedLanguage(lang) {
			continue
		}
		rawPaths := config.Paths[string(lang)]
		paths := make([]string, 0, len(rawPaths))
		for _, rawPath := range rawPaths {
			if strings.TrimSpace(rawPath) == "" {
				continue
			}
			safePath, err := resolveScopedPath(root, rawPath)
			if err != nil {
				return nil, fmt.Errorf("invalid %s path %q in .rulesrc.json: %w", lang, rawPath, err)
			}
			paths = append(paths, safePath)
		}
		if len(paths) == 0 {
			continue
		}
		profiles = append(profiles, repoProfile{Language: lang, Paths: uniqueStrings(paths)})
	}
	return profiles, nil
}

func profilesMatchRepo(detected []repoProfile, configured []repoProfile) bool {
	if len(detected) != len(configured) {
		return false
	}

	detectedByLanguage := make(map[language][]string, len(detected))
	for _, profile := range detected {
		detectedByLanguage[profile.Language] = profile.Paths
	}

	configuredByLanguage := make(map[language][]string, len(configured))
	for _, profile := range configured {
		configuredByLanguage[profile.Language] = profile.Paths
	}

	if len(detectedByLanguage) != len(configuredByLanguage) {
		return false
	}

	for lang, detectedPaths := range detectedByLanguage {
		configuredPaths, ok := configuredByLanguage[lang]
		if !ok || !sameStringSet(detectedPaths, configuredPaths) {
			return false
		}
	}

	return true
}

func sameStringSet(left []string, right []string) bool {
	if len(left) != len(right) {
		return false
	}

	counts := make(map[string]int, len(left))
	for _, value := range left {
		counts[value]++
	}

	for _, value := range right {
		count := counts[value]
		if count == 0 {
			return false
		}
		if count == 1 {
			delete(counts, value)
			continue
		}
		counts[value] = count - 1
	}

	return len(counts) == 0
}

func detectRepoProfiles(root string) ([]repoProfile, error) {
	return detectRepoProfilesWithConfig(root, nil)
}

func detectRepoProfilesWithConfig(root string, config *monorepoConfig) ([]repoProfile, error) {
	profiles, _, err := detectRepoProfilesReportingSkips(root, config)
	return profiles, err
}

func detectRepoProfilesWithConfigContext(ctx context.Context, root string, config *monorepoConfig, maxEntries int) ([]repoProfile, error) {
	profiles, _, err := detectRepoProfilesReportingSkipsContext(ctx, root, config, maxEntries)
	return profiles, err
}

// detectRepoProfilesReportingSkips also returns the Git submodules the scan
// passed over, which doctor surfaces so an ignored marker is explainable.
func detectRepoProfilesReportingSkips(root string, config *monorepoConfig) ([]repoProfile, []string, error) {
	return detectRepoProfilesReportingSkipsContext(context.Background(), root, config, 0)
}

func detectRepoProfilesReportingSkipsContext(ctx context.Context, root string, config *monorepoConfig, maxEntries int) ([]repoProfile, []string, error) {
	pathsByLanguage := map[language][]string{
		langTypeScript: {},
		langPython:     {},
		langGo:         {},
		langAnsible:    {},
		langTerraform:  {},
		langDart:       {},
		langDocker:     {},
	}
	discovery := discoveryConfigFromConfig(config)
	includeSubmodules := discovery != nil && discovery.IncludeSubmodules
	submodulePaths := gitSubmodulePaths(root)
	skippedSubmodules := []string{}

	visited := 0
	if err := walkDirFunc(root, func(path string, d fs.DirEntry, err error) error {
		if cancelErr := ctx.Err(); cancelErr != nil {
			return cancelErr
		}
		visited++
		if maxEntries > 0 && visited > maxEntries {
			return fmt.Errorf("repository scan exceeds %d entries; inspect a narrower project root", maxEntries)
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			if path != root && isDiscoveryExcluded(root, path, discovery) {
				return filepath.SkipDir
			}
			if !includeSubmodules && isGitSubmodule(root, path, submodulePaths) {
				if relativePath, relErr := filepath.Rel(root, path); relErr == nil {
					skippedSubmodules = append(skippedSubmodules, filepath.Clean(relativePath))
				}
				return filepath.SkipDir
			}
			if name == ".git" || name == "node_modules" || name == ".venv" || name == "dist" || name == "build" || name == "vendor" || name == ".terraform" || name == ".terragrunt-cache" {
				return filepath.SkipDir
			}
			return nil
		}

		dir := filepath.Dir(path)
		name := d.Name()
		switch name {
		case "tsconfig.json":
			pathsByLanguage[langTypeScript] = append(pathsByLanguage[langTypeScript], dir)
		case "pyproject.toml", "requirements.txt":
			pathsByLanguage[langPython] = append(pathsByLanguage[langPython], dir)
		case "go.mod":
			pathsByLanguage[langGo] = append(pathsByLanguage[langGo], dir)
		case "ansible.cfg", "site.yml", "playbook.yml", "requirements.yml", "requirements.yaml":
			pathsByLanguage[langAnsible] = append(pathsByLanguage[langAnsible], dir)
		case ".terraform-version", "main.tf", "providers.tf", "versions.tf", "terraform.tf":
			pathsByLanguage[langTerraform] = append(pathsByLanguage[langTerraform], dir)
		case "pubspec.yaml", "analysis_options.yaml", ".metadata":
			if isFlutterDartProfileDir(dir) {
				pathsByLanguage[langDart] = append(pathsByLanguage[langDart], dir)
			}
		case "compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml":
			pathsByLanguage[langDocker] = append(pathsByLanguage[langDocker], dir)
		default:
			if isDockerfileMarkerName(name) {
				pathsByLanguage[langDocker] = append(pathsByLanguage[langDocker], dir)
			}
		}
		return nil
	}); err != nil {
		return nil, nil, fmt.Errorf("scan repo for language profiles: %w", err)
	}

	profiles := make([]repoProfile, 0, len(pathsByLanguage))
	for _, lang := range supportedLanguages {
		paths := uniqueStrings(pathsByLanguage[lang])
		if len(paths) == 0 {
			continue
		}
		profiles = append(profiles, repoProfile{Language: lang, Paths: paths})
	}
	return profiles, uniqueStrings(skippedSubmodules), nil
}

// skippedSubmoduleReport explains why a marker was ignored, so a repository
// that matches no profile says which third-party checkouts were passed over
// rather than leaving the user to guess. Reporting only -- detection never
// writes or refreshes project files.
func skippedSubmoduleReport(skippedSubmodules []string) []string {
	if len(skippedSubmodules) == 0 {
		return nil
	}
	lines := make([]string, 0, len(skippedSubmodules)+1)
	for _, submodulePath := range skippedSubmodules {
		lines = append(lines, fmt.Sprintf("- ignored Git submodule during language detection: %s", submodulePath))
	}
	lines = append(lines, "- to scan submodules as well, set discovery.includeSubmodules to true in .rulesrc.json")
	return lines
}

func isFlutterDartProfileDir(dir string) bool {
	pubspec := filepath.Join(dir, "pubspec.yaml")
	if !fileExists(pubspec) {
		return false
	}
	content, err := readProjectFile(pubspec, 1024*1024)
	if err != nil {
		return false
	}
	text := string(content)
	return strings.Contains(text, "flutter:") ||
		strings.Contains(text, "sdk: flutter") ||
		fileExists(filepath.Join(dir, ".metadata")) ||
		fileExists(filepath.Join(dir, "analysis_options.yaml"))
}

func parseInstallSelection(args []string) ([]string, bool, []string, bool) {
	agents := []string{}
	skills := []string{}
	allAgents := false
	allSkills := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--all" {
			allAgents = true
			continue
		}
		if arg == "--all-skills" {
			allSkills = true
			continue
		}
		if strings.HasPrefix(arg, "--agent=") {
			agents = append(agents, splitAgentValues(strings.TrimPrefix(arg, "--agent="))...)
			continue
		}
		if strings.HasPrefix(arg, "--skill=") {
			skills = append(skills, splitAgentValues(strings.TrimPrefix(arg, "--skill="))...)
			continue
		}
		if arg == "--agent" || arg == "-a" {
			if i+1 >= len(args) {
				continue
			}
			agents = append(agents, splitAgentValues(args[i+1])...)
			i++
			continue
		}
		if arg == "--skill" || arg == "-s" {
			if i+1 >= len(args) {
				continue
			}
			skills = append(skills, splitAgentValues(args[i+1])...)
			i++
		}
	}
	return uniqueStrings(agents), allAgents, uniqueStrings(skills), allSkills
}

func splitAgentValues(raw string) []string {
	parts := strings.Split(raw, ",")
	agents := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		agents = append(agents, trimmed)
	}
	return agents
}

type requiredInstallOption struct {
	FieldName    string
	FlagName     string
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

func parseRequiredInstallOptionFlag(args []string, option requiredInstallOption) (string, error) {
	raw := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, option.FlagName+"=") {
			raw = strings.TrimSpace(strings.TrimPrefix(arg, option.FlagName+"="))
			continue
		}
		if arg != option.FlagName {
			continue
		}
		if i+1 >= len(args) {
			return "", fmt.Errorf("missing value for %s", option.FlagName)
		}
		candidate := strings.TrimSpace(args[i+1])
		if candidate == "" || strings.HasPrefix(candidate, "-") {
			return "", fmt.Errorf("missing value for %s", option.FlagName)
		}
		raw = candidate
		i++
	}
	if raw == "" {
		return "", nil
	}
	normalized := strings.ToLower(raw)
	if slices.Contains(option.Allowed, normalized) {
		return normalized, nil
	}
	return "", fmt.Errorf(
		"invalid %s: %s (valid: %s)",
		option.FlagName,
		raw,
		strings.Join(option.Allowed, ", "),
	)
}

func resolveRequiredInstallOption(resolution requiredInstallOptionResolution) (string, error) {
	if resolution.Requested != "" {
		return resolution.Requested, nil
	}
	saved := strings.ToLower(strings.TrimSpace(resolution.Saved))
	if saved != "" {
		if slices.Contains(resolution.Option.Allowed, saved) {
			return saved, nil
		}
		return "", fmt.Errorf(
			"invalid %s %q; use one of: %s",
			resolution.Option.FieldName,
			resolution.Saved,
			strings.Join(resolution.Option.Allowed, ", "),
		)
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
					value := strings.ToLower(strings.TrimSpace(response))
					if slices.Contains(option.Allowed, value) {
						return value, nil
					}
					fmt.Printf("Invalid %s. Choose one of: %s\n", option.FieldName, allowed)
					continue
				}
				return option.DefaultValue, nil
			}
			return "", err
		}
		value := strings.ToLower(strings.TrimSpace(response))
		if value == "" {
			return option.DefaultValue, nil
		}
		if slices.Contains(option.Allowed, value) {
			return value, nil
		}
		fmt.Printf("Invalid %s. Choose one of: %s\n", option.FieldName, allowed)
	}
}

func configValue(config *monorepoConfig, field string) string {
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

func findFlagValue(args []string, longFlag string, shortFlag string) string {
	values := findFlagValues(args, longFlag, shortFlag)
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}

func findFlagValues(args []string, longFlag string, shortFlag string) []string {
	values := []string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, longFlag+"=") {
			values = append(values, splitAgentValues(strings.TrimPrefix(arg, longFlag+"="))...)
			continue
		}
		if arg == longFlag || arg == shortFlag {
			if i+1 >= len(args) {
				break
			}
			values = append(values, splitAgentValues(args[i+1])...)
		}
	}
	return uniqueStrings(values)
}

func stripMonorepoFlags(args []string) []string {
	filtered := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--language" || arg == "-l" {
			i++
			continue
		}
		if arg == "--remove-target" {
			i++
			continue
		}
		if arg == "--remove-language" {
			i++
			continue
		}
		if arg == "--task-system" {
			i++
			continue
		}
		if arg == "--deployment-model" {
			i++
			continue
		}
		if arg == "--code-reviewer" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "--language=") {
			continue
		}
		if strings.HasPrefix(arg, "--remove-target=") {
			continue
		}
		if strings.HasPrefix(arg, "--remove-language=") {
			continue
		}
		if strings.HasPrefix(arg, "--task-system=") {
			continue
		}
		if strings.HasPrefix(arg, "--deployment-model=") {
			continue
		}
		if strings.HasPrefix(arg, "--code-reviewer=") {
			continue
		}
		filtered = append(filtered, arg)
	}
	return filtered
}

func withAgentSelection(baseArgs []string, agents []string) []string {
	filtered := make([]string, 0, len(baseArgs))
	for i := 0; i < len(baseArgs); i++ {
		arg := baseArgs[i]
		if arg == "--all" {
			continue
		}
		if arg == "--agent" || arg == "-a" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "--agent=") {
			continue
		}
		filtered = append(filtered, arg)
	}
	if len(agents) > 0 {
		filtered = append(filtered, "--agent", strings.Join(agents, ","))
	}
	return filtered
}

func withSkillSelection(baseArgs []string, skills []string) []string {
	filtered := make([]string, 0, len(baseArgs))
	for i := 0; i < len(baseArgs); i++ {
		arg := baseArgs[i]
		if arg == "--all-skills" {
			continue
		}
		if arg == "--skill" || arg == "-s" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "--skill=") {
			continue
		}
		filtered = append(filtered, arg)
	}
	if len(skills) > 0 {
		filtered = append(filtered, "--skill", strings.Join(skills, ","))
	}
	return filtered
}

func withTargetSelection(baseArgs []string, targets []string) []string {
	filtered := make([]string, 0, len(baseArgs))
	for i := 0; i < len(baseArgs); i++ {
		arg := baseArgs[i]
		if arg == "--target" || arg == "-t" {
			i++
			continue
		}
		if strings.HasPrefix(arg, "--target=") {
			continue
		}
		filtered = append(filtered, arg)
	}
	if len(targets) > 0 {
		filtered = append(filtered, "--target", strings.Join(targets, ","))
	}
	return filtered
}

func filterAgents(selected []string, allowed []string) []string {
	allowedSet := map[string]struct{}{}
	for _, agent := range allowed {
		allowedSet[agent] = struct{}{}
	}
	filtered := []string{}
	for _, agent := range selected {
		if _, ok := allowedSet[agent]; ok {
			filtered = append(filtered, agent)
		}
	}
	return uniqueStrings(filtered)
}

func validateSelectedTargets(targets []string) error {
	invalid := []string{}
	for _, target := range uniqueStrings(targets) {
		if !slices.Contains(supportedTargets, target) {
			invalid = append(invalid, target)
		}
	}
	if len(invalid) > 0 {
		return fmt.Errorf("unsupported target selection: %s (supported targets: %s)", strings.Join(invalid, ", "), strings.Join(supportedTargets, ", "))
	}
	return nil
}

func subtractStrings(values []string, remove []string) []string {
	if len(remove) == 0 {
		return uniqueStrings(values)
	}
	removeSet := map[string]struct{}{}
	for _, value := range remove {
		removeSet[value] = struct{}{}
	}
	filtered := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := removeSet[value]; ok {
			continue
		}
		filtered = append(filtered, value)
	}
	return uniqueStrings(filtered)
}

func stringDifference(values []string, remove []string) []string {
	if len(values) == 0 {
		return nil
	}
	removeSet := map[string]struct{}{}
	for _, value := range remove {
		removeSet[value] = struct{}{}
	}
	filtered := make([]string, 0, len(values))
	for _, value := range uniqueStrings(values) {
		if _, ok := removeSet[value]; ok {
			continue
		}
		filtered = append(filtered, value)
	}
	return filtered
}

func hasLanguage(profiles []repoProfile, target language) bool {
	for _, profile := range profiles {
		if profile.Language == target {
			return true
		}
	}
	return false
}

func uniqueStrings(values []string) []string {
	seen := map[string]struct{}{}
	unique := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		unique = append(unique, value)
	}
	return unique
}

func relativePaths(root string, paths []string) []string {
	relative := make([]string, 0, len(paths))
	for _, currentPath := range paths {
		rel, err := filepath.Rel(root, currentPath)
		if err != nil {
			relative = append(relative, currentPath)
			continue
		}
		relative = append(relative, filepath.Clean(rel))
	}
	return uniqueStrings(relative)
}

func monorepoInvocationEnv(subdir string) map[string]string {
	return map[string]string{
		"BALLAST_RULE_SUBDIR":           subdir,
		"BALLAST_DISABLE_SUPPORT_FILES": "1",
	}
}

func envPairs(env map[string]string) []string {
	pairs := make([]string, 0, len(env))
	for key, value := range env {
		pairs = append(pairs, key+"="+value)
	}
	return pairs
}

func updateMonorepoSupportFiles(root string, plan *monorepoPlan, args []string) error {
	allowReplaceUnmanaged := hasPatchFlag(args)
	interactive := isInteractiveInstall(args)
	for _, target := range plan.Targets {
		if target != "claude" && target != "codex" && target != "gemini" {
			continue
		}
		path := supportFilePath(root, target)
		content := buildMonorepoSupportFile(root, plan, target)
		if !fileExists(path) {
			if err := writeSupportFileSafe(path, content); err != nil {
				return err
			}
			continue
		}
		existing := readFile(path)
		allowUnmanaged := allowReplaceUnmanaged
		if !allowUnmanaged && interactive && supportFileHasUnmanagedManagedSections(existing) {
			confirmed, err := promptSupportFilePatch(path)
			if err != nil {
				return err
			}
			allowUnmanaged = confirmed
		}
		merged := mergeManagedSupportSections(existing, content, allowUnmanaged)
		if err := writeSupportFileSafe(path, merged); err != nil {
			return err
		}
		if target == "gemini" {
			agentsPath := supportFilePath(root, "codex")
			if !fileExists(agentsPath) {
				if err := writeSupportFileSafe(agentsPath, buildMonorepoSupportFile(root, plan, "codex")); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func writeSupportFileSafe(path, content string) error {
	mode := os.FileMode(0o644)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("support file is not a regular file: %s", path)
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Atomic replacement cannot follow a link swapped in after Lstat.
	return writeFileAtomic(path, []byte(content), mode)
}

func cleanupRemovedMonorepoTargets(root string, plan *monorepoPlan) error {
	if plan == nil || len(plan.Removed) == 0 || plan.Previous == nil {
		return nil
	}
	for _, target := range plan.Removed {
		if err := removeManagedTargetFiles(root, target, plan.Previous); err != nil {
			return err
		}
		if target == "claude" || target == "codex" || target == "gemini" {
			path := supportFilePath(root, target)
			if fileExists(path) {
				if err := writeSupportFileSafe(path, removeManagedSections(readFile(path))); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func cleanupStaleManagedSelections(root string, plan *monorepoPlan) error {
	if plan == nil {
		return nil
	}
	for _, target := range plan.Targets {
		if err := removeStaleManagedFiles(root, target, plan.Previous, &plan.Config); err != nil {
			return err
		}
	}
	return nil
}

func removeStaleManagedFiles(root string, target string, previous *monorepoConfig, next *monorepoConfig) error {
	return removeStaleManagedFilesForLayout(root, target, previous, next, ruleLayoutNested)
}

func removeStaleManagedFilesForLayout(
	root string,
	target string,
	previous *monorepoConfig,
	next *monorepoConfig,
	layout ruleLayout,
) error {
	if next == nil {
		return nil
	}
	trackedPaths := ballastManagedPathsFromSupportFile(root, target)
	for _, file := range stringDifference(allManagedRulePaths(root, target), managedRulePathsForLayout(root, target, next, layout)) {
		if !ballastOwnsManagedFile(file) && !trackedPaths[file] {
			continue
		}
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		pruneEmptyParents(filepath.Dir(file), targetRootDir(root, target))
	}
	if err := removeUnlistedManagedRuleFiles(root, target, next, layout); err != nil {
		return err
	}
	for _, file := range stringDifference(allManagedSkillPaths(root, target), managedSkillPaths(root, target, next.Skills)) {
		if !ballastOwnsManagedFile(file) && !trackedPaths[file] && !allowConfigBackedStaleSkillRemoval(root, target, file, previous) {
			continue
		}
		if err := removeManagedSkillPath(root, target, file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func removeUnlistedManagedRuleFiles(root string, target string, next *monorepoConfig, layout ruleLayout) error {
	rulesRoot := targetRulesRoot(root, target)
	expected := map[string]bool{}
	for _, file := range managedRulePathsForLayout(root, target, next, layout) {
		expected[filepath.Clean(file)] = true
	}
	for _, file := range managedSkillPaths(root, target, next.Skills) {
		expected[filepath.Clean(file)] = true
	}
	return filepath.WalkDir(rulesRoot, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if filepath.Ext(path) != targetRuleExtension(target) {
			return nil
		}
		cleaned := filepath.Clean(path)
		if expected[cleaned] {
			return nil
		}
		if !ballastOwnsManagedFile(cleaned) {
			return nil
		}
		if err := os.Remove(cleaned); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		pruneEmptyParents(filepath.Dir(cleaned), targetRootDir(root, target))
		return nil
	})
}

func configBackedStaleRulePathSet(root string, target string, previous *monorepoConfig) map[string]bool {
	paths := map[string]bool{}
	if previous == nil {
		return paths
	}
	previousLanguageRules := &monorepoConfig{
		Agents:    filterAgents(previous.Agents, languageAgentIDs()),
		Languages: previous.Languages,
	}
	for _, previousPath := range managedRulePaths(root, target, previousLanguageRules) {
		paths[previousPath] = true
	}
	for _, previousPath := range legacyRootManagedRulePaths(root, target, previous.Agents, previous.Languages) {
		paths[previousPath] = true
	}
	return paths
}

func looksLikeLegacyGeneratedRule(path string) bool {
	content, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	text := string(content)
	return (strings.HasPrefix(text, "# ") || strings.HasPrefix(text, "---\n# ")) &&
		strings.Contains(text, "\n---\n")
}

func allowConfigBackedStaleSkillRemoval(root string, target string, path string, previous *monorepoConfig) bool {
	if target != "cursor" && target != "opencode" && target != "codex" && target != "claude" {
		return false
	}
	if previous == nil {
		return false
	}
	for _, previousPath := range managedSkillRemovalPaths(root, target, previous.Skills) {
		if previousPath == path {
			return true
		}
	}
	return false
}

func allManagedRulePaths(root string, target string) []string {
	languages := make([]string, 0, len(supportedLanguages))
	for _, lang := range supportedLanguages {
		languages = append(languages, string(lang))
	}
	paths := managedRulePathsWithSuffixes(root, target, &monorepoConfig{
		Agents:    supportedAgentIDs(),
		Languages: languages,
	}, allRuleSuffixesForAgent)
	paths = append(paths, legacyRootManagedRulePaths(root, target, supportedAgentIDs(), languages)...)
	return uniqueStrings(paths)
}

func legacyRootManagedRulePaths(root string, target string, agents []string, languages []string) []string {
	paths := []string{}
	ext := targetRuleExtension(target)
	rulesRoot := targetRulesRoot(root, target)
	commonSelection := filterAgents(agents, commonAgentIDs())
	languageSelection := filterAgents(agents, languageAgentIDs())
	for _, agent := range commonSelection {
		for _, suffix := range allRuleSuffixesForAgent(agent) {
			base := agentBaseName(agent, suffix)
			paths = append(paths, filepath.Join(rulesRoot, base+ext))
		}
	}
	for _, lang := range languages {
		for _, agent := range languageSelection {
			for _, suffix := range allRuleSuffixesForAgent(agent) {
				base := agentBaseName(agent, suffix)
				paths = append(paths, filepath.Join(rulesRoot, lang+"-"+base+ext))
			}
		}
	}
	return uniqueStrings(paths)
}

func allManagedSkillPaths(root string, target string) []string {
	return managedSkillRemovalPaths(root, target, supportedSkillIDs())
}

func removeManagedTargetFiles(root string, target string, config *monorepoConfig) error {
	if config == nil {
		return nil
	}
	rulePaths := managedRulePaths(root, target, config)
	if target == "opencode" {
		rulePaths = append(rulePaths, legacyOpenCodeRulePaths(root, config.Agents, config.Languages)...)
	}
	for _, file := range uniqueStrings(rulePaths) {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		pruneEmptyParents(filepath.Dir(file), targetRootDir(root, target))
	}
	for _, file := range managedSkillRemovalPaths(root, target, config.Skills) {
		if err := removeManagedSkillPath(root, target, file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// ruleLayout describes where a target's generated rule files live.
//
// Multi-language repositories nest rules under common/ and per-language
// directories. Single-language repositories are forwarded straight to their
// backend, which writes them flat under the rules root. Cleanup must expect the
// layout the backend actually produced, or it treats every generated rule as
// stale and deletes it.
type ruleLayout int

const (
	// ruleLayoutNested matches multi-language output: common/<base>.md and
	// <lang>/<lang>-<base>.md.
	ruleLayoutNested ruleLayout = iota
	// ruleLayoutFlat matches single-language backend output: <base>.md and
	// <lang>-<base>.md directly under the rules root.
	ruleLayoutFlat
	// ruleLayoutEither accepts both. Used when refreshing a single-language
	// repository that may still hold nested output from an earlier
	// multi-language install; deselected agents are still pruned in both
	// layouts, but nothing a backend legitimately wrote is destroyed.
	ruleLayoutEither
)

func (layout ruleLayout) includesNested() bool {
	return layout == ruleLayoutNested || layout == ruleLayoutEither
}

func (layout ruleLayout) includesFlat() bool {
	return layout == ruleLayoutFlat || layout == ruleLayoutEither
}

func managedRulePaths(root string, target string, config *monorepoConfig) []string {
	return managedRulePathsForLayout(root, target, config, ruleLayoutNested)
}

func managedRulePathsForLayout(root string, target string, config *monorepoConfig, layout ruleLayout) []string {
	if config != nil && normalizeWrapperRuleProfile(config.RuleProfile) == "minimal" {
		minimal := *config
		minimal.Agents = []string{"core"}
		config = &minimal
	}
	return managedRulePathsWithSuffixesForLayout(root, target, config, func(agent string) []string {
		return configuredRuleSuffixesForAgent(agent, config)
	}, layout)
}

func managedRulePathsWithSuffixes(root string, target string, config *monorepoConfig, suffixesFor func(string) []string) []string {
	return managedRulePathsWithSuffixesForLayout(root, target, config, suffixesFor, ruleLayoutNested)
}

func managedRulePathsWithSuffixesForLayout(
	root string,
	target string,
	config *monorepoConfig,
	suffixesFor func(string) []string,
	layout ruleLayout,
) []string {
	paths := []string{}
	ext := targetRuleExtension(target)
	rulesRoot := targetRulesRoot(root, target)
	commonSelection := filterAgents(config.Agents, commonAgentIDs())
	languageSelection := filterAgents(config.Agents, languageAgentIDs())
	for _, agent := range commonSelection {
		for _, suffix := range suffixesFor(agent) {
			base := agentBaseName(agent, suffix)
			if layout.includesNested() {
				paths = append(paths, filepath.Join(rulesRoot, "common", base+ext))
			}
			if layout.includesFlat() {
				paths = append(paths, filepath.Join(rulesRoot, base+ext))
			}
		}
	}
	for _, lang := range config.Languages {
		for _, agent := range languageSelection {
			for _, suffix := range suffixesFor(agent) {
				base := agentBaseName(agent, suffix)
				if layout.includesNested() {
					paths = append(paths, filepath.Join(rulesRoot, lang, lang+"-"+base+ext))
				}
				if layout.includesFlat() {
					paths = append(paths, filepath.Join(rulesRoot, lang+"-"+base+ext))
				}
			}
		}
	}
	return uniqueStrings(paths)
}

func legacyOpenCodeRulePaths(root string, agents []string, languages []string) []string {
	paths := []string{}
	rulesRoot := filepath.Join(root, ".opencode", "rules")
	commonSelection := filterAgents(agents, commonAgentIDs())
	languageSelection := filterAgents(agents, languageAgentIDs())
	for _, agent := range commonSelection {
		for _, suffix := range allRuleSuffixesForAgent(agent) {
			base := agentBaseName(agent, suffix)
			paths = append(paths, filepath.Join(rulesRoot, "common", base+".md"))
		}
	}
	for _, lang := range languages {
		for _, agent := range languageSelection {
			for _, suffix := range allRuleSuffixesForAgent(agent) {
				base := agentBaseName(agent, suffix)
				paths = append(paths, filepath.Join(rulesRoot, lang, lang+"-"+base+".md"))
			}
		}
	}
	return uniqueStrings(paths)
}

func managedSkillPaths(root string, target string, skills []string) []string {
	paths := []string{}
	for _, skill := range skills {
		path := targetSkillPath(root, target, skill)
		if strings.TrimSpace(path) != "" {
			paths = append(paths, path)
		}
	}
	return uniqueStrings(paths)
}

func managedSkillRemovalPaths(root string, target string, skills []string) []string {
	paths := managedSkillPaths(root, target, skills)
	if target == "codex" {
		for _, skill := range skills {
			paths = append(paths, legacyCodexSkillPath(root, skill))
		}
	}
	if target == "claude" {
		for _, skill := range skills {
			paths = append(paths, legacyClaudeSkillPath(root, skill))
		}
	}
	return uniqueStrings(paths)
}

func removeManagedSkillPath(root string, target string, file string) error {
	if (target == "codex" || target == "claude") &&
		filepath.Base(file) == "SKILL.md" &&
		filepath.Base(filepath.Dir(filepath.Dir(file))) == "skills" {
		if err := os.RemoveAll(filepath.Dir(file)); err != nil {
			return err
		}
		pruneEmptyParents(filepath.Dir(filepath.Dir(file)), targetRootDir(root, target))
		return nil
	}
	// A directory sitting at the file-shaped legacy `<name>.skill` path is not
	// the old bundle. os.Remove returns EISDIR on it, which would abort a
	// Claude refresh or target removal before the new directory is installed.
	// Every backend leaves such a directory alone; the wrapper must match.
	if target == "claude" && filepath.Ext(file) == ".skill" {
		info, err := os.Stat(file)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.IsDir() {
			return nil
		}
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	pruneEmptyParents(filepath.Dir(file), targetRootDir(root, target))
	return nil
}

func targetRootDir(root string, target string) string {
	switch target {
	case "cursor":
		return filepath.Join(root, ".cursor")
	case "claude":
		return filepath.Join(root, ".claude")
	case "gemini":
		return filepath.Join(root, ".gemini")
	case "opencode":
		return filepath.Join(root, ".opencode")
	case "codex":
		return filepath.Join(root, ".codex")
	default:
		return root
	}
}

func targetRulesRoot(root string, target string) string {
	switch target {
	case "cursor":
		return filepath.Join(root, ".cursor", "rules")
	case "claude":
		return filepath.Join(root, ".claude", "rules")
	case "gemini":
		return filepath.Join(root, ".gemini", "rules")
	case "opencode":
		return filepath.Join(root, ".opencode")
	case "codex":
		return filepath.Join(root, ".codex", "rules")
	default:
		return root
	}
}

func targetRuleExtension(target string) string {
	if target == "cursor" {
		return ".mdc"
	}
	return ".md"
}

// skillsManifestIntro describes how to reach the installed skills. Claude Code
// registers directory-format skills and exposes each as a slash command, so
// the manifest names the invocation rather than a path to read.
func skillsManifestIntro(target string, skillDir string) string {
	if target == "claude" {
		return "These skills are registered with Claude Code. Invoke one by name (for example `/ballast-audit`) when it is relevant:"
	}
	return fmt.Sprintf("Read and use these skill files in `%s/` when they are relevant:", skillDir)
}

// skillsManifestEntry renders a skill as its invocation for claude, and as the
// path to read for every other target.
func skillsManifestEntry(target string, rootPlaceholder string, skill string) string {
	if target == "claude" {
		return fmt.Sprintf("`/%s`", skill)
	}
	return fmt.Sprintf("`%s`", strings.TrimPrefix(targetSkillPath(rootPlaceholder, target, skill), rootPlaceholder+"/"))
}

// targetSkillsDirLabel is the directory a target's skills live in, for the
// generated manifest. Directory-format targets (codex, claude) nest each skill
// in its own folder, so the label is the parent of that folder rather than the
// parent of the skill file.
func targetSkillsDirLabel(target string, rootPlaceholder string) string {
	switch target {
	case "codex", "claude":
		return "." + target + "/skills"
	default:
		return strings.TrimPrefix(
			filepath.Dir(targetSkillPath(rootPlaceholder, target, "example")),
			rootPlaceholder+"/",
		)
	}
}

func targetSkillPath(root string, target string, skill string) string {
	switch target {
	case "cursor":
		return filepath.Join(root, ".cursor", "rules", skill+".mdc")
	case "claude":
		return filepath.Join(root, ".claude", "skills", skill, "SKILL.md")
	case "gemini":
		return filepath.Join(root, ".gemini", "rules", skill+".md")
	case "opencode":
		return filepath.Join(root, ".opencode", "skills", skill+".md")
	case "codex":
		return filepath.Join(root, ".codex", "skills", skill, "SKILL.md")
	default:
		return ""
	}
}

func legacyCodexSkillPath(root string, skill string) string {
	return filepath.Join(root, ".codex", "rules", skill+".md")
}

// legacyClaudeSkillPath is the pre-directory `.claude/skills/<name>.skill`
// zip bundle. Claude Code never scanned it; it is removed on install so a
// skill does not appear twice in the directory.
func legacyClaudeSkillPath(root string, skill string) string {
	return filepath.Join(root, ".claude", "skills", skill+".skill")
}

func pruneEmptyParents(dir string, stop string) {
	current := filepath.Clean(dir)
	limit := filepath.Clean(stop)
	for strings.HasPrefix(current, limit) {
		entries, err := os.ReadDir(current)
		if err != nil || len(entries) > 0 {
			return
		}
		if err := os.Remove(current); err != nil {
			return
		}
		if current == limit {
			return
		}
		parent := filepath.Dir(current)
		if parent == current {
			return
		}
		current = parent
	}
}

func supportFilePath(root string, target string) string {
	if target == "claude" {
		return filepath.Join(root, "CLAUDE.md")
	}
	if target == "gemini" {
		return filepath.Join(root, "GEMINI.md")
	}
	return filepath.Join(root, "AGENTS.md")
}

// renderRepositoryToolPolicyManifestLines renders the repository tool policy
// as manifest lines nested under the managed "Installed agent rules" section
// (### heading so managed-section merging keeps it inside that section). The
// policy is emitted once per support file instead of once per rule.
func renderRepositoryToolPolicyManifestLines(tools map[string][]string) []string {
	normalized := map[string][]string{}
	for language, values := range tools {
		languageKey := strings.ToLower(strings.TrimSpace(language))
		if languageKey == "" {
			continue
		}
		seen := map[string]struct{}{}
		cleaned := make([]string, 0, len(values))
		for _, value := range values {
			tool := strings.ToLower(strings.TrimSpace(value))
			if tool == "" {
				continue
			}
			if _, ok := seen[tool]; ok {
				continue
			}
			seen[tool] = struct{}{}
			cleaned = append(cleaned, tool)
		}
		if len(cleaned) > 0 {
			normalized[languageKey] = cleaned
		}
	}
	if len(normalized) == 0 {
		return nil
	}
	tools = normalized
	languages := make([]string, 0, len(tools))
	for language := range tools {
		languages = append(languages, language)
	}
	sort.Strings(languages)

	formatted := make([]string, 0, len(languages))
	for _, language := range languages {
		formatted = append(formatted, language+"="+strings.Join(tools[language], ","))
	}

	lines := []string{
		"### Repository Tool Policy",
		"",
		"- Check `.rulesrc.json` `tools` before adding, installing, or running language tooling.",
		"- Configured tools: " + strings.Join(formatted, "; ") + ".",
	}
	if slices.Contains(tools["python"], "uv") {
		lines = append(lines, "- For Python commands, prefer `uv run <command>` and `uv add ...` over bare `python`, `pip`, `pytest`, `ruff`, or `mypy` when the command is project-scoped.")
	}
	if slices.Contains(tools["typescript"], "pnpm") {
		lines = append(lines, "- For TypeScript commands, prefer `pnpm`/`pnpm exec` over `npm`/`npx` when the command is project-scoped.")
	}
	lines = append(lines, "")
	return lines
}

func buildMonorepoSupportFile(root string, plan *monorepoPlan, target string) string {
	title := "# AGENTS.md"
	intro := "This file provides shared repository guidance for agent tools that read AGENTS.md."
	rulesDir := ".codex/rules"
	extension := ".md"
	if target == "claude" {
		title = "# CLAUDE.md"
		intro = "This file provides guidance to Claude Code for working in this repository."
		rulesDir = ".claude/rules"
	}
	if target == "gemini" {
		title = "# GEMINI.md"
		intro = "This file provides guidance to Gemini CLI for working in this repository."
		rulesDir = ".gemini/rules"
	}

	lines := []string{
		title,
		"",
		intro,
		"",
	}

	if target == "gemini" {
		lines = append(lines, "@./AGENTS.md", "")
	} else {
		lines = append(lines, discoverRepositoryFactsSection(root)...)
		lines = append(lines, "")
	}

	lines = append(lines,
		"## Installed agent rules",
		"",
		"Created by Ballast. Do not edit this section.",
		"",
	)
	lines = append(lines, renderRepositoryToolPolicyManifestLines(mergeLanguageTools(&plan.Config, plan.Config.Languages))...)
	lines = append(lines,
		fmt.Sprintf("Read and follow these rule files in `%s/` when they apply:", rulesDir),
		"",
	)

	for _, agent := range plan.Common {
		for _, suffix := range configuredRuleSuffixesForAgent(agent, &plan.Config) {
			base := agentBaseName(agent, suffix)
			lines = append(lines, fmt.Sprintf("- `.%s/common/%s%s` — Rules for common/%s", strings.TrimPrefix(rulesDir, "."), base, extension, base))
		}
	}
	for _, lang := range plan.Config.Languages {
		for _, agent := range plan.Language {
			for _, suffix := range configuredRuleSuffixesForAgent(agent, &plan.Config) {
				base := agentBaseName(agent, suffix)
				lines = append(lines, fmt.Sprintf("- `.%s/%s/%s-%s%s` — Rules for %s/%s", strings.TrimPrefix(rulesDir, "."), lang, lang, base, extension, lang, base))
			}
		}
	}
	if len(plan.Config.Skills) > 0 {
		lines = append(lines,
			"",
			"## Installed skills",
			"",
			"Created by Ballast. Do not edit this section.",
			"",
			skillsManifestIntro(target, targetSkillsDirLabel(target, rootPlaceholder)),
			"",
		)
		for _, skill := range plan.Config.Skills {
			lines = append(lines, fmt.Sprintf("- %s — %s", skillsManifestEntry(target, rootPlaceholder, skill), skillDescription(skill)))
		}
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

// ruleSuffixesForAgent returns the default active rule suffixes for an agent.
// Opt-in publishing variants (apt, brew) and removed rules (local-dev mcp) are
// excluded; use allRuleSuffixesForAgent for cleanup path computation and
// configuredRuleSuffixesForAgent to honor configured publishing profiles.
func ruleSuffixesForAgent(agent string) []string {
	if agent == "local-dev" {
		return []string{"autonomy", "badges", "env", "license"}
	}
	if agent == "publishing" {
		return []string{"", "api", "apps", "cli", "libraries", "sdks", "web"}
	}
	if agent == "tasks" {
		return []string{"task-system", "todo"}
	}
	return []string{""}
}

// allRuleSuffixesForAgent returns every suffix Ballast has ever emitted for an
// agent, including opt-in variants and removed rules, so stale files can be
// located and cleaned up.
func allRuleSuffixesForAgent(agent string) []string {
	if agent == "local-dev" {
		return []string{"autonomy", "badges", "env", "license", "mcp"}
	}
	if agent == "publishing" {
		return []string{"", "api", "apps", "apt", "brew", "cli", "libraries", "sdks", "web"}
	}
	return ruleSuffixesForAgent(agent)
}

// configuredRuleSuffixesForAgent returns the rule suffixes selected by the
// repository configuration: explicit publishing profiles when set, otherwise
// the default active suffixes.
func normalizeHookRunner(value string) string {
	runner := strings.ToLower(strings.TrimSpace(value))
	if runner == "pre-commit" || runner == "prek" {
		return runner
	}
	return ""
}

func normalizeWrapperRuleProfile(value string) string {
	profile := strings.ToLower(strings.TrimSpace(value))
	if profile == "full" || profile == "minimal" {
		return profile
	}
	return ""
}

// deploymentPublishingSuffixes mirrors the backends: these publishing variants
// only apply once the repository owns a deployment target, so they leave the
// default set when deploymentModel is "none". The wrapper has to agree, or
// cleanup keeps rules the backends no longer emit and they linger on disk
// without a manifest entry.
var deploymentPublishingSuffixes = []string{"web", "api"}

func configuredRuleSuffixesForAgent(agent string, config *monorepoConfig) []string {
	if agent != "publishing" || config == nil {
		return ruleSuffixesForAgent(agent)
	}
	// An explicit profile list always wins, including over the deployment-model
	// default below.
	if profiles := normalizePublishingProfiles(config.PublishingProfiles); len(profiles) > 0 {
		return append([]string{""}, profiles...)
	}
	suffixes := ruleSuffixesForAgent(agent)
	if strings.ToLower(strings.TrimSpace(config.DeploymentModel)) != "none" {
		return suffixes
	}
	filtered := make([]string, 0, len(suffixes))
	for _, suffix := range suffixes {
		if slices.Contains(deploymentPublishingSuffixes, suffix) {
			continue
		}
		filtered = append(filtered, suffix)
	}
	return filtered
}

func agentBaseName(agent string, suffix string) string {
	if suffix == "" {
		return agent
	}
	return agent + "-" + suffix
}

func skillDescription(skill string) string {
	return skillDescriptionFromRegistry(skill)
}

func hasPatchFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--patch" || arg == "-p" {
			return true
		}
	}
	return false
}

func isInteractiveInstall(args []string) bool {
	for _, arg := range args {
		if arg == "--yes" || arg == "-y" {
			return false
		}
	}
	return !isCIMode()
}

func isCIMode() bool {
	for _, name := range []string{"CI", "GITHUB_ACTIONS", "GITLAB_CI", "TF_BUILD", "BUILDKITE", "CIRCLECI"} {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return true
		}
	}
	return false
}

func promptSupportFilePatch(path string) (bool, error) {
	fmt.Printf("Existing %s found. Patch the Installed agent rules section? [y/N]: ", filepath.Base(path))
	reader := bufio.NewReader(os.Stdin)
	response, err := reader.ReadString('\n')
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, os.ErrClosed) {
			if strings.TrimSpace(response) == "" {
				return false, nil
			}
		} else {
			return false, err
		}
	}
	value := strings.ToLower(strings.TrimSpace(response))
	return value == "y" || value == "yes", nil
}

func readFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

func patchInstalledRulesSection(existing string, canonical string) string {
	canonicalRange := findSectionRange(canonical, "Installed agent rules")
	if canonicalRange == nil {
		return existing
	}
	canonicalSection := strings.TrimRight(canonical[canonicalRange[0]:canonicalRange[1]], "\n")

	existingRange := findSectionRange(existing, "Installed agent rules")
	if existingRange == nil {
		return strings.TrimRight(existing, "\n") + "\n\n" + canonicalSection + "\n"
	}

	return joinSupportSectionParts(
		existing[:existingRange[0]],
		canonicalSection,
		existing[existingRange[1]:],
	)
}

const (
	rootPlaceholder             = "__BALLAST_ROOT__"
	ballastManagedMarker        = "Created by [Ballast]"
	ballastManagedSectionNotice = "Created by Ballast. Do not edit this section."
	ballastRuleMarkerPrefix     = "<!-- ballast:rule "
)

func containsBallastManagedMarker(content string) bool {
	return strings.Contains(content, ballastManagedMarker) ||
		strings.Contains(content, ballastManagedSectionNotice) ||
		hasRuleMarkerAtGeneratedHeader(content)
}

func hasRuleMarkerAtGeneratedHeader(content string) bool {
	if strings.HasPrefix(content, ballastRuleMarkerPrefix) {
		return true
	}
	if match := regexp.MustCompile(`(?s)^---\r?\n.*?\r?\n---\r?\n?`).FindStringIndex(content); match != nil && match[0] == 0 {
		return strings.HasPrefix(content[match[1]:], ballastRuleMarkerPrefix)
	}
	return false
}

func patchManagedSupportSections(existing string, canonical string) string {
	next := existing
	for _, heading := range []string{"Installed agent rules", "Installed skills"} {
		next = patchSupportSection(next, canonical, heading)
	}
	return next
}

func patchSupportSection(existing string, canonical string, heading string) string {
	canonicalRange := findSectionRange(canonical, heading)
	if canonicalRange == nil {
		return existing
	}
	canonicalSection := strings.TrimRight(canonical[canonicalRange[0]:canonicalRange[1]], "\n")

	existingRange := findSectionRange(existing, heading)
	if existingRange == nil {
		return strings.TrimRight(existing, "\n") + "\n\n" + canonicalSection + "\n"
	}

	return joinSupportSectionParts(
		existing[:existingRange[0]],
		canonicalSection,
		existing[existingRange[1]:],
	)
}

func joinSupportSectionParts(prefix string, section string, suffix string) string {
	return strings.TrimRight(
		strings.TrimRight(prefix, "\n")+"\n\n"+
			section+"\n\n"+
			strings.TrimLeft(suffix, "\n"),
		"\n",
	) + "\n"
}

func mergeManagedSupportSections(existing string, canonical string, allowUnmanaged bool) string {
	next := fillPlaceholderRepositoryFacts(existing, canonical)
	for _, heading := range []string{"Installed agent rules", "Installed skills"} {
		next = mergeSupportSection(next, canonical, heading, allowUnmanaged)
	}
	return next
}

var repositoryFactLineRegex = regexp.MustCompile("^- ([^:`]+): `([^`]*)`$")

// fillPlaceholderRepositoryFacts fills still-unfilled `<placeholder>` fact
// lines in the existing Repository Facts section with discovered values from
// the canonical section. Lines a user has populated are never touched, and
// facts discovery could not resolve stay as placeholders.
func fillPlaceholderRepositoryFacts(existing string, canonical string) string {
	existingRange := findSectionRange(existing, "Repository Facts")
	canonicalRange := findSectionRange(canonical, "Repository Facts")
	if existingRange == nil || canonicalRange == nil {
		return existing
	}

	discovered := map[string]string{}
	for _, line := range strings.Split(canonical[canonicalRange[0]:canonicalRange[1]], "\n") {
		parts := repositoryFactLineRegex.FindStringSubmatch(line)
		if len(parts) != 3 {
			continue
		}
		value := parts[2]
		if strings.HasPrefix(value, "<") && strings.HasSuffix(value, ">") {
			continue
		}
		discovered[parts[1]] = line
	}
	if len(discovered) == 0 {
		return existing
	}

	section := existing[existingRange[0]:existingRange[1]]
	lines := strings.Split(section, "\n")
	for i, line := range lines {
		parts := repositoryFactLineRegex.FindStringSubmatch(line)
		if len(parts) != 3 {
			continue
		}
		value := parts[2]
		if !strings.HasPrefix(value, "<") || !strings.HasSuffix(value, ">") {
			continue
		}
		if replacement, ok := discovered[parts[1]]; ok {
			lines[i] = replacement
		}
	}
	return existing[:existingRange[0]] + strings.Join(lines, "\n") + existing[existingRange[1]:]
}

func mergeSupportSection(existing string, canonical string, heading string, allowUnmanaged bool) string {
	canonicalRange := findSectionRange(canonical, heading)
	if canonicalRange == nil {
		return existing
	}
	canonicalSection := strings.TrimRight(canonical[canonicalRange[0]:canonicalRange[1]], "\n")

	existingRange := findSectionRange(existing, heading)
	if existingRange == nil {
		return strings.TrimRight(existing, "\n") + "\n\n" + canonicalSection + "\n"
	}
	existingSection := existing[existingRange[0]:existingRange[1]]
	if !allowUnmanaged && !strings.Contains(existingSection, ballastManagedSectionNotice) {
		return existing
	}

	return joinSupportSectionParts(
		existing[:existingRange[0]],
		canonicalSection,
		existing[existingRange[1]:],
	)
}

func supportFileHasUnmanagedManagedSections(existing string) bool {
	for _, heading := range []string{"Installed agent rules", "Installed skills"} {
		section := findSectionRange(existing, heading)
		if section == nil {
			continue
		}
		if !strings.Contains(existing[section[0]:section[1]], ballastManagedSectionNotice) {
			return true
		}
	}
	return false
}

func removeManagedSections(existing string) string {
	next := existing
	for _, heading := range []string{"Installed agent rules", "Installed skills"} {
		section := findSectionRange(next, heading)
		if section == nil {
			continue
		}
		next = strings.TrimRight(next[:section[0]], "\n") + "\n\n" + strings.TrimLeft(next[section[1]:], "\n")
	}
	return strings.TrimRight(next, "\n") + "\n"
}

func ballastOwnsManagedFile(path string) bool {
	content, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	if strings.HasSuffix(path, ".skill") {
		reader, err := zip.NewReader(bytes.NewReader(content), int64(len(content)))
		if err != nil {
			return false
		}
		for _, file := range reader.File {
			if file.Name != "SKILL.md" {
				continue
			}
			rc, err := file.Open()
			if err != nil {
				return false
			}
			data, readErr := io.ReadAll(rc)
			_ = rc.Close()
			if readErr != nil {
				return false
			}
			return containsBallastManagedMarker(string(data))
		}
		return false
	}
	return containsBallastManagedMarker(string(content))
}

func ballastManagedPathsFromSupportFile(root string, target string) map[string]bool {
	if target != "claude" && target != "codex" && target != "gemini" {
		return nil
	}
	path := supportFilePath(root, target)
	content, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	tracked := map[string]bool{}
	for _, heading := range []string{"Installed agent rules", "Installed skills"} {
		section := findSectionRange(string(content), heading)
		if section == nil {
			continue
		}
		sectionText := string(content[section[0]:section[1]])
		if !strings.Contains(sectionText, ballastManagedSectionNotice) {
			continue
		}
		for _, line := range strings.Split(sectionText, "\n") {
			start := strings.Index(line, "`")
			if start < 0 {
				continue
			}
			rest := line[start+1:]
			end := strings.Index(rest, "`")
			if end < 0 {
				continue
			}
			ref := strings.TrimSpace(rest[:end])
			if ref == "" || filepath.IsAbs(ref) {
				continue
			}
			tracked[filepath.Clean(filepath.Join(root, ref))] = true
		}
	}
	return tracked
}

func findSectionRange(content string, heading string) []int {
	match := indexHeading(content, "## "+heading)
	if match == nil {
		return nil
	}
	next := indexNextHeading(content[match[1]:])
	end := len(content)
	if next >= 0 {
		end = match[1] + next
	}
	return []int{match[0], end}
}

func indexHeading(content string, heading string) []int {
	lines := strings.Split(content, "\n")
	offset := 0
	inFence := false
	for _, line := range lines {
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
		}
		if !inFence && line == heading {
			return []int{offset, offset + len(line)}
		}
		offset += len(line) + 1
	}
	return nil
}

func indexNextHeading(content string) int {
	lines := strings.Split(content, "\n")
	offset := 0
	inFence := false
	for _, line := range lines {
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
		}
		if !inFence && strings.HasPrefix(line, "## ") {
			return offset
		}
		offset += len(line) + 1
	}
	return -1
}

func validateSelectedAgents(agents []string) error {
	invalid := []string{}
	for _, agent := range uniqueStrings(agents) {
		if !isValidAgent(agent) {
			invalid = append(invalid, agent)
		}
	}
	if len(invalid) > 0 {
		return fmt.Errorf(
			"unsupported agent selection: %s (supported agents: %s)",
			strings.Join(invalid, ", "),
			strings.Join(supportedAgentIDs(), ", "),
		)
	}
	return nil
}

func validateSelectedSkills(skills []string) error {
	invalid := []string{}
	for _, skill := range uniqueStrings(skills) {
		if !isValidSkill(skill) {
			invalid = append(invalid, skill)
		}
	}
	if len(invalid) > 0 {
		return fmt.Errorf(
			"unsupported skill selection: %s (supported skills: %s)",
			strings.Join(invalid, ", "),
			strings.Join(supportedSkillIDs(), ", "),
		)
	}
	return nil
}

func resolveScopedPath(root string, rawPath string) (string, error) {
	if filepath.IsAbs(rawPath) {
		return "", errors.New("absolute paths are not allowed")
	}

	candidate := filepath.Clean(filepath.Join(root, rawPath))
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes repository root")
	}
	return candidate, nil
}

func findProjectRoot(cwd string) string {
	start := cwd
	if strings.TrimSpace(start) == "" {
		var err error
		start, err = os.Getwd()
		if err != nil {
			return "."
		}
	}
	start = filepath.Clean(start)
	dir := start

	for {
		if hasRootMarker(dir) {
			if dir != start && !isGitBoundary(dir) {
				return start
			}
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return start
		}
		dir = parent
	}
}

func cwdOrDot(cwd string) string {
	if strings.TrimSpace(cwd) == "" {
		return "."
	}
	return cwd
}

func hasRootMarker(dir string) bool {
	markers := []string{
		".git",
		".rulesrc.json",
		".rulesrc.ts.json",
		".rulesrc.python.json",
		".rulesrc.go.json",
		".rulesrc.ansible.json",
		".rulesrc.terraform.json",
		".rulesrc.dart.json",
		"go.mod",
		"pyproject.toml",
		"package.json",
		"pubspec.yaml",
		"analysis_options.yaml",
		"pnpm-lock.yaml",
		"uv.lock",
		"ansible.cfg",
		"site.yml",
		"playbook.yml",
		"requirements.yml",
		"requirements.yaml",
		".terraform-version",
		"main.tf",
		"providers.tf",
		"versions.tf",
		"terraform.tf",
		".metadata",
	}
	for _, marker := range markers {
		if fileExists(filepath.Join(dir, marker)) {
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
	return fileExists(filepath.Join(gitPath, "HEAD")) || fileExists(filepath.Join(gitPath, "config"))
}

func detectLanguage(root string) language {
	if warning := javascriptComponentWarning(root); warning != "" {
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}

	scores := map[language]int{
		langTypeScript: 0,
		langPython:     0,
		langGo:         0,
		langAnsible:    0,
		langTerraform:  0,
		langDart:       0,
		langDocker:     0,
	}

	applyMarkerScores(root, scores)
	applyConfigScores(root, scores)

	best := language("")
	bestScore := 0
	tie := false
	for _, candidate := range supportedLanguages {
		score := scores[candidate]
		if score > bestScore {
			best = candidate
			bestScore = score
			tie = false
			continue
		}
		if score == bestScore && score > 0 {
			tie = true
		}
	}

	if bestScore == 0 || tie {
		return ""
	}
	return best
}

func applyMarkerScores(root string, scores map[language]int) {
	if fileExists(filepath.Join(root, "go.mod")) {
		scores[langGo] += 10
	}
	if fileExists(filepath.Join(root, "pyproject.toml")) || fileExists(filepath.Join(root, "requirements.txt")) || fileExists(filepath.Join(root, "uv.lock")) {
		scores[langPython] += 10
	}
	if fileExists(filepath.Join(root, "tsconfig.json")) {
		scores[langTypeScript] += 10
	}
	if fileExists(filepath.Join(root, "package.json")) {
		scores[langTypeScript] += 6
	}
	if fileExists(filepath.Join(root, "ansible.cfg")) {
		scores[langAnsible] += 10
	}
	if fileExists(filepath.Join(root, "site.yml")) || fileExists(filepath.Join(root, "playbook.yml")) {
		scores[langAnsible] += 8
	}
	if fileExists(filepath.Join(root, "requirements.yml")) {
		scores[langAnsible] += 6
	}
	if fileExists(filepath.Join(root, "requirements.yaml")) {
		scores[langAnsible] += 6
	}
	if fileExists(filepath.Join(root, ".terraform-version")) {
		scores[langTerraform] += 10
	}
	if fileExists(filepath.Join(root, "versions.tf")) || fileExists(filepath.Join(root, "providers.tf")) {
		scores[langTerraform] += 8
	}
	if fileExists(filepath.Join(root, "main.tf")) || fileExists(filepath.Join(root, "terraform.tf")) {
		scores[langTerraform] += 6
	}
	if isFlutterDartProfileDir(root) {
		scores[langDart] += 10
	}
	if fileExists(filepath.Join(root, "analysis_options.yaml")) {
		scores[langDart] += 4
	}
	if fileExists(filepath.Join(root, ".metadata")) {
		scores[langDart] += 4
	}
	hasDockerfile := hasDockerfileMarker(root)
	if hasDockerfile {
		scores[langDocker] += 5
	}
	if fileExists(filepath.Join(root, "compose.yaml")) || fileExists(filepath.Join(root, "compose.yml")) || fileExists(filepath.Join(root, "docker-compose.yaml")) || fileExists(filepath.Join(root, "docker-compose.yml")) {
		hasOtherLanguageScore := false
		for lang, score := range scores {
			if lang != langDocker && score > 0 {
				hasOtherLanguageScore = true
				break
			}
		}
		if hasDockerfile || !hasOtherLanguageScore {
			scores[langDocker] += 3
		}
	}
}

func hasDockerfileMarker(root string) bool {
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if isDockerfileMarkerName(entry.Name()) {
			return true
		}
	}
	return false
}

func isDockerfileMarkerName(name string) bool {
	return name == "Dockerfile" ||
		name == "Containerfile" ||
		strings.HasPrefix(name, "Dockerfile.") ||
		strings.HasPrefix(name, "Containerfile.")
}

func applyConfigScores(root string, scores map[language]int) {
	if fileExists(filepath.Join(root, ".rulesrc.go.json")) {
		scores[langGo] += 20
	}
	if fileExists(filepath.Join(root, ".rulesrc.ansible.json")) {
		scores[langAnsible] += 20
	}
	if fileExists(filepath.Join(root, ".rulesrc.terraform.json")) {
		scores[langTerraform] += 20
	}
	if fileExists(filepath.Join(root, ".rulesrc.dart.json")) {
		scores[langDart] += 20
	}
	if fileExists(filepath.Join(root, ".rulesrc.docker.json")) {
		scores[langDocker] += 20
	}
	if fileExists(filepath.Join(root, ".rulesrc.python.json")) {
		scores[langPython] += 20
	}
	if fileExists(filepath.Join(root, ".rulesrc.ts.json")) || fileExists(filepath.Join(root, ".rulesrc.json")) {
		scores[langTypeScript] += 20
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

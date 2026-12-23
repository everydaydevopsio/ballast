# Ballast v6 agent-first workflow

## Scope and commands

`ballast setup` is the one-time **user** bootstrap. It detects installed Claude Code and Codex CLIs, installs the versioned portable SDLC bundle and management skill in their active user config directories, and registers `ballast mcp serve` as a user-scoped local stdio server through each provider's own CLI. It never installs rules into the current repository. `ballast setup --status` is read-only; `--target claude,codex` selects agents and `--no-mcp` leaves MCP registration for later. An existing `ballast` MCP entry with different settings is reported as a conflict and left alone. A failed step leaves prior successful steps in a recoverable state; rerun setup after fixing the cause.

MCP registration uses the absolute `ballast` launcher found on `PATH`, after verifying it resolves to the running binary. Use a stable installed launcher, such as the package manager's executable link, rather than invoking a versioned binary directly. This lets the provider follow package upgrades. If `ballast` on `PATH` is missing or points at a different release, setup reports an MCP failure and leaves the independently installed rules and skill available; fix `PATH` and rerun. `--no-mcp` is available when only the portable guidance is needed.

From an existing repository, ask the agent to **"setup Ballast in my repo"**. The installed skill directs it to inspect and plan through Ballast MCP, decide from actual repo evidence, apply authorized local changes, then audit and summarize. Repository rules instantiate the portable standards with concrete commands, security controls, acceptance evidence, and policy. A project without `.rulesrc.json` remains a valid generic software project. No project rule is inferred from a user-level reference alone.

Agent permissions still govern project writes. In a Codex workspace sandbox, MCP discovery and read-only tools can work while writes under the project's `.codex/` directory are denied. Ballast checks target write access before MCP apply, but a later backend write can still fail; inspect the resulting files before retrying. After authorization, use the provider's supported project write scope or the verified CLI install/upgrade command from the same repository. A CLI recovery success does not prove that MCP mutation worked, and provider rule loading requires a fresh session.

| Command | Scope | Role in v6 |
| --- | --- | --- |
| `ballast setup`, `setup --status` | User | Bootstrap/update; inspect configuration |
| `ballast mcp serve` | Local stdio | Agent tool endpoint; stdout is JSON-RPC only |
| `ballast install` | Repository | Script and recovery path for concrete rules/config |
| `ballast doctor` | Repository plus read-only user status | Inspect backend/config state; `--fix` repairs project tooling |
| `ballast upgrade --patch` | Repository | Move config and generated files to the running wrapper version |
| `ballast update` | Wrapper binary | Homebrew update, distinct from repository upgrade |
| `ballast install-cli` | Repository local tools | Repair backend executables only |
| `ballast setup-dev` | Repository development environment | Prepare project toolchain; distinct from user bootstrap |
| `ballast user-rules`, `ballast user-skill` | User | Compatible narrow install/status/remove recovery commands |

Existing v5 `user-skill` and `user-rules` commands remain supported for automation and dotfiles PR #3. That PR's call to `ballast user-rules install` continues to work; after installing v6, `ballast setup` adds the management skill and MCP entry. The old dotfiles handoff must remain readable until user-space migration has run. Do not use `setup-dev` as a replacement for `setup` or infer that `update` changes project rules.

For scoped user-space cleanup, use `ballast user-rules remove --target codex` or `--target claude` after a correspondingly scoped setup. The shared bundle is removed only when no other provider reference is known or suspected; an unrelated provider instruction file is preserved.

The v6 management skill carries a content checksum. Setup preserves an edited skill and any older marker-only skill whose content cannot be verified; it reports the conflict while continuing the independent MCP registration step. Review that file before explicitly replacing it with `ballast user-skill install --force`. Removal also retains unverified or edited skills, so uninstall cannot erase custom content.

## MCP tools and boundaries

All tools take an absolute software project root. A nested path, relative path, or path without a repository/language marker is refused. The server exposes no arbitrary file read/write, shell, network, credential, or telemetry tool.

| Tool | Effect |
| --- | --- |
| `ballast_inspect` | Read config, detected language profiles and presence of target surfaces |
| `ballast_status` | Read a concise local project config and version status |
| `ballast_plan` | Read-only suggested install or upgrade and decision points |
| `ballast_audit` | Run the existing read-only SDLC/security mapping audit; reports unknown provider compliance |
| `ballast_apply` | Call existing wrapper `install` or `upgrade --patch` with validated args; requires `confirm=true`, and `allowExisting=true` for an explicit patch of existing project files |

When selecting `github-pr-review-cycle`, provide `codeReviewer` explicitly unless the project already records one. Ballast never infers a reviewer. Configuring an additional target retains existing targets. A managed upgrade uses saved configuration even when repository discovery reaches its scan bound; inspect and plan disclose incomplete discovery. Repository repair and upgrade install only backends selected by the saved languages, while an unconfigured `doctor --fix` remains an all-backend recovery command.

In MCP install/configure requests, omit `agents` or `skills` to use Ballast's defaults or saved choices. A fresh skill-only install can send `agents: []` with at least one named skill. The current installer cannot represent an empty skill selection, and configure cannot clear saved agents, so MCP rejects those requests rather than silently restoring defaults. MCP also rejects `all` sentinels; name each desired rule or skill and select `codeReviewer` explicitly for the review skill. The CLI remains available for narrow automation or recovery.

Codex gives `AGENTS.override.md` precedence over `AGENTS.md`. If a nonempty override omits the shared Ballast reference, `ballast setup` and `setup --status` report the reference as shadowed and preserve the override for manual integration. A managed reference in `AGENTS.md` alone is not evidence that Codex loaded the rules.

MCP audit omits provider config paths before formatting its response. For a shareable CLI audit, use `ballast user-rules audit --no-provider-paths`; local `ballast user-rules audit` retains paths for diagnosis. Both modes are read only and report configuration evidence separately from observed provider behavior.

`ballast_apply` rejects symlinks in managed project surfaces and accepts no arbitrary shell command. The `confirm` argument records the agent's claim of user or policy authorization; the provider's tool permission prompt and the user's instructions remain the real approval boundary. The tool does not merge, push, deploy, publish, or install user configuration. It does not return subprocess logs on failure, reducing accidental disclosure; the user can run the reported CLI command locally for details. A successful command still needs `ballast_inspect`, `ballast_audit`, repository tests, and review of the diff. Dependency installation by the CLI can contact configured package registries and execute their scripts; no Ballast tool sends project content or telemetry to Ballast.

## Migration and verification

For repository writes, an existing target rule directory, skill directory, or manifest requires an explicit patch decision. The preflight rejects symlinked `.gitignore`, rule/config surfaces, and backend directory roots while allowing normal package-manager executable links inside installed backend environments. MCP subprocess output is capped during capture, and timeout cancellation stops child installers.

1. Upgrade the wrapper to v6 by the documented package workflow, then run `ballast setup` in a trusted local shell. It preserves surrounding user instructions and existing unrelated MCP entries. Repeated setup refreshes owned content. It reports conflicts instead of replacing a different `ballast` MCP command.
2. Restart each provider. `ballast setup --status`, `claude mcp get ballast`, and `codex mcp get ballast --json` can verify configuration, but cannot prove a model loaded the core or a stage file. Verify that in a fresh authenticated agent session before claiming observed compliance.
3. In a repository, use the agent skill and MCP tools; inspect the diff and run the project checks. `ballast user-rules audit` and `ballast-audit` distinguish configured files from observed behavior. Missing or invalid targets in `.rulesrc.json` are unknown, not fabricated gaps.
4. For rollback, `claude mcp remove ballast --scope user` or `codex mcp remove ballast` removes the provider MCP entry when it is the Ballast entry. `ballast user-skill remove` and `ballast user-rules remove` remove Ballast-managed user files and marked references; the shared rules bundle is retained if another or unverified provider home may still use it. Existing repository changes are reviewed and reverted through normal Git workflow, not by deleting arbitrary files.

Provider-specific loading and MCP config were checked against the [Claude MCP documentation](https://code.claude.com/docs/en/mcp) and [Codex MCP documentation](https://developers.openai.com/codex/mcp), then checked with the installed provider CLIs in disposable homes. Claude stores user-scoped MCP entries in `.claude.json` under `CLAUDE_CONFIG_DIR` when set; Codex stores them in `CODEX_HOME/config.toml`. Claude and Codex accepted a local stdio entry whose command path contains spaces. Provider authentication and a live model session are separate checks.

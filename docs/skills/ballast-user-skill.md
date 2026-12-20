# `ballast` user skill

The `ballast` user skill lets Claude Code and Codex install, manage, and health-check Ballast in any repository you open, including repositories that do not use Ballast yet. It is installed once per user, not per repository, and ships inside the `ballast` CLI. In v6 it directs the agent to Ballast's local stdio MCP tools first; the CLI remains the automation and recovery path.

## Install

```bash
ballast setup
ballast setup --status
```

This writes:

| Agent | Path | Override |
| --- | --- | --- |
| Claude Code | `~/.claude/skills/ballast/SKILL.md` | `$CLAUDE_CONFIG_DIR/skills/ballast/SKILL.md` |
| Codex | `~/.codex/skills/ballast/SKILL.md` | `$CODEX_HOME/skills/ballast/SKILL.md` |

Setup also installs the portable user SDLC bundle and registers `ballast mcp serve` through each provider's user-scoped MCP mechanism. Restart the agent to load the skill, rules, and MCP tools. Use `ballast setup --target claude` or `--target codex` for one agent. An existing unrelated or conflicting MCP entry is preserved and reported.

## Use

Ask in plain language, or invoke `/ballast` in Claude Code:

```text
Install ballast in this repo.
Do a ballast health check on this repo.
Is this repo following its ballast rules? Suggest fixes to ballast to make it better.
Upgrade ballast and add the cursor target.
```

The skill routes each request to one of four workflows. It prefers `ballast_inspect` / `ballast_plan` before any repository change, `ballast_apply` for authorized changes, and `ballast_audit` afterward. When MCP is unavailable, its CLI fallback follows the same inspect, plan, apply, audit sequence:

Repository setup also assesses each portable security topic against actual project evidence. An authorized agent can add or update project-owned `SECURITY.md` with concise, concrete controls and justified non-applicability, while preserving custom text. A partial security audit remains an open gap; a configured Ballast rule is not proof that project controls or tests passed. If file editing is unavailable or a material choice is unknown, the agent reports the exact gap instead of claiming a fully verified installation.
Keep durable security guidance to stable project facts and commands. Report a check as passed only after observing its result; do not write an unrun test outcome into `SECURITY.md`.

```mermaid
flowchart LR
  P[Inspect repository and existing Ballast state] --> I[1. Plan a narrow install]
  P --> M[2. Manage]
  P --> H[3. Health check]
  I -->|offer| H
  H -->|repo fails a rule| F[Fix the repository]
  H -->|rule does not fit the repo| B[4. Improve Ballast]
  B --> D[Deduplicate against existing issues]
  D --> S[Sanitized drafts, filed only on approval]
```

1. **Install** selects the active target and narrow rules and skills from actual repository evidence. A GitHub remote alone does not select GitHub Issues; absent concrete tracker evidence, use `taskSystem: none`. Preserve saved deployment and reviewer choices and leave them unconfigured when there is no project evidence. The CLI fallback uses explicit flags with `ballast install ... --yes --patch` only after reviewing existing surfaces, then verifies the config diff, generated files, security controls, and applicable tests. `--all` is an explicit opt-in, not the default.
2. **Manage** covers `doctor`, `upgrade --patch`, `--refresh-config`, and adding or removing targets, agents, skills, and languages. It inspects and plans first, preserves customized config and files, then checks `.rulesrc.json` was not silently rewritten.
3. **Health check** checks the Ballast installation itself (version drift, hand-edited generated files, and all read-only `ballast-audit` checks when installed), then checks the repository against the requirements in each installed rule. Every requirement is marked **pass**, **fail**, **rule mismatch**, or **n/a**. A configured rule is not proof of observed compliance.
4. **Improve Ballast** turns rule mismatches and CLI errors into deduplicated, sanitized issue drafts for `everydaydevopsio/ballast`. Nothing is filed without your approval, and drafts never name private repositories or include proprietary code.

## Manage

```bash
ballast setup --status       # rules, skill, and MCP status per detected agent
ballast setup                # refresh after `ballast update`
ballast user-skill status    # narrow recovery: skill version per agent
ballast user-skill install   # narrow recovery: skill only
ballast user-skill remove    # remove the Ballast-managed copies
```

`ballast doctor` also prints a `User skill (ballast):` section with the same per-agent status, followed by the exact command to run:

```
User skill (ballast):
- claude: installed 5.22.3 (outdated, running 5.23.0) (~/.claude/skills/ballast/SKILL.md)
- codex: not installed (~/.codex/skills/ballast/SKILL.md)
Install the ballast user skill: ballast user-skill install --target codex
Update the ballast user skill: ballast user-skill install --target claude
```

The section is informational: `doctor --fix` does not write to your agent config. Audits are read only and report any install or update commands as remediation for a person or authorized agent to review.

The installed file carries a version marker and a SHA-256 checksum. `install` verifies both before replacing a managed skill. Edited, legacy marker-only, or unrelated files are preserved and require review before `ballast user-skill install --force`; use that override only after checking the existing content. `remove` deletes only a verified managed `SKILL.md`; handle preserved files manually if removal is intended. Other files in the skill directory remain. A copy newer than the running CLI is reported as `newer than running` and never gets an update hint, and `install` refuses to replace it unless you pass `--force`, so an older wrapper cannot downgrade it by accident. Writes go to a temporary file that is renamed into place, so a failed install leaves the previous skill intact.

## Relationship to repository skills

| | `ballast` user skill | `ballast-audit`, `ballast-project-maintenance` |
| --- | --- | --- |
| Installed by | `ballast setup` (`user-skill` is the recovery command) | `ballast install --skill ...` |
| Scope | every repository for the user | one repository, committed |
| Works before Ballast is installed | yes | no |
| Covers | install, manage, rule compliance, upstream feedback | audit and repair of an existing installation |

The user skill delegates to `ballast-audit` during a health check when the repository has it, including its setup and skill-integrity checks. A health check is report-only: any `ballast user-skill install` command is listed as reviewed remediation rather than executed.

## Source

The skill lives at [`cli/ballast/userskills/ballast/SKILL.md`](../../cli/ballast/userskills/ballast/SKILL.md) and is embedded into the wrapper binary at build time. It is not part of the per-repository skill registries, and no language backend installs it.

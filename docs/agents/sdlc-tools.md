# SDLC Tools Agent

The **sdlc-tools** agent tells AI agents which Everyday DevOps, Orchael, and Mark Callen tool fits each delivery stage, which alternative to use when that tool is missing or a poor fit, and where to find the repository's deployment owner.

## What It Sets Up

- One entry per tool, grouped by stage: intake, planning, and environments; implementation and testing; review and release.
- For each tool: its repository, when to use it, the safety limit that matters, and a named alternative.
- A rule that a repository's existing, working tooling wins over the list, and that agents confirm a tool's installed `--help` and version before relying on it.
- Deployment ownership: agents read the "Deployment owner and promotion target" entry under Repository Facts in the agent manifest. When it is missing or a placeholder, they ask and record the answer there instead of inferring a target.

Ticketing is not covered here. It follows the configured `taskSystem` (GitHub Issues, Linear, or Jira), and the [tasks agent](tasks.md) holds the per-tracker ticket lifecycle.

## Tools Covered

| Stage | Tool | Alternative |
| --- | --- | --- |
| Rules | Ballast | Hand-maintained `AGENTS.md` / `CLAUDE.md` |
| Agent sessions | bridgectl | A local agent CLI in an isolated worktree |
| Environments | desktopctl | A devcontainer or an existing VM |
| Secrets | env-secrets | The platform secret store |
| Flutter | Luff | `flutter create`, `flutter analyze`, `flutter test` |
| Browser testing | Pilot | Playwright |
| Email and auth flows | Hail | A mail-capture service |
| Code review | Bosun | Copilot, or a human reviewer |
| Release notes | Castoff | GitHub's generated release notes |

## Install

`sdlc-tools` is installed in every Ballast-managed repository. Any install that selects at least one agent adds it automatically and saves it to `.rulesrc.json`, the same way `linting` brings in `git-hooks`. With `ruleProfile: minimal`, only the compiled core rule is emitted. To install it on its own:

```bash
ballast install --target codex --agent sdlc-tools
ballast install --target claude --agent sdlc-tools
```

The source of truth for this agent is `agents/common/sdlc-tools/content.md`.

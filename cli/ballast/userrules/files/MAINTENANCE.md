# Maintaining the shared rules

Ballast owns the portable source files bundled with `ballast user-rules`. The installer copies them to a stable user data directory, records the Ballast version in each file, and adds a small provider entry point. Run `ballast user-rules status` to inspect the installation, `ballast user-rules install` after a Ballast upgrade, or `ballast user-rules remove` to remove only Ballast-owned content.

Codex loads its global `AGENTS.md` from `CODEX_HOME` (default `~/.codex`). Its entry point explicitly tells Codex to read the installed core because Markdown links and Claude imports do not expand in Codex. Claude loads `CLAUDE.md` from `CLAUDE_CONFIG_DIR` (default `~/.claude`); its entry point uses Claude's `@` import syntax to load the same core. Both providers need a new session after an update. Check the loaded instructions in a fresh session when validating a provider, since an installed file alone does not prove loading.

Keep the shared core applicable to a generic software project. Detect Ballast rules, tools, ticket systems, and telemetry only when the project supplies them. Repository instructions and explicit user requests can refine these defaults. Do not copy private transcripts, secrets, or raw telemetry into these rules. Distilled findings can inform a narrow rule change only when evidence and a success criterion are recorded.

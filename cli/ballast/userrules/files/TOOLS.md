# Runtime and tool discovery

Read when selecting or installing a runtime, package manager, CLI, or dependency. These are preferences for new work, not host assumptions or reasons to replace a working project setup.

1. Inspect the repo's `packageManager`, lockfile, `.nvmrc`, `go.mod`/`toolchain`, Python configuration and lockfile, Terraform constraints, Flutter config, setup scripts, and CI pins. Use their compatible versions and commands. Preserve existing npm, Yarn, Bun, pnpm, pip, uv, Go, or other choices.
2. Detect OS and executable availability with `uname -s`, `command -v`, and `<tool> --version`/`--help`. Use full executable names in scripts and noninteractive jobs; shell aliases such as `k`, `dc`, and `tf` may not load. Do not assume fixed Homebrew, Flutter, Go, or user-home paths.
3. For a new project without an established toolchain, choose maintained tools compatible with its language and deployment targets, then record the choice. For an existing project, use its pinned toolchains. Avoid host-wide upgrades and unpinned one-shot downloads as routine setup.
4. For infrastructure, follow the repository's provider, environment, identity, and deployment rules. Verify the relevant remote target before acting; render, lint, and plan where the project supports those checks before any authorized apply. Local checks are separate from production proof.
5. For secrets, use project-approved stores and short-lived identities. Do not use shell `eval` or examples containing values. An ignored file may be required by a repo; restrict permissions and do not commit it.
6. When Ballast is present and relevant, inspect `.rulesrc.json` and `ballast --help` before `doctor`, `setup-dev`, or refresh. Preserve managed regions and repository customizations.

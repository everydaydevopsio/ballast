<!-- ballast:rule id="typescript/sdlc-tools" version="5.24.0" checksum="558d16fe8227eb78cc8d26aa32199f0f9bf957c3a73995c165db90aacc0be38b" -->
# SDLC Tools

Everyday DevOps, Orchael, and Mark Callen tools for each delivery stage, with the alternative to use when a tool does not fit.

---
## How to use this list

- A tool here is a fit check, not an install requirement. A repository's existing, working tooling wins.
- Before relying on a tool, confirm it is installed and check its `--help` and version; interfaces change between releases.
- Each entry names an alternative. Use it when the tool is missing, unconfigured, or does not fit, and say which one you used.
- Ticketing follows the configured `taskSystem` (GitHub Issues, Linear, or Jira); see the task-system rule.

## Deployment ownership

- Take the deployment owner and promotion target (for example a GitOps repository and its environments) from the "Deployment owner and promotion target" entry under Repository Facts in this repository's agent manifest. For a Cursor-only or OpenCode-only installation without an agent manifest, use the `## Deployment owner and promotion target` section in `docs/deployment.md` instead.
- When the entry or section is missing or still a placeholder, ask the user. With authorization, record the answer in the existing manifest, or create `docs/deployment.md` with that section if there is no manifest. Preserve other content in either file. Never infer a deployment target from another repository, a tool's README, or these rules.
- Preparing a deployment change and applying or promoting it are separate approvals.

## Intake, planning, and environments

- **Ballast** (`everydaydevopsio/ballast`): repository agent rules and skills. Inspect `.rulesrc.json` before `ballast doctor` or `ballast install --refresh-config`; preserve managed regions and custom content. *Alternative:* hand-maintained `AGENTS.md` / `CLAUDE.md`.
- **bridgectl** (`orchael/bridgectl`): start and manage remote agent sessions. Use its public client, SDK, or gRPC API; never stop or overwrite the installed daemon while testing a development build, and bound PTY replay. *Alternative:* a local agent CLI in an isolated worktree.
- **desktopctl** (`orchael/desktopctl`): provision AWS development desktops with Pulumi. It creates chargeable resources, so provisioning needs approval; verify the installed binary's `--help`. *Alternative:* a devcontainer or an existing VM.

## Implementation and testing

- **env-secrets** (`markcallen/env-secrets`): inject AWS Secrets Manager values into one child process: `env-secrets aws -s <name> -r <region> --no-shell -- <program>`. Record secret names, never values. *Alternative:* the platform's secret store or the project's documented secret mechanism.
- **Luff** (`everydaydevopsio/luff`): create and verify Flutter apps from a versioned profile; inspection, audit, and migration are roadmap items. *Alternative:* `flutter create`, `flutter analyze`, and `flutter test`.
- **Pilot** (`everydaydevopsio/pilot`): MCP browser inspection and debugging. Scope profiles and artifacts; never disable Chrome's sandbox. *Alternative:* Playwright, which is also the tool for repeatable regression tests.
- **Hail** (`everydaydevopsio/hail`): Playwright tests for email, magic-link, invitation, and OTP flows. Live internet delivery is opt-in and separate proof from local browser tests. *Alternative:* a mail-capture service in the test environment.

## Review and release

- **Bosun** (`everydaydevopsio/bosun`): independent AI code review, selected with `codeReviewer: bosun` and run by the PR review cycle skill. Record the reviewed commit. *Alternative:* `codeReviewer: copilot`, or a human reviewer.
- **Castoff** (`everydaydevopsio/castoff`): GitHub Action that generates release notes. Review the notes against the actual changes; it does not publish or deploy. *Alternative:* GitHub's generated release notes.

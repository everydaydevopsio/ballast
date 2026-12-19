# Product Requirements

## Repository Default Automated Reviewer

### Problem

The repository supports both Copilot and Bosun through its generic PR review cycle, but the saved repository configuration currently selects Copilot. That makes the review cycle differ from this repository's intended Bosun workflow.

### Requirements

1. The repository's `.rulesrc.json` must select `bosun` as `codeReviewer` so agents using the generic PR review cycle follow the Bosun review process by default.
2. The default must use the existing Bosun workflow: wait for review output on the current PR head, handle findings, and check required actions before merge.

### Acceptance Criteria

1. `.rulesrc.json` contains `"codeReviewer": "bosun"`.
2. The existing `github-pr-review-cycle` guidance documents the Bosun path and does not require a Copilot reviewer request for this repository.

## OpenCode First-Class Target Support

### Problem

OpenCode must remain a first-class Ballast target with parity across CLI target selection, saved configuration, generated artifacts, cleanup flows, documentation, and CI validation. Regressions in target-specific paths can leave stale `.opencode/` rules or make OpenCode behave differently from Cursor, Claude Code, Codex, and Gemini.

### Requirements

1. Ballast must accept `opencode` anywhere targets are listed or validated, including install commands, saved `.rulesrc.json` configuration, add/remove target flows, help text, and error messaging.
2. `ballast install --target opencode` must generate OpenCode rules and skills in canonical `.opencode/` locations using the same source `agents/` and `skills/` content as other supported targets.
3. OpenCode cleanup and refresh flows must remove only Ballast-managed `.opencode/` rules and skills for removed selections while preserving unrelated targets.
4. Automated tests and smoke checks must cover OpenCode install, config persistence, idempotent reinstall behavior, remove-target cleanup, and cross-language target parity.
5. Documentation and examples must list OpenCode consistently as a supported target.

### Acceptance Criteria

1. `opencode` is included in wrapper, TypeScript, Python, and Go target allowlists and target-related help text.
2. OpenCode installs write rules under `.opencode/` and skills under `.opencode/skills/`.
3. Removing `opencode` from an existing install deletes managed `.opencode/` language rules and skills while leaving other target artifacts intact.
4. CI smoke coverage includes OpenCode in examples, config persistence, monorepo target parity, and cross-language validation paths.
5. README and reference docs list OpenCode as a supported first-class target and document its output paths.

## GitHub PR Copilot Review Cycle Skill

### Problem

Agents repeatedly need to create pull requests, request GitHub Copilot review, triage Copilot comments, decide whether comments require human input, fix actionable feedback, push updates, and repeat the review loop. Without a dedicated skill, agents often request Copilot incorrectly or silently ignore comments, leaving PRs in an unclear review state.

### Requirements

1. Ballast must distribute a `github-pr-copilot-cycle` common skill for PR creation and bounded Copilot review loops.
2. The skill must use the documented GitHub CLI reviewer syntax for Copilot: `gh pr create --reviewer "@copilot"` and `gh pr edit <pr-number> --add-reviewer "@copilot"`.
3. The skill must explicitly prohibit common incorrect Copilot request paths such as assigning Copilot, using Copilot bot logins as reviewers, or using requested-reviewer API calls as substitutes for the documented CLI flow.
4. The skill must gather unresolved Copilot review threads and score each comment for no action, direct fix, fix with validation, or human input required.
5. The skill must require a reply on every Copilot comment, including comments that are ignored or require human input.
6. The skill must cap Copilot review iterations at three cycles unless all unresolved Copilot comments are handled earlier.
7. The skill must be installable through Codex and Claude target outputs and through all language package skill registries.

### Acceptance Criteria

1. `github-pr-copilot-cycle` is listed in the saved skill config and all package skill registries.
2. Generated Codex and Claude skill outputs exist for `github-pr-copilot-cycle`.
3. The skill text includes the documented `@copilot` reviewer commands and forbids assignee/bot/API substitutes.
4. The skill text requires replying to every Copilot comment before resolving or stopping.
5. Tests cover skill registration and skill content loading.
6. Smoke checks that validate `--all-skills` include `github-pr-copilot-cycle`.

## Dart Flutter Mobile App Language Support

### Problem

Ballast supports TypeScript, Python, Go, Ansible, and Terraform language profiles, but Flutter mobile applications use Dart and are not detected or given Dart/Flutter-specific linting, logging, testing, and hook guidance. Flutter app repositories such as `sujiko` expose stable markers through `pubspec.yaml`, `.metadata`, `analysis_options.yaml`, `lib/`, `test/`, and `integration_test/`, and agents need generated rules that reflect current Flutter mobile practices instead of generic TypeScript or Go guidance.

### Requirements

1. Ballast must support `dart` as a configured language profile for Flutter mobile app repositories.
2. Project-root detection must recognize Flutter/Dart projects using stable Flutter markers such as `pubspec.yaml`, `.metadata`, and `analysis_options.yaml`.
3. Monorepo profile detection must identify Flutter/Dart app directories and persist `languages` and `paths` for `dart`.
4. Wrapper installs for Dart profiles must dispatch to an existing backend capable of rendering Dart rule content.
5. Generated Dart linting guidance must prefer `analysis_options.yaml`, `flutter_lints`, `flutter analyze`, and `dart format --set-exit-if-changed`.
6. Generated Dart logging guidance must cover Flutter-appropriate logging through `dart:developer`, `package:logging`, and production-safe forwarding to crash or observability tooling without leaking secrets.
7. Generated Dart testing guidance must cover unit, widget, and integration tests with `flutter_test`, `test`, and `integration_test`, including mobile emulator/device placement for slower checks.
8. Generated Dart git-hook guidance must use `pre-commit` and run fast format/analyze checks before commit, with Flutter tests on pre-push or CI.

### Acceptance Criteria

1. Given a Flutter app containing `pubspec.yaml`, `analysis_options.yaml`, and `.metadata`, Ballast resolves the project root to that app directory.
2. Given a monorepo with a Flutter app under a subdirectory, wrapper profile detection returns a `dart` profile with the app path.
3. Given `ballast --language dart install --target codex --agent linting --yes`, generated Dart linting rules are written under Dart-prefixed rule names.
4. Generated Dart rules mention `flutter_lints`, `flutter analyze`, `dart format --set-exit-if-changed`, `dart:developer`, `package:logging`, `flutter_test`, and `integration_test`.
5. Wrapper install-cli/backend routing supports Dart without requiring a separate Dart backend package.

## Generated Rule Activation Clarity

### Problem

Ballast common rules can be installed in Go, Python, Terraform, Ansible, or mixed-language repositories, but some generated common guidance still frames CI/CD, local development, and observability as TypeScript/JavaScript-only. Publishing rules can also be generated as a broad pack even when `.rulesrc.json` sets `deploymentModel: "none"`, which makes deploy-on-main web/API templates look mandatory. The tasks install flow asks operators for a task system including `none`, but the config model and generated task-system rule must make that no-tracker mode explicit.

### Requirements

1. Common CI/CD, local-dev, and observability rule sources must use language-neutral framing.
2. Language-specific examples in common rules must be labeled as examples or ecosystem-specific guidance.
3. Generated web/API publishing rules must distinguish active deployment models from `deploymentModel: none`.
4. With `deploymentModel: none`, generated web/API publishing content must not require deploy-on-main workflows or deployment-state updates.
5. Ballast must support `taskSystem: none` as a valid configured value for repositories that do not use a durable issue tracker.
6. With `taskSystem: none`, generated task-system rules must clearly state that no external task system is configured and that issue/ticket creation guidance is conditional.

### Acceptance Criteria

1. Generated common CI/CD, local-dev, and observability rules no longer describe themselves as TypeScript/JavaScript-only.
2. Generated publishing web/API rules with `deploymentModel: none` contain explicit inactive-deployment guidance.
3. Generated publishing web/API rules with `deploymentModel: none` do not say every merge to `main` deploys as a mandatory rule.
4. `TASK_SYSTEMS` accepts `none`, config load/save preserves it, and invalid values remain ignored or rejected.
5. Generated task-system content with `taskSystem: none` contains no `{{taskSystem}}` placeholder and does not require MCP setup or issue creation.
6. Tests cover the language-neutral common wording, inactive deployment guidance, and `taskSystem: none` rendering.

## Consolidated CI Workflow

### Problem

Ballast's primary pull-request validation is split across separate lint, test, and language-pack workflows. Contributors need one canonical CI entry point that shows the full merge validation contract while still running independent language lanes in parallel.

### Requirements

1. The repository must use `.github/workflows/ci.yml` as the primary CI workflow for pull requests and pushes to `main`.
2. The CI workflow must include a workflow-level `concurrency` block that cancels superseded runs for the same workflow and ref.
3. The CI workflow must preserve TypeScript lint, format, test, and coverage validation, including Node 22 and Node 24 test runs for supported runtime compatibility.
4. The CI workflow must preserve Python lint, format, test, coverage, and package import validation.
5. The CI workflow must preserve Go package and wrapper CLI lint, vet, tidy, test, coverage, and build validation.
6. Independent language and package lanes must run in parallel wherever practical.
7. Superseded primary CI workflow files must be removed or reduced to non-overlapping helpers so `ci.yml` is the clear contributor-facing CI contract.
8. README badges must point at the canonical CI workflow instead of retired lint or test workflows.

### Acceptance Criteria

1. `.github/workflows/ci.yml` exists and triggers on `pull_request` and pushes to `main`.
2. `ci.yml` includes `concurrency.group: ${{ github.workflow }}-${{ github.ref }}` and `cancel-in-progress: true`.
3. `ci.yml` contains separate parallel jobs for TypeScript, Python, Go package, and wrapper CLI validation.
4. TypeScript tests run against Node 22 and Node 24, and TypeScript coverage is uploaded to Codecov.
5. Python and Go coverage outputs are uploaded to Codecov.
6. Python package import checks, Go language-pack builds, and wrapper CLI builds remain represented in CI.
7. `.github/workflows/lint.yaml`, `.github/workflows/test.yml`, and `.github/workflows/language-packs.yml` are removed because their coverage is represented in `ci.yml`.
8. The README CI badge references `.github/workflows/ci.yml`.

## Terraform Rule Best-Practices Alignment

### Problem

Ballast's Terraform linting and testing rules still describe an older validation baseline centered on `tfsec` and Terratest as optional add-ons. Terraform 1.6+ ships native tests, TFLint uses explicit provider/plugin configuration, tfsec has moved under Trivy, and many teams now need OpenTofu-compatible command guidance. Agents need generated Terraform rules that reflect those current practices without losing the conservative validation path for infrastructure changes.

### Requirements

1. Terraform linting guidance must keep `terraform fmt -check -recursive`, `terraform init -backend=false`, `terraform validate`, and recursive `tflint` as the baseline local and CI validation path.
2. Terraform version guidance must keep `.terraform-version`/`tfenv` as the default Ballast path while allowing teams already standardized on `asdf` or `mise` to use those managers consistently.
3. TFLint guidance must require `.tflint.hcl` plugin blocks for the active providers and `tflint --init` before recursive linting.
4. Security scanning guidance must prefer `trivy config` for new work and describe `tfsec` as legacy-compatible because tfsec is now part of Trivy.
5. Terraform testing guidance must document native `terraform test` for Terraform 1.6+ module assertions and Terratest for Go-backed or live integration tests.
6. CI guidance for Terraform validation must include GitHub Actions `concurrency`, PR-time validation, plan/apply separation, and optional orchestration through Atlantis, Terraform Cloud, HCP Terraform, or OpenTofu-compatible platforms.
7. OpenTofu guidance must acknowledge `tofu` as a compatible alternative when the repository standardizes on it, including `tofu fmt`, `tofu init -backend=false`, `tofu validate`, and `tofu test` equivalents.
8. Terraform repo-layout guidance must prefer readable root files and independently testable modules without forcing a one-size-fits-all file split.

### Acceptance Criteria

1. Generated Terraform linting rules mention `trivy config` as the preferred new security scanner and `tfsec` as legacy-compatible.
2. Generated Terraform linting rules require `.tflint.hcl` plugin blocks and `tflint --init` before recursive linting.
3. Generated Terraform testing rules document native `terraform test` for Terraform 1.6+ and Terratest for Go-backed/live integration coverage.
4. Generated Terraform testing rules include a GitHub Actions `concurrency` block and state that PR validation is separate from merge-gated apply workflows.
5. Generated Terraform rules acknowledge OpenTofu command equivalents where relevant.
6. Backend git-hook guidance no longer presents `tfsec` as the only Terraform security scanner.

## Ballast Local State Bootstrap And Repair

### Problem

Ballast stores project-local backend CLIs under `.ballast/`, but the product contract does not clearly say whether that directory is required source state, generated state, or disposable cache state. Operators and AI agents need deterministic behavior when `.ballast/` is absent or incomplete so they can inspect, initialize, and repair a Ballast-managed repository without guessing.

### Requirements

1. `.ballast/` must be treated as generated, repository-local tool state that is safe to recreate and should remain ignored by git.
2. `ballast install` must not require `.ballast/` to exist before installing agent rules or skills.
3. Wrapper backend dispatch must recreate missing local tool directories when it needs to install a backend CLI.
4. `ballast install-cli` must recreate `.ballast/bin` and `.ballast/tools` before installing backend CLIs.
5. `ballast doctor` must report whether `.ballast/`, `.ballast/bin`, and `.ballast/tools` exist.
6. `ballast doctor` must provide actionable remediation when `.ballast/` state is missing or incomplete.
7. `ballast doctor --fix` must recreate missing `.ballast/` directories through the same local CLI install path.
8. When `ballast install-cli` runs without an explicit `--version`, it must install backend CLIs matching the saved `.rulesrc.json` `ballastVersion` when present, instead of defaulting to the running wrapper version.
9. When the saved `.rulesrc.json` `ballastVersion` is newer than the running wrapper version, `ballast install-cli` must exit without installing backend CLIs and tell the operator to update Ballast.
10. Agent guidance must explain how to check and repair Ballast local state.
11. Ballast must ship a dedicated common skill for AI agents that covers Ballast-managed repository status, bootstrap, and repair workflows.
12. Documentation must describe the dedicated Ballast skill and how to install it.

### Acceptance Criteria

1. Given a repository without `.ballast/`, `ballast doctor` reports `.ballast: missing` and recommends `ballast install-cli` or `ballast doctor --fix`.
2. Given a repository with `.ballast/` but missing `.ballast/bin` or `.ballast/tools`, `ballast doctor` reports the incomplete state and recommends repair.
3. Given a repository without `.ballast/`, `ballast install-cli --language go --version <version>` creates `.ballast/bin` and `.ballast/tools` before running the install command.
4. Given a repository without `.ballast/`, `ballast doctor --fix` creates `.ballast/bin` and `.ballast/tools` before running backend install commands.
5. Given `.rulesrc.json` contains `ballastVersion: 5.12.0` and the running wrapper is newer, `ballast install-cli` installs backend CLIs at `5.12.0`.
6. Given `.rulesrc.json` contains a `ballastVersion` newer than the running wrapper, `ballast install-cli` exits non-zero, runs no backend installer, and tells the operator to update Ballast.
7. Generated local-dev guidance tells agents to use `ballast doctor` to inspect Ballast local state and `ballast doctor --fix` or `ballast install-cli` to repair it.
8. The new Ballast skill is available through `--skill ballast-project-maintenance` and `--all-skills`.
9. README and installation docs document `.ballast/` as generated local state and list the Ballast project maintenance skill.

## Agent Development Environment Bootstrap

### Problem

AI agents need a deterministic first command that prepares a repository for local development before they inspect, edit, or test code. Without a canonical bootstrap path, agents may miss prerequisite setup such as enabling Corepack for a declared Node package manager, which can leave commands like `pnpm` unavailable even when the repository clearly declares them.

### Requirements

1. The Ballast wrapper must expose a canonical `setup-dev` command for agent startup.
2. `setup-dev` must resolve the project root using the same root-detection behavior as other wrapper commands.
3. For Node repositories with a declared `packageManager`, `setup-dev` must enable Corepack before running package-manager installs when the declared manager is managed through Corepack.
4. `setup-dev` must install or verify dependencies using the detected repository package manager.
5. Missing prerequisite and command failure output must name the failed command and provide actionable remediation.
6. Repositories without recognized dependency manifests must be skipped with clear output instead of failing.
7. Agent local-development guidance must tell agents to run `ballast setup-dev` as their first startup step when Ballast is available.
8. Ballast must persist opinionated default developer tools per configured language in `.rulesrc.json` while allowing repositories to override each language's tool list.
9. `ballast doctor` and generated local-development guidance must make the configured language tools visible so agents and contributors prefer the repository policy over ad hoc tool choices.

### Acceptance Criteria

1. Given a repository with `package.json` declaring `packageManager: "pnpm@..."`, `ballast setup-dev` runs `corepack enable` before `pnpm install`.
2. Given a repository with npm lockfile/package-manager signals, `ballast setup-dev` runs `npm install` without requiring Corepack.
3. Given a repository without recognized dependency manifests, `ballast setup-dev` exits successfully and prints that no setup steps were detected.
4. Given a setup command failure, `ballast setup-dev` exits non-zero and prints the command that failed plus manual remediation guidance.
5. Wrapper tests cover Corepack/package-manager behavior and the no-op path.
6. Generated local-dev rule output references `ballast setup-dev` as the first agent startup step.
7. Given a saved `.rulesrc.json` without `tools`, Ballast defaults Python to `uv, pyenv` and TypeScript to `pnpm, corepack`, with documented defaults for Go, Terraform, Ansible, and Dart.
8. Given `.rulesrc.json` contains `tools.python`, Ballast preserves that override instead of replacing it with defaults.
9. Given `ballast doctor` runs with configured tools, the report prints a `tools` line grouped by language.

## Generated Rule Context Hygiene

### Problem

Ballast-generated rule files for persistent agent context have accumulated large generic playbooks and repeated examples. This creates avoidable context bloat for installed targets such as Codex, especially in the `local-dev`, `linting`, `logging`, and `testing` rule families. The source templates need explicit size and density constraints so future generated rules stay concise without editing checked-in installed rule snapshots by hand.

### Requirements

1. Canonical rule templates under repo-root `agents/` must prefer concise persistent guidance over long example-heavy walkthroughs.
2. Deep reference material should live in documentation or skills, while persistent rules keep only the minimum instructions needed to route the agent correctly.
3. Source template updates must flow through the existing package-content sync path so TypeScript, Python, and Go package payloads can be refreshed from the same canonical sources.
4. The change must not require manual edits to installed repository rule snapshots such as `.codex/rules/*`.
5. Automated tests must enforce size budgets for the worst persistent Codex rule offenders.
6. Package-content sync must delete stale mirrored files when source files are removed or renamed.
7. Root `.rulesrc.json` target policy must include every checked-in Ballast-managed target surface that the repo expects to keep refreshed.
8. Repository guidance must require PRs that change Ballast generator inputs or target policy to include regenerated local Ballast-managed `.claude` and `.codex` outputs.

### Acceptance Criteria

1. The generated Codex `local-dev-env` rule built from source templates is smaller than 6 KB while still mentioning `.nvmrc`, `docker-compose.local.yaml`, `Makefile`, and `make up-local`.
2. The generated Codex TypeScript `logging` rule built from source templates is smaller than 6 KB while still mentioning `pino-browser` and `/api/logs`.
3. The generated Codex TypeScript `testing` rule built from source templates is smaller than 6 KB.
4. The generated Codex TypeScript `linting` rule built from source templates is smaller than 5 KB.
5. The content sync workflow can refresh package template mirrors from the repo-root `agents/` and `skills/` sources without editing installed target rule directories directly.
6. Content sync deletes stale mirrored files when a source file is removed or renamed.
7. Root `.rulesrc.json` includes `claude` and `codex` so tracked generated artifacts for both targets can be refreshed by config-driven installs.
8. `AGENTS.md` documents that PRs touching Ballast generator inputs or target policy must include regenerated local `.claude` and `.codex` artifacts.

## Plan Lifecycle Rule Distribution

### Problem

Ballast has task-system and branch TODO guidance, but it does not distribute the Plan -> ADR lifecycle for non-trivial features. Agents in Ballast-managed repositories need installable guidance for when to create a plan, how to maintain it during implementation, and how to graduate completed plans into durable ADRs without duplicating `tasks/todo.md` behavior.

### Requirements

1. Ballast must distribute `plan-lifecycle` as a language-agnostic common agent rule alongside the existing task rules.
2. The plan-lifecycle rule must define when to create a plan, when to skip one, the expected `plans/`, `tasks/`, and `adr/` directory structure, and the required plan file naming convention.
3. The rule must include a plan template with status, branch, created date, related ADRs, problem, approach, files affected, phases, verification, rejected alternatives, open questions, and change log.
4. The rule must describe maintaining the plan during implementation, including checking off phases, updating the approach when it changes, committing plan updates with related code, reading the plan at session start, and routing out-of-scope work to the TODO rule.
5. The rule must define the graduation trigger and steps for turning a plan into an ADR, including checking `tasks/todo.md`, creating generic task-system work items for incomplete TODOs, assigning the next ADR number, creating the ADR, updating indexes, removing the plan, and committing the graduation.
6. The rule must include an ADR template and ADR management rules for status values, sequential numbering, one decision per ADR, and never deleting ADR history.
7. The rule must defer to the existing `tasks-todo` rule for `tasks/todo.md` behavior instead of restating that rule in detail.
8. The generated rule and installed support-file entries must use generic task-system terminology, not Jira-specific wording.

### Acceptance Criteria

1. Installing the `plan-lifecycle` agent produces plan-lifecycle rule files for supported targets.
2. Generated `.claude/rules/common/plan-lifecycle.md` and `.codex/rules/common/plan-lifecycle.md` exist in this repository when the checked-in Ballast-managed outputs are refreshed.
3. `CLAUDE.md` and `AGENTS.md` installed rules lists include the new `plan-lifecycle` rule under common task rules.
4. Generated plan-lifecycle content includes the create/skip criteria, directory structure, plan template, maintenance rules, graduation steps, ADR template, ADR management rules, and quick reference.
5. Generated plan-lifecycle content explicitly defers `tasks/todo.md` behavior to the branch-local TODO tracking rule.
6. Automated tests cover rule suffix discovery, generated content, and support-file listing for the new rule.

## TypeScript Husky Git Hook Guidance

### Problem

TypeScript-only repositories use Husky instead of `pre-commit`, but the generated Husky guidance does not explicitly require YAML formatting checks for both `.yaml` and `.yml` files or a tracked push-time test hook. YAML-heavy configuration such as GitHub Actions, Dependabot, Docker Compose, and Helm can drift outside TypeScript checks, and developers can push changes before the repo's canonical tests run.

### Requirements

1. TypeScript-only `git-hooks` guidance must use Husky and `lint-staged` or the repository's equivalent fast formatter/linter path for commit-time checks.
2. TypeScript-only Husky pre-commit guidance must explicitly include both `.yaml` and `.yml` formatting checks.
3. TypeScript-only Husky guidance must prefer the repository's existing formatter or linter command when one is already established.
4. TypeScript-only Husky guidance must configure `.husky/pre-push` to run the detected or canonical package-manager test command.
5. TypeScript-only Husky guidance must run the repository's required build or typecheck command before tests when that is the repo convention.
6. Pre-commit must remain fast; heavier build, typecheck, and unit test work belongs in `pre-push`.
7. Multi-language and non-TypeScript git-hook guidance must continue using `pre-commit` without inheriting Husky-specific instructions.
8. Documentation must explain the TypeScript-only split between Husky pre-commit formatting and Husky pre-push tests.

### Acceptance Criteria

1. Generated TypeScript-only Husky `git-hooks` content mentions `.yaml` and `.yml` explicitly.
2. Generated TypeScript-only Husky `git-hooks` content mentions `lint-staged` or the repo formatter/linter as the fast pre-commit path.
3. Generated TypeScript-only Husky `git-hooks` content mentions `.husky/pre-push`, the package-manager test command, and build/typecheck before tests when the repo convention requires it.
4. Multi-language TypeScript output continues to mention `.pre-commit-config.yaml` and `pre-commit install --hook-type pre-push`, and does not mention Husky or `lint-staged`.
5. Unit and E2E coverage assert the Husky YAML/YML and pre-push guidance.

## Skill Patch Support And Support File Force Confirmation

### Problem

Ballast does not apply the same overwrite decision matrix to installed skill files that it applies to agent rule files, and `--force` can silently replace support files such as `AGENTS.md`, `CLAUDE.md`, and `GEMINI.md`. Operators need a safe way to merge upstream skill updates without discarding local edits, and destructive support-file overwrites must require explicit confirmation.

### Requirements

1. Existing installed skill files must follow the same force/patch/skip decision matrix as agent rule files across the TypeScript, Python, Go, and wrapper install paths.
2. `--patch` must merge canonical skill content into an existing skill file using the existing patch logic for the selected target.
3. `--force` must overwrite an existing skill file without patching.
4. `--force` must prompt before replacing an existing support file (`AGENTS.md`, `CLAUDE.md`, or `GEMINI.md`) that would lose user customizations.
5. In non-interactive mode (`--yes` or CI environment variables), an attempted `--force` overwrite of an existing support file must fail with a clear error telling the operator to rerun interactively without `--yes`.
6. Creating a missing support file with `--force` must continue without prompting.
7. Existing support files must be patched by default when `--force` is not set, updating only Ballast-managed installed-rule and installed-skill sections while preserving user-managed sections.
8. README and installation documentation must describe the updated `--patch` and `--force` behavior.
9. If an existing Claude `.skill` archive is unreadable during `--patch`, install must recover by overwriting it with canonical packaged skill content instead of failing the run.

### Acceptance Criteria

1. Given an existing skill file and `force=false, patch=false`, install skips the file and leaves the existing content unchanged.
2. Given a missing skill file and `force=false, patch=true`, install creates the file with canonical content.
3. Given an existing skill file and `force=false, patch=true`, install merges canonical content into the existing file and preserves user-managed sections supported by the patcher.
4. Given an existing skill file and `force=true`, install overwrites the file with canonical content.
5. Given an existing support file and interactive `--force`, answering no skips the support file and prints a clear notice.
6. Given an existing support file and interactive `--force`, answering yes overwrites the support file with canonical content.
7. Given an existing support file and non-interactive `--force`, install exits with an error and does not overwrite the file.
8. Automated tests cover the skill-file decision matrix and support-file confirmation behavior in the TypeScript, Python, and Go backends.
9. README and `docs/installation.md` describe when support files are patched by default and when to use `--patch` versus `--force`, including the support-file confirmation behavior.
10. Given an existing unreadable Claude `.skill` archive and `force=false, patch=true`, install replaces it with canonical content and completes without an install error.

## Required Agent Option Resolution

### Problem

Some agents require repo-level option values before rule content is generated. Wrapper-driven installs resolved publishing deployment model differently from the tasks task system, so first-run installs with `--all` could prompt for publishing while silently defaulting tasks when no `.rulesrc.json` existed.

### Requirements

1. Wrapper-driven installs must resolve required options through one shared code path.
2. When `tasks` is selected and `.rulesrc.json` has no `taskSystem`, interactive installs must prompt for the task system and non-interactive installs must use the default.
3. When `publishing` is selected and `.rulesrc.json` has no `deploymentModel`, interactive installs must prompt for the deployment model and non-interactive installs must use the default.
4. Explicit CLI flags must override saved config and prompted/default values.
5. Resolved values must be saved to `.rulesrc.json` and forwarded to backend invocations.

### Acceptance Criteria

1. Given a first-run multi-language install with `--all`, Ballast prompts for both task system and deployment model.
2. Given saved values in `.rulesrc.json`, Ballast does not prompt and reuses the saved values.
3. Given `--yes` or CI, Ballast uses defaults for missing selected-agent options.
4. Tests cover first-run prompt resolution and backend argument forwarding.

## Ballast Upgrade Skill Refresh

### Problem

Ballast-installed skill files are generated managed artifacts, but the current refresh behavior treats existing skill files like user-owned agent rules. As a result, `ballast upgrade` replays saved `.rulesrc.json` skill selections without updating stale skill file content unless the operator also passes `--force`.

### Requirements

1. Config-refresh flows (`install --refresh-config`, `upgrade`, and `doctor --fix`) must rewrite selected managed skill files when they already exist.
2. Ordinary backend install behavior outside those refresh flows must keep the existing skill decision matrix: skip on existing files unless `--patch` or `--force` is selected.
3. `ballast upgrade` and `doctor --fix` must refresh saved skill selections through their existing `install --refresh-config` path without requiring `--force`.
4. Existing agent rule overwrite, patch, and force semantics must remain unchanged.
5. The behavior must stay consistent across the TypeScript, Python, Go, and wrapper CLIs.
6. Support files such as `AGENTS.md` and `CLAUDE.md` must continue reflecting the saved skill list after refresh.

### Acceptance Criteria

1. Given an existing installed skill file with stale content, running backend install with the same skill and `force=false, patch=false` leaves the file unchanged outside config-refresh flows.
2. Given an existing installed skill file with stale content and refresh mode enabled through the wrapper config-refresh path, backend install rewrites the file to current packaged skill content without `--force`.
3. Given an existing installed agent rule and `force=false`, backend install still skips the rule unless patch mode or force mode is selected.
4. Given a repository with `.rulesrc.json` that declares a skill, running wrapper `upgrade` without `--force` invokes the refresh path that updates the existing managed skill file.
5. Automated unit coverage demonstrates the backend skill refresh behavior for TypeScript, Python, and Go.
6. Smoke coverage demonstrates the wrapper upgrade path refreshes stale managed skill content.

## Existing Install Refresh Reconciliation

### Problem

Ballast refreshes saved installs from `.rulesrc.json`, but removing managed agents or skills from saved config can leave stale managed files on disk for targets that remain installed. Operators need refresh behavior that reconciles the managed surface to the current saved config instead of only adding newly selected content.

### Requirements

1. Wrapper `install --refresh-config`, `upgrade`, and `doctor --fix` must remove stale managed agent-rule files for agents no longer present in saved `.rulesrc.json` while preserving remaining configured agents.
2. Wrapper `install --refresh-config`, `upgrade`, and `doctor --fix` must remove stale managed skill files for skills no longer present in saved `.rulesrc.json` while preserving remaining configured skills.
3. Reconciliation must apply only to Ballast-managed files for targets that remain installed; it must not remove unrelated user files.
4. Support-file managed sections such as `AGENTS.md` and `CLAUDE.md` must be refreshed so removed agents and skills are no longer referenced.
5. Target removal behavior must remain unchanged and continue deleting the full Ballast-managed surface for removed targets.

### Acceptance Criteria

1. Given an existing install with configured agents `linting, docs`, editing `.rulesrc.json` to keep only `linting` and running wrapper `install --refresh-config` deletes the managed `docs` rule files while leaving `linting` files intact.
2. Given an existing install with configured skills `owasp-security-scan, github-health-check`, editing `.rulesrc.json` to keep only `owasp-security-scan` and running wrapper `install --refresh-config` deletes the managed `github-health-check` files while leaving `owasp-security-scan` intact.
3. After either reconciliation flow, support files no longer list removed agent or skill references.
4. Refresh does not delete unmanaged user-authored files outside the Ballast-managed paths for the retained targets.

## Codex Native Skill Migration

### Problem

Ballast currently installs Codex skills as managed rule files under `.codex/rules/<skill>.md` and lists them in `AGENTS.md`. Modern Codex exposes installed skills through the native skills registry, which expects each skill to be a directory containing `SKILL.md` under `.codex/skills/<skill>/`. As a result, Ballast-configured Codex skills appear in `ballast doctor` but do not show up in Codex `/skills`.

### Requirements

1. Codex skill installs must write native skill directories at `.codex/skills/<skill>/SKILL.md`.
2. Codex native skill content must preserve the source `SKILL.md` frontmatter and copy referenced resource files, such as `references/` and `scripts/`, into the skill directory.
3. `AGENTS.md` must list Codex skills using `.codex/skills/<skill>/SKILL.md` paths.
4. `install --refresh-config`, `upgrade`, and `doctor --fix` must remove legacy Ballast-managed `.codex/rules/<skill>.md` files for configured or stale skills when migrating to native Codex skills.
5. Stale skill reconciliation must remove both legacy Codex rule-format skill files and native Codex skill directories for skills no longer present in saved config.
6. Target removal must remove native Codex skill directories along with the existing managed Codex target surface.
7. Migration cleanup must remove only Ballast-managed files or directories and must preserve unrelated user-authored `.codex/rules/` and `.codex/skills/` content.
8. The behavior must stay consistent across the TypeScript, Python, Go, and wrapper CLIs.

### Acceptance Criteria

1. Given a Codex skill install for `owasp-security-scan`, Ballast creates `.codex/skills/owasp-security-scan/SKILL.md` and does not create `.codex/rules/owasp-security-scan.md`.
2. Given a repository with a legacy managed `.codex/rules/owasp-security-scan.md`, running `ballast upgrade` removes the legacy rule-format skill file and writes the native skill directory.
3. Given a repository where `github-health-check` was removed from `.rulesrc.json`, refresh reconciliation deletes both `.codex/rules/github-health-check.md` and `.codex/skills/github-health-check/` when they are Ballast-managed.
4. Given unmanaged user content under `.codex/skills/custom-skill/`, refresh and target removal preserve it unless the whole Codex target is explicitly removed and the file is Ballast-managed.
5. Generated `AGENTS.md` references `.codex/skills/<skill>/SKILL.md` for Codex skills.
6. Automated unit coverage demonstrates the migration in TypeScript, Python, Go, and wrapper paths.

## Ballast Doctor Config Visibility

### Problem

Operators use `ballast doctor` to inspect the effective Ballast state for a repository, but the current report omits the saved `languages` and `paths` from `.rulesrc.json`. This makes it hard to confirm which language profiles Ballast considers installed in monorepos or mixed-language repos.
Operators also need to know when saved language paths have drifted from the repository, such as when a configured target directory was deleted, renamed, or when a new language profile was added after Ballast was installed.

### Requirements

1. `ballast doctor` must display configured `languages` when `.rulesrc.json` contains them.
2. `ballast doctor` must display configured `paths` when `.rulesrc.json` contains them.
3. `ballast doctor` must display configured `taskSystem` when `.rulesrc.json` contains it.
4. The change must apply consistently across the TypeScript, Python, Go, and wrapper CLIs.
5. Existing `doctor` output for targets, agents, skills, installed CLIs, and recommendations must remain intact.
6. The wrapper `ballast doctor` report must identify configured language paths that are missing from disk or no longer match detected language profiles.
7. The wrapper `ballast doctor` report must identify detected language profiles that are not saved in `.rulesrc.json`, including newly added directories and newly added languages.
8. `ballast doctor --fix` must refresh saved `languages` and `paths` from current repository detection before reapplying the saved install configuration when current detection can produce a supported profile set.
9. When `.rulesrc.json` contains configured `languages`, wrapper `ballast doctor` must check only the backend CLIs required by those languages; Ansible and Terraform configurations use the Go backend.
10. A configured TypeScript path containing a JavaScript package without `tsconfig.json` must be reported as misconfigured, with guidance to remove the TypeScript language or add the missing configuration. This issue alone must not recommend `doctor --fix`.

### Acceptance Criteria

1. Given a `.rulesrc.json` with `languages`, `ballast doctor` prints a `- languages: ...` line in the `Config:` section.
2. Given a `.rulesrc.json` with `paths`, `ballast doctor` prints a `- paths: ...` line in the `Config:` section.
3. Given a `.rulesrc.json` with `taskSystem`, `ballast doctor` prints a `- taskSystem: ...` line in the `Config:` section.
4. Given a `.rulesrc.json` without `languages`, `paths`, or `taskSystem`, `ballast doctor` does not print empty placeholder lines for those fields.
5. Automated tests cover the new output in each CLI implementation that renders `doctor` output.
6. Given a configured path that no longer exists, wrapper `ballast doctor` prints a config drift line that names the missing language path and recommends `ballast doctor --fix`.
7. Given a repo where current detection finds a profile path not saved in `.rulesrc.json`, wrapper `ballast doctor` prints a config drift line that names the untracked detected profile.
8. Given a repo where current detection finds a language not saved in `.rulesrc.json`, wrapper `ballast doctor` prints a config drift line that names the untracked detected language.
9. Given stale saved TypeScript paths and a current detected TypeScript path, wrapper `ballast doctor --fix` rewrites `.rulesrc.json` to the detected path before refreshing generated outputs.
10. Given a `.rulesrc.json` with only `go` configured and a globally installed `ballast-typescript` on `PATH`, wrapper `ballast doctor` does not report the TypeScript backend.
11. Given a configured TypeScript path with JavaScript package metadata and no `tsconfig.json`, doctor reports a misconfigured profile instead of a stale profile and gives explicit remediation. Other drift still recommends `doctor --fix`.
12. The diagnostic recognizes minimal packages with `type: module` or `type: commonjs`. The recommended removal command must clean up the saved language, paths, tools, and managed language rules even when TypeScript is the only saved language, preserving user-authored rules.
13. Cleanup-only language removal must subtract from saved profiles without adopting newly detected languages. Removing an unrelated language must preserve the saved language and path selections, including empty path entries.

## Ballast Doctor Rule Drift Detection

### Problem

Ballast-generated rule files can diverge from current source templates when users edit generated files, merge conflicts leave noise behind, or saved `.rulesrc.json` targets and agents change while old managed files remain on disk. Without a machine-readable ownership marker, `ballast doctor` cannot reliably distinguish current managed files from stale managed files or user-authored files.

### Requirements

1. Every generated Ballast-managed rule file must include a machine-readable marker with `id`, `version`, and `checksum`.
2. The marker checksum must be computed from generated rule content with the marker excluded so the checksum is stable and non-self-referential.
3. `ballast doctor` must enumerate generated rule destinations for configured targets and known rule directories, parse rule markers, and categorize files as `ok`, `drifted`, `stale`, or `unowned`.
4. `ballast doctor` must compare marked rule files against the canonical content Ballast would generate for the marked rule ID.
5. `ballast doctor` must add recommendations for drifted and stale managed rule files while making unowned files explicitly skipped.
6. `ballast doctor --fix` must delete stale managed rule files and print each deleted path.
7. `ballast doctor --fix` must never delete unowned files and must never overwrite drifted files.
8. The behavior must be covered across the TypeScript backend and mirrored rule-generation surfaces in Python and Go where applicable.

### Acceptance Criteria

1. Given a Ballast-generated rule file, the file contains `<!-- ballast:rule id="..." version="..." checksum="..." -->`.
2. Given a marked file whose body still matches current generated content and remains in `.rulesrc.json`, `ballast doctor` reports it as `ok`.
3. Given a marked active file whose content differs from its marker checksum or current generated content, `ballast doctor` reports it as `drifted` and recommends `ballast install --refresh-config`.
4. Given a marked file that is no longer part of the current saved config, `ballast doctor` reports it as `stale` and recommends `ballast doctor --fix`.
5. Given a file without a Ballast rule marker, `ballast doctor` reports it as `unowned` and skips remediation.
6. Given stale, drifted, and unowned rule files, `ballast doctor --fix` removes only the stale managed files, prints removed paths, leaves drifted and unowned files untouched, and keeps recommending refresh for drifted files.
7. Automated tests cover marker parsing, checksum comparison, report formatting, stale cleanup, and safety behavior.

## JavaScript Detection Warning

### Problem

Some repositories contain browser or Node.js components that are still JavaScript-first and therefore do not produce a reliable TypeScript profile for Ballast. This can hide real application components from Ballast's language/profile reporting, especially in mixed-language repos.

### Requirements

1. The `ballast` wrapper must warn when it detects a real `package.json`-based JavaScript component or app without a `tsconfig.json`.
2. The warning must apply in both single-language detection and monorepo planning paths.
3. The warning must tell the operator to convert the component to TypeScript or add `tsconfig.json` so Ballast can track it as a TypeScript profile.
4. The warning must not trigger for placeholder `package.json` files that do not look like an app or component.

### Acceptance Criteria

1. Given a repo with `package.json` containing app/component signals and no `tsconfig.json`, calling the wrapper detection path emits a warning on stderr.
2. Given a mixed-language repo where monorepo planning detects non-TypeScript profiles but the root still contains a JavaScript app/component, the wrapper emits the same warning on stderr.
3. Given a repo with `tsconfig.json`, the warning is not emitted.
4. Smoke coverage must exercise at least one single-language JavaScript package case and one mixed-language non-TypeScript monorepo case that emits the warning.

## Smoke And End-to-End Test Guidance

### Problem

Ballast testing and publishing rules mention smoke tests, but they do not consistently define the expected product-level coverage for web applications and installable CLIs. Agents need concise generated guidance that distinguishes fast local checks, pre-push confidence checks, and CI release gates without requiring broad integration-framework detection work.

### Requirements

1. Generated testing guidance must define a baseline web smoke test for runnable web applications that starts the real app and verifies a live route or health endpoint.
2. Generated testing guidance must define a narrow web end-to-end baseline for one critical user workflow when the repo has a browser application surface.
3. Browser end-to-end guidance must prefer Playwright when the repo already uses Playwright or the app shape calls for browser automation, while leaving broader framework detection to the integration-framework detection workstream.
4. Generated guidance must explain local, pre-push, and CI placement: fast unit and targeted smoke checks locally, deterministic smoke and required build/typecheck checks before push, and full smoke/E2E gates in CI.
5. Generated CLI publishing/testing guidance must require packaged-command smoke tests that install or execute the built artifact, verify `--help` and `--version`, and run at least one representative command.
6. Documentation must describe the same web smoke/E2E and CLI packaged-command smoke expectations.
7. Automated generated-content tests must cover the smoke/E2E placement guidance and CLI packaged-command smoke guidance.

### Acceptance Criteria

1. Generated web testing rules include smoke and end-to-end expectations for runnable web apps.
2. Generated testing rules prefer Playwright for browser E2E when appropriate without implementing the broader #145 framework-detection scope.
3. Generated guidance explains which checks belong locally, in pre-push, and in CI.
4. Generated CLI publishing/testing rules require packaged-command smoke tests for install/startup, help output, version output, and a representative command.
5. `docs/agents/testing.md` and `docs/agents/publishing.md` include the same operator-facing guidance.
6. Tests or snapshots fail if the generated guidance drops the required smoke/E2E or CLI packaged-command expectations.

## Integration Framework Detection Guidance

### Problem

Ballast testing rules now define smoke and E2E expectations, but agents still need explicit framework-detection discipline before adding or changing integration tests. Without language-aware detection markers, agents can replace established E2E stacks, add Playwright to library-only repositories, or miss browser app surfaces that should use Playwright when no browser E2E framework exists.

### Requirements

1. Generated TypeScript testing guidance must tell agents to detect existing unit, integration, and browser E2E frameworks before introducing new test tooling.
2. Generated Python and Go testing guidance must tell agents to detect existing unit, integration, API, service, and browser E2E frameworks before introducing new test tooling.
3. Browser E2E guidance must preserve an existing browser E2E framework such as Cypress, WebdriverIO, Selenium, Puppeteer, Robot Framework, pytest-playwright, Playwright Test, or Go browser harnesses when one is already present.
4. Browser E2E guidance must prefer Playwright only when Playwright markers already exist or when the repository has a real browser application surface and no existing browser E2E framework.
5. Generated guidance must warn agents not to add browser E2E tooling to library-only, CLI-only, infrastructure-only, or backend-only repositories without a user-facing browser surface.
6. Documentation must describe the same framework-detection and Playwright-selection expectations.
7. Automated generated-content tests must cover the framework markers, existing-framework preservation, Playwright preference, and non-browser guardrail.

### Acceptance Criteria

1. TypeScript generated testing rules mention package/config markers for Jest, Vitest, Cypress, Playwright, WebdriverIO, Selenium, Puppeteer, and Testing Library.
2. Python generated testing rules mention markers for pytest, unittest, tox/nox, Robot Framework, Selenium, Playwright or pytest-playwright, and API/service test clients.
3. Go generated testing rules mention `go test`, integration build tags or naming, API/service tests, Selenium/chromedp/rod/agouti, and Playwright-driven browser harnesses.
4. Generated testing rules for TypeScript, Python, and Go preserve existing browser E2E frameworks before adding Playwright.
5. Generated testing rules for TypeScript, Python, and Go prefer Playwright only for existing Playwright repos or browser apps with no existing browser E2E framework.
6. `docs/agents/testing.md` includes operator-facing framework-detection guidance aligned with generated rules.
7. Tests fail if generated guidance loses required detection markers, existing-framework preservation, Playwright preference, or non-browser guardrails.

## Deployment Model Configuration

### Problem

Ballast publishing guidance currently bakes in one Kubernetes deployment shape. Repositories use different app deployment models, and agents need a durable repository-level answer so generated publishing rules do not assume Kubernetes, serverless platforms, hosted platforms, or self-managed servers incorrectly. The same setup flow that captures the durable task system should capture deployment model when publishing rules are installed.

### Requirements

1. Ballast must support a repository-level `deploymentModel` config value with valid values `none`, `kubernetes`, `serverless`, `server`, and `hosted`.
2. Interactive install must prompt for `deploymentModel` only when the `publishing` agent is selected and no prior deployment model or explicit flag exists.
3. Non-interactive install must default `deploymentModel` to `none` when the `publishing` agent is selected without an explicit value or existing config.
4. CLI installs must accept `--deployment-model <model>` and reject invalid values with a clear list of valid options.
5. Wrapper monorepo installs must persist, validate, and forward `deploymentModel` to backend invocations that install the `publishing` agent.
6. `.rulesrc.json` must preserve an existing deployment model across installs that do not explicitly change it.
7. `ballast doctor` must display configured `deploymentModel` when present.
8. Generated publishing guidance must render model-specific deployment guidance:
   - `kubernetes`: application repo owns `charts/<app>/`; a separate GitOps repo owns ArgoCD `Application` or `ApplicationSet` configuration; CI publishes image tags or digests and updates the GitOps repo when image references are environment-specific there.
   - `serverless`: guidance covers managed function/container platforms, environment configuration, least-privilege deploy credentials, and preview/stage/prod promotion.
   - `server`: guidance covers self-managed VM or bare-metal deploys, service managers, artifact transfer, rollback, health checks, and secrets outside the repo.
   - `hosted`: guidance covers hosted app platforms such as Vercel, Netlify, Render, Railway, or Fly.io, including platform config ownership, environment variables, previews, and production promotion.
   - `none`: guidance avoids app deployment assumptions and keeps library/CLI publishing guidance intact.

### Acceptance Criteria

1. Given an interactive install selecting `publishing` with no prior config, Ballast prompts for `deploymentModel`.
2. Given `--deployment-model kubernetes`, `.rulesrc.json` stores `"deploymentModel": "kubernetes"` and generated publishing guidance uses the local Helm chart plus external ArgoCD GitOps model.
3. Given an invalid deployment model, install exits non-zero and prints the valid values.
4. Given a non-interactive install selecting `publishing` without a deployment model, `.rulesrc.json` stores `"deploymentModel": "none"`.
5. Given an existing `.rulesrc.json` with `deploymentModel`, later installs preserve it unless `--deployment-model` is provided.
6. `ballast doctor` prints `- deploymentModel: <value>` when configured.
7. Automated tests cover config parsing/persistence, CLI parsing, install prompt/default behavior, wrapper forwarding, doctor output, and generated publishing guidance.

## Git Repository Boundary Root Resolution

### Problem

Running `ballast install` from a new nested project directory that does not contain Ballast project markers can incorrectly install files into a parent directory when the parent does contain recognized markers. Root resolution currently walks upward looking for project markers and must not escape the active git repository or silently inherit a non-git ancestor for an unmarked current directory.

### Requirements

1. Project-root resolution must check the current directory for recognized Ballast project markers before considering parent directories.
2. Upward traversal must stop at the first git repository boundary when the current directory does not contain project markers.
3. The change must apply consistently across the TypeScript, Python, and Go Ballast backends, and the `ballast` wrapper must treat Ballast config files as project-root markers.
4. Root resolution for nested directories inside a marked repository must continue to work when the traversal has not yet crossed a git boundary.
5. If no git boundary connects the current directory to an ancestor project marker, an unmarked current directory must remain the resolved project root.
6. End-to-end smoke coverage must exercise the case where an unmarked child directory has no project markers and its parent does.

### Acceptance Criteria

1. Given a child directory that is its own git repository and contains no recognized project markers, Ballast resolves the project root to that child directory rather than a marked parent directory.
2. Given a nested directory inside a repository whose root contains recognized project markers, Ballast resolves the project root to the marked repository root.
3. Given an unmarked child directory with no git repository boundary and a marked parent directory, Ballast resolves the project root to the child directory and does not write managed files to the parent.
4. TypeScript, Python, and Go automated tests cover the git-boundary stop condition and the unmarked nested project condition.
5. Wrapper tests cover root resolution when a repo is anchored by `.rulesrc.json` and legacy Ballast config files.
6. The examples smoke workflow runs an end-to-end unmarked nested project scenario that fails if install output is written to the parent directory.

## Repository Facts Auto-Population

### Problem

Ballast scaffolds `AGENTS.md` and `CLAUDE.md` with a `Repository Facts` section, but currently leaves placeholder values. Agents then re-derive stable repository metadata repeatedly instead of using durable facts captured during install.

### Requirements

1. The `ballast` wrapper must discover repository facts once per invocation and pass them to backend installers through a temporary JSON file path provided in environment (`BALLAST_REPOSITORY_FACTS_FILE`) and optional backend CLI flag support (`--repository-facts-file`).
2. TypeScript, Python, and Go backends must consume the wrapper-provided facts section when present and valid.
3. On first-time support-file creation and on `--force` regeneration, generated `AGENTS.md`/`CLAUDE.md` content must include discovered values for detectable fields.
4. Monorepo support-file generation in the wrapper must render the same discovered repository facts content.
5. When a fact cannot be detected, the generated value must remain an explicit placeholder marker.
6. Discovery and rendering must remain non-destructive and read-only outside writing Ballast-managed outputs.

### Acceptance Criteria

1. Given a repository with detectable git origin, default branch, and package-manager signals, running install produces `AGENTS.md` with detected values instead of `<OWNER/REPO>`, `<main>`, and package-manager placeholders.
2. Given wrapper-driven monorepo install flows, generated support files include the same discovered facts.
3. Given missing signals, generated support files retain placeholder markers for undetected fields.
4. TypeScript, Python, and Go backends accept `--repository-facts-file` and honor `BALLAST_REPOSITORY_FACTS_FILE` when present.
5. E2E coverage verifies populated repository facts in generated support files.

## PR Review Loop Guidance

### Problem

Ballast-generated local-development rules treat PR hygiene as part of the agent workflow, but they do not explicitly require agents to keep checking Copilot review feedback after PR creation and subsequent pushes. Agents can miss follow-up Copilot comments or mark work complete without replying directly on addressed review threads, leaving unresolved PR feedback for operators to clean up manually.

### Requirements

1. Generated local-development PR workflow guidance must instruct agents to poll for Copilot review comments after PR creation.
2. Generated local-development PR workflow guidance must instruct agents to poll again after each push that updates an open PR.
3. Agents must summarize actionable Copilot review asks before making code changes.
4. Agents must reply directly on every Copilot review thread or comment they address, and must resolve addressed review threads when the review system supports thread resolution.
5. The same review loop must remain compatible with human reviewer comments; Copilot-specific guidance must not cause agents to ignore human review feedback.
6. The stop condition for PR readiness must be explicit: required checks are green and there are no unresolved actionable Copilot or human review comments.
7. Generated guidance must include concrete command examples using `gh` or GitHub MCP tools where available.

### Acceptance Criteria

1. Generated local-development rule output tells agents to check Copilot comments repeatedly during PR readiness work.
2. Generated local-development rule output requires direct per-thread replies and supported review-thread resolution for addressed Copilot comments.
3. Generated local-development rule output defines the stop condition for the review loop.
4. Generated local-development rule output says the workflow also applies to human review comments.
5. Automated tests cover the generated PR workflow rule text.

## Structured Task Templates And TDD Rule Discipline

### Problem

Ballast-generated task guidance still treats `tasks/todo.md` as a simple branch scratchpad, while the global execution framework uses lowercase `tasks/todo.md` as a structured planning and evidence artifact. Ballast testing rules also focus on runner setup and coverage plumbing without telling agents to drive behavioral changes through TDD.

### Requirements

1. Ballast task guidance must standardize on lowercase `tasks/todo.md`.
2. Ballast task guidance must align `tasks/todo.md` with the global execution template sections for context, scope, acceptance criteria, execution checklist, test strategy, rollback, and outcome.
3. Lightweight branch notes may omit sections that do not apply, but they must remain a subset of the canonical structured template rather than a separate checklist format.
4. Ballast task guidance must include canonical templates for `tasks/todo.md`, `tasks/lessons.md`, and strict issue output.
5. Task-system guidance must continue to distinguish branch-local notes from durable external issue tracking.
6. TypeScript, Python, and Go testing rules must include explicit TDD process discipline in addition to runner and coverage setup.
7. TDD guidance must require acceptance criteria, a failing test first, minimum implementation, green/refactor, proof, failure-path coverage, and traceability to requirements or issues.

### Acceptance Criteria

1. Generated task TODO guidance mentions only lowercase `tasks/todo.md` and contains the structured task template.
2. Generated task TODO guidance contains canonical `tasks/lessons.md` and issue output templates.
3. Generated task TODO guidance allows lightweight optional sections only as a subset of the structured template.
4. Generated TypeScript, Python, and Go testing guidance includes the required TDD cycle and distinguishes process discipline from tooling setup.
5. Tests cover the task templates and TDD guidance across supported generated testing rules.

## SDLC Tools Rule, Ticket Lifecycle, And Branch Task Consolidation

### Problem

Agents in Ballast-managed repositories have no installable guidance on which Everyday DevOps, Orchael, and Mark Callen tools fit each delivery stage, what to use instead when a tool is absent, or who owns deployment. That guidance lived in personal agent configuration outside Ballast. The task-system rule says where tickets live but not how a ticket moves through intake and closure in each tracker, and the branch TODO rule let `tasks/todo.md` merge into the default branch without a defined consolidation step.

### Requirements

1. Ballast must distribute `sdlc-tools` as a language-agnostic common agent rule and add it to every install that selects at least one agent, persisting it in `.rulesrc.json`. Monorepo installs through the wrapper must persist it as well.
2. The rule must name, for each current public tool, its repository, when to use it, the safety limit that matters, and an alternative. The tools are Ballast, bridgectl, desktopctl, env-secrets, Luff, Pilot, Hail, Bosun, and Castoff.
3. The rule must state that a repository's existing tooling wins, and that agents verify a tool's installed interface before relying on it.
4. Deployment ownership must be a repository fact: the manifest's Repository Facts section must include a "Deployment owner and promotion target" entry, and the rule must tell agents to read it, or ask and record it when missing, never infer it.
5. Ticketing must stay owned by the `tasks` agent and the `taskSystem` setting. The task-system rule must render a ticket lifecycle (intake and closure) for the configured tracker only: GitHub Issues, Linear, or Jira. With `taskSystem: none` it must render no lifecycle.
6. `tasks/todo.md` must be one file per branch. During the PR, every unchecked item must be resolved, promoted to the configured task system with the link in the PR description, or removed; the file must then be deleted before merge. Consolidation happens before the final review request, so the reviewed commit is the one that merges. The PR review cycle skill must include this consolidation step. `ballast upgrade --patch` on a user-edited legacy rule must strip the generated text of the superseded PR checklist section, carry any team-added lines into the consolidation section, and rewrite the legacy policy lines (including the core invariant, rule headers, and Cursor/OpenCode descriptions) in place, preserving user-added content.
7. Severity in Ballast-authored review and issue templates must use High, Medium, and Low.
8. The emitted `sdlc-tools` rule must stay within the 5 KB per-rule budget.

### Acceptance Criteria

1. Installing any agent with the TypeScript, Python, or Go backend also installs `sdlc-tools` and saves it to `.rulesrc.json`; the wrapper's monorepo plan does the same.
2. Every tool entry in the rule names an alternative, and the removed tools (novnc-desktop, Hatch, Bilge, ses-email-client) are absent.
3. Every backend's Repository Facts template, and the wrapper's discovered section, include the deployment owner entry.
4. Rendering the task-system rule for `github`, `linear`, and `jira` includes only that tracker's lifecycle and leaves no conditional markers.
5. The `tasks/todo.md` rule and the review cycle skill describe consolidation during the PR and deletion before merge.
6. Patching a user-edited legacy `tasks/todo.md` rule with each backend yields the consolidation policy without the old merge permission, while keeping user-added bullets and sections.
7. Automated tests cover the implicit agent in each backend, the lifecycle rendering, the `none` case, the tool entries, the deployment fact, and the rule size.

## Portable User SDLC Rules

### Requirements

1. Ballast is the canonical source and distributor of portable, technology-agnostic user SDLC guidance, including a cross-cutting security standard. A generic project must not require Ballast project configuration, network access, or a tracker to use it.
2. The wrapper installs a versioned and checksummed bundle into stable user data storage and marked references into active Claude Code and Codex user instruction files, respecting their supported config overrides. It preserves unrelated content, rejects edited or unrelated files, supports migration from the former dotfiles symlinks, and can remove its own content safely.
3. Project rules instantiate generic guidance with concrete tools, controls, policies, evidence, and exceptions. They can refine but must not silently negate security requirements; conflicts and missing controls are reported according to provider precedence and authorized policy.
4. The existing audit skill and a read-only wrapper audit distinguish installed configuration, version and checksum drift, provider discoverability, project control mapping, and observed compliance. They do not treat a reference as proof of a loaded instruction or a rule as proof of a working control. No private transcript or raw telemetry is transferred by these commands.

### Acceptance Criteria

1. Tests cover fresh and repeat install, update, migration, removal, both providers, custom content, missing and duplicate references, drifted and stale versions, paths with spaces, config overrides, and generic and Ballast-configured projects.
2. The audit reports missing, outdated, drifted, inaccessible, configured, and unknown states when appropriate, including security mapping gaps and the limit of static evidence.
3. Dotfiles can remove its old stage files without leaving a broken legacy link before the new Ballast installer runs.

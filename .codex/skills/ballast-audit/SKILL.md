---
name: ballast-audit
description: audit a Ballast installation for stale, unowned, oversized, and irrelevant rules and skills, and report the narrowest config that still covers the repository
---

<!-- Created by [Ballast](https://github.com/everydaydevopsio/ballast) v5.24.0. Do not edit this section. -->

# Ballast Audit Skill

Audit what Ballast has actually installed into this repository against two questions:

1. **Is it current?** Does the checked-in output match what the installed Ballast version generates?
2. **Is it needed?** Does every emitted rule and skill correspond to something this repository really does?

Rules load on every turn, so an out-of-date or irrelevant rule is a permanent tax on every session in every target. Skills load on demand, but their names and descriptions sit in the generated manifest (`CLAUDE.md`, `AGENTS.md`) each session and invite misfires.

Run the portable user-rules audit first, then all applicable repository checks below. This audit is read-only by default. Do not stop at the first finding; check 1 hides check 2's evidence and vice versa.

---

## 0. Establish the baseline

```bash
ballast --version
cat .rulesrc.json
```

Record `targets`, `agents`, `skills`, `languages`, `paths`, `taskSystem`, `deploymentModel`, and `publishingProfiles` when the file exists. If `.rulesrc.json` is absent, report a generic project; run 0c and inspect project guidance, then skip Ballast-specific backend and baseline checks. A missing Ballast config is not a defect.

Then compare the wrapper version against the project's pinned backend:

```bash
ballast --version
ballast doctor | sed -n 's/^- \(ballast-[a-z]*\): \([^ ]*\).*/\1 \2/p'
```

**If the backend is older than the wrapper, every remediation in this report must be `ballast upgrade`, not `ballast install --refresh-config`.** The wrapper forwards to the pinned backend in `.ballast/`, so a refresh run against an outdated one reports installing everything, writes the old backend's content, and leaves `ballastVersion` behind — a silent no-op that looks like success. `ballast upgrade` syncs the backend first. Recommending the refresh command in this situation is the most common way an audit produces advice that does nothing.

Measure the current always-on cost per target:

```bash
for t in claude codex cursor gemini opencode; do
  [ -d ".$t/rules" ] || continue
  printf '%s: %s bytes of rules\n' "$t" "$(cat .$t/rules/*.md 2>/dev/null | wc -c | tr -d ' ')"
done
wc -c CLAUDE.md AGENTS.md 2>/dev/null
```

Rules plus the target's manifest are the always-on total. Divide bytes by 4 for a rough token estimate.

### 0b. Inspect the `ballast` user skill

The `ballast` user skill lives in the user's agent config (`~/.claude/skills/ballast/`, `~/.codex/skills/ballast/`). Inspect it read-only. Report install or update commands as remediation; do not run them as part of the audit.

When this audit runs as part of the `ballast` user skill's health check, report the doctor output and the commands it prints.

First confirm the wrapper has the command. A wrapper without it does not reject `user-skill`; it treats the arguments as an install, so never run `ballast user-skill` until this check passes:

```bash
ballast help | grep -q 'user-skill' && ballast doctor | sed -n '/^User skill (ballast):/,/^$/p'
```

- **No `user-skill` in `ballast help`**: the wrapper predates the user skill. Do not install anything; report `ballast update` (then `ballast user-skill install`) as a remediation and continue.
- **`Install the ballast user skill: <command>`** (missing) or **`Update the ballast user skill: <command>`** (older than the running wrapper): report the printed command. Do not run it during the audit.
- **`present but not managed by ballast`**: the user has their own skill named `ballast`. Leave it alone and report it; replacing it needs the user's explicit approval and `ballast user-skill install --target <target> --force`.
- **`installed <version> (newer than running <wrapper version>)`**: a newer wrapper installed it. Leave it in place; never downgrade it. Report that the wrapper itself is behind and suggest `ballast update`.
- **Any other target line** — an error resolving the agent config directory, or `unreadable (<error>)`: doctor prints no command for these, so the absence of a command does not mean the target is healthy. Report the target and the error as needing attention; do not install over it.
- **Every target reads `installed <version>` (optionally `newer than running ...`) and there is no install or update line**: nothing to do. Check each target line explicitly; never conclude this from the missing command lines alone.

For v6 and later, run `ballast setup --status` read-only as well. It checks both provider reference blocks, the versioned management skill, and user-scoped MCP registration. A skill marked `drifted` or `unverified` is preserved by setup and removal; report review of the file before suggesting `ballast user-skill install --force`. Distinguish a missing MCP entry from a conflicting command and from an inaccessible provider config. A configured entry proves only that the provider stored it; actual tool discovery needs a fresh provider session.

---

### 0c. Portable user SDLC rules and project controls

If `ballast help` lists `user-rules`, run `ballast user-rules audit` read-only. Otherwise report that the wrapper is too old for this check and recommend updating it before running the command. The command checks every installed bundle file's version and checksum, the reference in each active provider home (`CODEX_HOME` and `CLAUDE_CONFIG_DIR` when set), and duplicate or drifted references. Report `missing`, `outdated`, `drifted`, `inaccessible`, `configured`, or `newer` per artifact. A configured reference proves installation only. Mark provider loading and observed compliance `unknown` unless direct evidence from a fresh provider session confirms what was loaded and followed. A Markdown link does not make Codex read a file; check its actual global instruction chain. Check Claude's imported file in the active config with `/context all` when live verification is authorized.

Map portable standards to project controls only when project artifacts exist. The shared `SECURITY.md` covers risk assessment, threat modeling, trust boundaries, authentication and authorization, least privilege, secrets, supply chain integrity, security tests and review, deployment rollback, vulnerability monitoring, and safe telemetry proportionate to risk. Find the repository's concrete policy, commands, CI gates, tests, runbooks, and exception owners for applicable risks. Record the artifact and actual result for every claimed control. If absent, report `missing` or `unknown` and propose a proportionate control. A generic statement or index alone is not proof of compliance. Treat conflicting project guidance as a finding and reconcile it using the provider instruction hierarchy and authorized project policy. Do not copy private transcripts, secrets, or raw telemetry into the report.

For a generic project without `.rulesrc.json`, this check still runs. Report portable installation separately from project-specific evidence, and stop Ballast-specific checks without treating the absent config as a defect.

---

## 1. Ownership census (run the backend doctor, not the wrapper)

Ballast marks every file it generates with an HTML comment on line 1:

```
<!-- ballast:rule id="typescript/cicd" version="5.19.1" checksum="0d00ce..." -->
```

Files **without** that marker are `unowned`: Ballast will not refresh them and will not prune them. They predate the ownership marker and are frozen in place until deleted by hand. This is the single highest-value check in this skill.

The wrapper `ballast doctor` does not print rule-file status. The language backend does. Get its path from the wrapper, then run it directly:

```bash
ballast doctor | sed -n 's/^- \(ballast-[a-z]*\): .*(\(.*\))$/\2/p'
```

Run each path returned with `doctor`, and bucket the results:

```bash
<backend-path> doctor 2>&1 | grep -E '^- \.[a-z]+/rules' | sed 's/.*\[\([a-z]*\).*/\1/' | sort | uniq -c
<backend-path> doctor 2>&1 | grep -E '\[(unowned|stale|drifted)'
```

Interpret the states:

- `ok` — owned, still in the active config set, and the body matches canonical.
- `drifted` — the body differs from canonical, usually a hand edit. Either the edit belongs upstream in `agents/`, or it should be reverted; a drifted rule silently diverges from every other repo. `ballast install --refresh-config` restores it.
- `stale` — owned, but its rule id is **no longer in the active set** for the current config, so it should be deleted, not refreshed: `ballast doctor --fix`. This does not mean "generated by an older version".
- `unowned` — **unfixable by any refresh**. Report the file list and byte total explicitly.

**The `version=` in the ownership marker is not a state and not a finding.** A rule whose body has not changed keeps the stamp of the version that first wrote it, by design — `ok` is computed after stripping the marker, so an older stamp on an `ok` file means the content is current. Do not report old stamps as staleness, and do not recommend a refresh to "fix" them; a refresh that finds no content change will leave them exactly as they are. Only a stamp *newer* than the installed Ballast is a real signal, and it means a hand-edited or foreign artifact.

The backend doctor also flags rules over 5120 bytes. Carry those into check 4.

---

## 2. Baseline diff against a clean install

This is the only check that catches unowned drift, and it is mechanical. Clean-install this repository's own config into a scratch copy and diff.

```bash
TMP=$(mktemp -d)
rsync -a --exclude node_modules --exclude .git --exclude .ballast \
  --exclude '.claude' --exclude '.codex' --exclude '.cursor' \
  --exclude '.gemini' --exclude '.opencode' \
  --exclude CLAUDE.md --exclude AGENTS.md \
  ./ "$TMP/baseline/"
cd "$TMP/baseline" && git init -q . && ballast install --refresh-config --yes
```

The scratch copy keeps `.rulesrc.json`, so the install reproduces exactly what this repository asks for, with nothing pre-existing to skip. Then, from the repository root, for each target:

```bash
diff -rq "$TMP/baseline/.codex/rules" .codex/rules
diff -rq "$TMP/baseline/.claude/rules" .claude/rules
```

Read the output as three distinct findings:

- **`Only in <repo>`** — an orphan. The installed Ballast version no longer emits this rule at all. Pure dead weight, loaded every turn.
- **`Only in <baseline>`** — a missing rule. The config asks for coverage the repository does not have.
- **`Files ... differ`** — stale or drifted content. Compare sizes; an oversized local copy is almost always an old generation.

Report the delta in bytes: `baseline total` versus `repo total`. A repo materially larger than its own baseline is carrying dead context.

**A refresh does not necessarily fix this.** Verify rather than assume: `ballast install --refresh-config` skips files that already exist ("Skipped (already present)"), and `--refresh-config --patch` can report installing every agent while leaving unowned files byte-for-byte unchanged. When the diff is non-empty and the files are unowned, the remediation is to delete the directory and reinstall:

```bash
rm -rf .codex/rules && ballast install --refresh-config --yes
```

Re-run check 1 afterwards and confirm the unowned count is zero.

---

## 3. Fit check: does the repository actually do this?

For each emitted rule and skill, look for evidence in the repository. Absence of evidence is the finding.

| Emitted | Evidence that justifies it | If absent |
| --- | --- | --- |
| `publishing-cli` | `bin` in `package.json`, `[project.scripts]`, `.goreleaser.yaml` | Drop from `publishingProfiles` |
| `publishing-libraries` | Public package with `publishConfig`/`files`, or a consumed module tag | Drop from `publishingProfiles` |
| `publishing-sdks` | A generated or hand-written client SDK published for consumers | Drop from `publishingProfiles` |
| `publishing-apps` | A deployable app or service; check `deploymentModel` | Drop from `publishingProfiles` |
| `publishing*` (all) | Any registry publish step in `.github/workflows/` | Drop the `publishing` agent entirely |
| `spec-kit` | `.specify/` directory | Drop the `spec-kit` agent |
| `observability` | Deployed runtime with metrics/tracing to instrument | Drop the `observability` agent |
| `docker-*` rules, `docker-registry-publish` | `Dockerfile`, `docker-compose*.yaml` | Drop the skill and the `docker` language |
| `aws-*-review` skills | AWS config, IaC, or deploy credentials in the repo | Drop the skills |
| `speckit-*` skills | `.specify/` directory | Drop the skills |
| `logging` (`<lang>-logging`) | A logging library in the dependency manifest, or a long-running process that emits logs | Drop the `logging` agent |
| `testing` (`<lang>-testing`) | A test runner in the dependency manifest or a test directory | Drop the `testing` agent |
| `linting` (`<lang>-linting`) | A lint or format config for that language | Drop the `linting` agent |
| language rules (`<lang>-*`) | A `paths` entry for that language with real source | Remove with `--remove-language` |

Language agents need the same evidence test as common ones. A repository can be squarely TypeScript and still have no use for `typescript-logging`, which configures Pino, Fluentd, and browser log forwarding — a GitHub Action or a build-only package has no runtime to log from.

Two checks that need the config rather than the tree:

- **`publishingProfiles` unset** emits every publishing variant except `apt` and `brew`. A repository that ships one artifact type is carrying four rules to get one. Setting the field explicitly is usually the largest single byte win after check 2. An **empty array is treated as unset** and still emits all of them, so never recommend `"publishingProfiles": []` to suppress publishing rules — list the profiles that apply, or drop the `publishing` agent entirely.
- **`deploymentModel: none`** suppresses the `web` and `api` variants but not `publishing-apps`. Verify `publishing-apps` against the repository directly rather than trusting the deployment model to have excluded it.

Report each mismatch with the rule's byte cost so the saving is quantified.

Before recommending that an agent be dropped, grep the rules that would survive for the guidance it carries. Some agents hold an invariant that is also stated elsewhere, and some hold the only copy. Say which it is: "dropping `publishing` loses the bump-and-tag detail but `core` already carries the release invariant" is an actionable recommendation; "drop `publishing`" alone asks the reader to take the risk blind. An emitted rule that is the sole source of a constraint the repository genuinely relies on is not irrelevant, whatever the evidence table says.

Where a fit question turns on config behavior rather than repository contents, test it in the scratch copy from check 2 rather than the real repository — edit its `.rulesrc.json`, reinstall there, and read the result.

---

## 4. Density and bloat

Within what survives checks 1–3, flag low-value content:

- **Over 5120 bytes** — the backend doctor already lists these. Procedural or reference-heavy material belongs in a skill (on demand), not a rule (every turn).
- **Placeholder rules** — a rule whose body is scope description with no actionable instruction is pure cost. Grep for the marker sentence, then open each hit to confirm; the bare word "placeholder" also appears in legitimate guidance:
  ```bash
  grep -rln 'will be expanded in a future release' .claude/rules .codex/rules 2>/dev/null
  ```
- **Cross-target duplication** — the same rule body emitted into several targets is expected and correct; each target loads only its own. Do not report it as duplication. Report duplication only *within* one target's rules directory. Group by hash with `awk`; `uniq -w` and `md5sum` are GNU-only and are absent on macOS:
  ```bash
  find .codex/rules -name '*.md' -exec shasum {} + |
    awk '{ seen[$1] = seen[$1] " " $2 }
         END { for (h in seen) if (split(seen[h], parts, " ") > 1) print seen[h] }'
  ```
- **Target parity** — targets built from the same config should emit the same rule set. A set that differs between two targets means one of them was not regenerated:
  ```bash
  diff <(ls .claude/rules | sed 's/\.md$//') <(ls .codex/rules | sed 's/\.md$//')
  ```

---

## 5. Manifest and index cost

`CLAUDE.md` and `AGENTS.md` carry the generated rule index and the full skill list with descriptions, in every session. Confirm each listed file exists — an index entry pointing at a deleted rule costs tokens and produces a failed read when an agent follows it.

```bash
grep -oE '`\.[a-z]+/rules/[^`]+`' CLAUDE.md AGENTS.md | sed 's/.*`\(.*\)`/\1/' | sort -u |
  while read -r f; do [ -f "$f" ] || echo "indexed but missing: $f"; done
```

---

## Reporting

Produce one report with:

1. **Always-on cost per target** — current bytes and approximate tokens, and the same figures after the recommended changes.
2. **Findings, most expensive first.** Each names files, byte cost, and which check produced it. Distinguish sharply between *stale* (a refresh fixes it), *unowned* (only deletion and reinstall fixes it), and *irrelevant* (a config change fixes it).
3. **Remediation commands**, in dependency order: reinstall first (check 2), then narrow the config (check 3), then trim what remains (check 4). Give the exact invocation — the narrowed `--skill` list, or the exact `.rulesrc.json` edit — not a description of one, and use `ballast upgrade` wherever check 0 found the backend behind the wrapper. Skip any step its check did not justify: when the ownership census is clean and the baseline diff is empty, say so and go straight to the config, rather than prescribing a reinstall that has nothing to do.
4. **User skill and portable SDLC rules** — read-only status per target and bundle file, versions, checksum or reference drift, and remediation. Distinguish `configured`, `observed-compliance`, and `unknown`.
5. **Project control mapping** — applicable portable requirements, including security, linked to concrete project artifacts and actual check results; list missing controls, conflicts, and unverifiable claims separately.
6. **Verification** — re-run applicable checks after any separately authorized remediation and report the unowned count and baseline delta afterwards.

Do not edit generated rule or skill files directly to fix a finding. Ballast-managed output is regenerated from `agents/` and `skills/` in the Ballast repository; a hand edit becomes `drifted` on the next audit and is lost on the next refresh. Fix the config, reinstall, or raise the change upstream.

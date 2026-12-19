<!-- ballast:rule id="typescript/tasks/todo" version="5.24.0" checksum="777748a0d7f9ee1cc8204ddaa92f1ea708e5667cfad369e0b61d8a9770871c25" -->
# Branch-Local TODO Tracking

Manage `tasks/todo.md` during branch work. Consolidate unchecked items into the task system during the PR, then delete the file before merge.

---
Keep `tasks/todo.md` aligned with the structured execution template, and consolidate outstanding work into the configured task system or a user-approved durable artifact during the PR, then delete the file before merge.

## What `tasks/todo.md` Is For

`tasks/todo.md` is the canonical branch-local task artifact. Use it to capture:
- Context, scope, constraints, risks, and acceptance criteria for the current branch.
- Execution checklist items with observable outcomes.
- Test strategy, failure-path coverage, rollback strategy, and completion evidence.
- Small discovered follow-ups that are expected to be resolved in the current branch.

`tasks/todo.md` is not durable external issue tracking. Work that must survive beyond the current branch belongs in the configured task system, with the issue link recorded in `tasks/todo.md`. If no tracker is configured, agree on a durable project artifact before deleting the branch file.

## Lightweight Use

Lightweight tasks may omit optional sections that do not apply, but the file must remain a subset of the structured template. Do not switch to a separate flat checklist format. Keep the sections needed to preserve acceptance criteria, execution checklist, test evidence, and outcome.

## When to Add Items Here vs. Create a Ticket Immediately

Add to `tasks/todo.md` when:
- The item is small and likely to be resolved within the current branch.
- The item is a reminder for the current implementation.
- The item needs short-lived context, test evidence, or rollback notes for this branch.

Create a ticket in the configured task system immediately when:
- The item is clearly out of scope for the current branch.
- The item would block another team member or another piece of work.
- The item is a bug that could affect users now or after release.
- You know you will not resolve it in this branch.

## `tasks/todo.md` Template

```markdown
# Task: <title>

## Context
- Owner:
- Date:
- Mode: <Autonomous|Approval-Required>
- PRD Section:
- Requirement IDs:

## Scope
- In scope:
- Out of scope:

## Acceptance Criteria
- AC1:
- AC2:

## Constraints
- Constraint 1

## Risks and Tradeoffs
- Risk:
- Tradeoff:

## Execution Checklist
- [ ] Step 1 with observable outcome
- [ ] Step 2 with observable outcome

## Test Strategy
- Unit:
- Integration:
- E2E:
- Failure-path tests:
- Requirement-to-test mapping:

## Rollback Strategy
- Trigger:
- Rollback steps:
- Validation after rollback:

## Outcome
- Result:
- Evidence links/commands:
- PRD updates:
```

## `tasks/lessons.md` Template

Use `tasks/lessons.md` for durable learning after corrections, regressions, or repeated failure patterns.

```markdown
# Lessons

## <YYYY-MM-DD> <Short Title>
- Incident/bug:
- Root cause pattern:
- Early signal missed:
- Preventative rule:
- Validation added (test/check/alert):
- Next trigger to detect sooner:
```

## Issue Output Template

Use this strict issue output format when presenting work that needs a decision or durable external tracking.

```markdown
### Issue #N: <Short Description>

**Severity:** <High|Medium|Low>
**User Impact:** <who is affected and how>
**Likelihood:** <High|Medium|Low>
**Time Sensitivity:** <Immediate|This sprint|Backlog>

**Problem**
Concrete explanation with file/line references and example behavior.

**Option A (Recommended)**
- Effort:
- Risk:
- Code Impact:
- Maintenance:

**Option B**
- Effort:
- Risk:
- Code Impact:
- Maintenance:

**Option C (Optional / Do Nothing)**
- Effort:
- Risk:
- Code Impact:
- Maintenance:

**Recommendation**
Explain why Option A is best based on correctness, risk, testability, and maintenance.

**Decision Request**
Proceed with: A (recommended), B, C, or alternate direction?
```

## PR Consolidation and Cleanup

`tasks/todo.md` lives for one branch. Consolidate it during the PR, once review fixes have landed and before the final review request, so the reviewed commit is the one that merges:

1. Check it for unchecked execution items, unresolved acceptance criteria, missing test evidence, and unfinished outcome notes.
2. Triage each remaining item: resolve it now; promote it to the configured task system and list the issue link in the PR description; or remove it only if it is no longer relevant. If `taskSystem` is `none`, record still-relevant follow-up in a user-approved durable project artifact and name it in the PR description. If there is no approved destination, retain `tasks/todo.md` and ask where the follow-up belongs before cleanup or merge.
3. Carry the outcome evidence that matters into the PR description.
4. Delete `tasks/todo.md` so it never reaches the default branch, then get the final review on that commit.

Do not merge while any item is untriaged.

## Important Notes

- `tasks/todo.md` is intentionally lowercase.
- `tasks/todo.md` does not merge into the default branch; the PR description and linked issues or approved project artifact are the durable record.
- Items promoted to tracked issues must have their issue URLs in the PR description before the PR is merged.
- Keep entries short and actionable; move durable design history to the governing PRD, ADR, or issue.

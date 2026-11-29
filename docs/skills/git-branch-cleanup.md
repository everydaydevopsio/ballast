# `git-branch-cleanup`

The `git-branch-cleanup` skill lists local branches, worktrees, and associated GitHub pull requests. It can also plan cleanup of merged branches and worktrees. Cleanup requires approval of the exact branch tips and worktree paths before deletion.

## Install It

Examples:

```bash
pnpm exec ballast-typescript install --target codex --skill git-branch-cleanup
ballast-go install --target claude --skill git-branch-cleanup
ballast install --target opencode --skill git-branch-cleanup --yes
```

## Local inventory and cleanup

- **List only:** report every local branch, linked worktree, and matching PR without changing refs or worktrees.
- **Cleanup:** verify the current GitHub default branch tip, list exact eligible branch SHAs and worktree paths, and ask for approval. Recheck the evidence and paths immediately before each deletion. A changed tip, open PR, dirty worktree, or missing GitHub evidence blocks cleanup.
- Branches qualify when their exact tip is reachable from the verified default branch, or their exact head SHA belongs to a merged PR whose merge commit is reachable from that branch. Fork PRs are matched to the local origin repository.
- After approved cleanup, run a fresh list of the branches and PRs that remain.

Claude and Codex installations include the read-only Python inventory helper, which requires Python 3.10 or newer. Other agent targets use the skill's manual Git and GitHub steps.

## Remote cleanup

When explicitly requested, the skill also inventories remote branches and tracking refs. It asks for approval of the complete deletion set before changing them. It does not prune tracking refs or tags during its read-only preflight.

## Requirements

`git` is required. Without `gh` or current default-branch evidence, the local inventory still works, but PR status is unavailable and no local cleanup is eligible.

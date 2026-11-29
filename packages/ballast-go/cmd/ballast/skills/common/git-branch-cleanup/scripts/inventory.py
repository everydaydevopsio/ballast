#!/usr/bin/env python3
"""Read-only local branch/worktree inventory with GitHub PR merge evidence."""

import argparse
import json
import subprocess
import sys
from pathlib import Path


def run(*args, cwd=None, check=True):
    result = subprocess.run(args, cwd=cwd, text=True, capture_output=True, check=False)
    if check and result.returncode:
        raise RuntimeError(f"{' '.join(args)}: {result.stderr.strip()}")
    return result


def worktrees():
    entries = []
    for block in (
        run("git", "worktree", "list", "--porcelain").stdout.strip().split("\n\n")
    ):
        item = {}
        for line in block.splitlines():
            key, _, value = line.partition(" ")
            item[key] = value if value else True
        if item:
            entries.append(item)
    return entries


def branches():
    output = run(
        "git", "for-each-ref", "--format=%(refname:short)%09%(objectname)", "refs/heads"
    ).stdout
    return [line.split("\t", 1) for line in output.splitlines()]


def ancestor(sha, ref):
    return (
        run("git", "merge-base", "--is-ancestor", sha, ref, check=False).returncode == 0
    )


def github_prs():
    repo = json.loads(
        run("gh", "repo", "view", "--json", "nameWithOwner,defaultBranchRef").stdout
    )
    output = run(
        "gh",
        "pr",
        "list",
        "--state",
        "all",
        "--limit",
        "1000",
        "--json",
        "number,state,headRefName,headRefOid,baseRefName,isCrossRepository,url,mergedAt,mergeCommit",
    ).stdout
    prs = json.loads(output)
    if len(prs) == 1000:
        raise RuntimeError(
            "GitHub PR inventory reached the 1000-PR limit; use paginated API before planning cleanup"
        )
    return repo["nameWithOwner"], repo["defaultBranchRef"]["name"], prs


def comparison_refs(default):
    remotes = run("git", "remote").stdout.splitlines()
    if remotes:
        remote = "origin" if "origin" in remotes else remotes[0]
        ref = f"refs/remotes/{remote}/{default}"
    else:
        ref = f"refs/heads/{default}"
    return (
        [ref]
        if run("git", "rev-parse", "--verify", "--quiet", ref, check=False).returncode
        == 0
        else []
    )


def cleanup_decision(
    name,
    sha,
    default,
    current,
    linked,
    dirty,
    related,
    default_refs,
    github_ok,
    primary,
):
    open_pr = any(p["state"] == "OPEN" for p in related)
    exact_merged = next(
        (
            p
            for p in related
            if p["state"] == "MERGED"
            and p["baseRefName"] == default
            and p["headRefOid"] == sha
            and p.get("mergeCommit")
            and any(ancestor(p["mergeCommit"]["oid"], ref) for ref in default_refs)
        ),
        None,
    )
    in_default = any(ancestor(sha, ref) for ref in default_refs)
    protected = name in (default, current) or any(
        w["worktree"] == primary for w in linked
    )
    eligible = (
        github_ok
        and not protected
        and not open_pr
        and not dirty
        and (in_default or exact_merged is not None)
    )
    reason = (
        "ancestor"
        if in_default
        else (f"exact merged PR #{exact_merged['number']}" if exact_merged else "")
    )
    return eligible, reason


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--mode", choices=("list", "plan"), default="list")
    args = parser.parse_args()

    run("git", "rev-parse", "--show-toplevel")
    current = run("git", "branch", "--show-current").stdout.strip()
    tree = worktrees()
    primary = tree[0]["worktree"]
    try:
        repo, default, prs = github_prs()
        github_ok = True
    except (RuntimeError, json.JSONDecodeError) as exc:
        repo, default, prs, github_ok = "unverified", "unverified", [], False
        print(f"GitHub unavailable: {exc}", file=sys.stderr)
    default_refs = comparison_refs(default) if github_ok else []
    tree_dirty = {}
    for w in tree:
        if "prunable" in w:
            continue
        status = run(
            "git",
            "status",
            "--porcelain",
            "--untracked-files=all",
            cwd=w["worktree"],
            check=False,
        )
        tree_dirty[w["worktree"]] = status.returncode != 0 or bool(status.stdout)
    by_branch = {}
    for pr in prs:
        if not pr["isCrossRepository"]:
            by_branch.setdefault(pr["headRefName"], []).append(pr)

    records = []
    for name, sha in branches():
        linked = [w for w in tree if w.get("branch") == f"refs/heads/{name}"]
        dirty = [w["worktree"] for w in linked if tree_dirty.get(w["worktree"], False)]
        related = sorted(
            by_branch.get(name, []), key=lambda p: p["number"], reverse=True
        )
        eligible, reason = cleanup_decision(
            name,
            sha,
            default,
            current,
            linked,
            dirty,
            related,
            default_refs,
            github_ok,
            primary,
        )
        records.append((name, sha, linked, dirty, related, eligible, reason))

    print(f"# Local branches and worktrees: {repo}\n")
    print(
        f"Default branch: `{default}`. Current branch: `{current}`. Local branches: {len(records)}. Worktrees: {len(tree)}."
    )
    if not github_ok:
        print(
            "\nGitHub PR and squash-merge evidence is unavailable. No cleanup is eligible.\n"
        )
    if args.mode == "plan":
        candidates = [r for r in records if r[5]]
        stale = [w for w in tree if "prunable" in w]
        print(
            f"\n## Cleanup candidates ({len(candidates)} branches; {len(stale)} stale worktree records)\n"
        )
        for name, sha, linked, _, _, _, reason in candidates:
            paths = ", ".join(w["worktree"] for w in linked) or "no linked worktree"
            print(f"- `{name}` at `{sha[:12]}`: {reason}; {paths}")
        for w in stale:
            print(
                f"- Stale worktree metadata: `{w['worktree']}` ({w.get('branch', 'detached')})"
            )
        if not candidates and not stale:
            print("- None")
    print("\n## Worktrees\n")
    print("| Path | Branch | State |\n| --- | --- | --- |")
    for w in tree:
        branch = w.get("branch", "detached").removeprefix("refs/heads/")
        state = (
            "stale metadata"
            if "prunable" in w
            else "dirty"
            if tree_dirty[w["worktree"]]
            else "clean"
        )
        print(f"| `{w['worktree']}` | `{branch}` | {state} |")
    print("\n## Local branches and PRs\n")
    print("| Branch | Worktree | PRs | Cleanup |\n| --- | --- | --- | --- |")
    for name, sha, linked, dirty, related, eligible, reason in records:
        paths = ", ".join(f"`{Path(w['worktree']).name}`" for w in linked) or "—"
        pr_text = (
            "unavailable"
            if not github_ok
            else ", ".join(
                f"[#{p['number']}]({p['url']}) {p['state'].lower()}" for p in related
            )
            or "—"
        )
        cleanup = f"eligible ({reason})" if eligible else "keep"
        if dirty:
            cleanup += "; dirty"
        print(f"| `{name}` | {paths} | {pr_text} | {cleanup} |")


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as exc:
        sys.exit(str(exc))

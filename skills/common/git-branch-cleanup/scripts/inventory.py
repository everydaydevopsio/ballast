#!/usr/bin/env python3
"""Read-only local branch/worktree inventory with GitHub PR merge evidence."""

import argparse
import ast
import json
import re
import subprocess
import sys
from pathlib import Path
from urllib.parse import urlparse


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
            item[key] = (
                decode_git_path(value)
                if key == "worktree" and value.startswith('"')
                else value
                if value
                else True
            )
        if item:
            entries.append(item)
    return entries


def decode_git_path(value):
    decoded = ast.literal_eval(value)
    try:
        return decoded.encode("latin-1").decode("utf-8")
    except UnicodeError:
        return decoded


def branches():
    output = run(
        "git", "for-each-ref", "--format=%(refname)%09%(objectname)", "refs/heads"
    ).stdout
    return [
        (ref.removeprefix("refs/heads/"), sha)
        for ref, sha in (line.split("\t", 1) for line in output.splitlines())
    ]


def ancestor(sha, ref):
    return (
        run("git", "merge-base", "--is-ancestor", sha, ref, check=False).returncode == 0
    )


def github_prs():
    repo = json.loads(
        run(
            "gh",
            "repo",
            "view",
            "--json",
            "url,nameWithOwner,defaultBranchRef,isFork,parent",
        ).stdout
    )
    host = urlparse(repo["url"]).hostname
    if not host:
        raise RuntimeError("GitHub repository URL has no hostname")
    identity = repo["nameWithOwner"]
    if repo["isFork"]:
        parent = repo["parent"]
        identity = f"{parent['owner']['login']}/{parent['name']}"
        default = json.loads(
            run("gh", "api", "--hostname", host, f"repos/{identity}").stdout
        )["default_branch"]
    else:
        default = repo["defaultBranchRef"]["name"]
    output = run(
        "gh",
        "pr",
        "list",
        "--state",
        "all",
        "--limit",
        "1000",
        "--repo",
        identity if host == "github.com" else f"{host}/{identity}",
        "--json",
        "number,state,headRefName,headRefOid,headRepository,baseRefName,isCrossRepository,url,mergedAt,mergeCommit",
    ).stdout
    prs = json.loads(output)
    if len(prs) == 1000:
        raise RuntimeError(
            "GitHub PR inventory reached the 1000-PR limit; use paginated API before planning cleanup"
        )
    tip = json.loads(
        run(
            "gh", "api", "--hostname", host, f"repos/{identity}/git/ref/heads/{default}"
        ).stdout
    )["object"]["sha"]
    return qualified_repo(host, identity), default, tip, prs


def qualified_repo(host, identity):
    return identity.lower() if host == "github.com" else f"{host}/{identity}".lower()


def remote_repo(remote):
    url = run("git", "remote", "get-url", remote).stdout.strip()
    match = re.match(r"(?:[^@/]+@)?([^:/]+):([^/]+/[^/]+?)(?:\.git)?/?$", url)
    if match:
        host, identity = match.groups()
    else:
        parsed = urlparse(url)
        host, identity = parsed.hostname, parsed.path.strip("/")
        if identity.endswith(".git"):
            identity = identity[:-4]
    return (
        qualified_repo(host, identity)
        if host and len(identity.split("/")) == 2
        else None
    )


def comparison_refs(repo, default, tip):
    remotes = run("git", "remote").stdout.splitlines()
    for remote in remotes:
        if remote_repo(remote) != repo.lower():
            continue
        ref = f"refs/remotes/{remote}/{default}"
        result = run("git", "rev-parse", "--verify", "--quiet", ref, check=False)
        if result.returncode == 0 and result.stdout.strip() == tip:
            return [ref]
    return []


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
        repo, default, default_tip, prs = github_prs()
        github_ok = True
    except (RuntimeError, json.JSONDecodeError, OSError, KeyError) as exc:
        repo, default, default_tip, prs, github_ok = (
            "unverified",
            "unverified",
            "",
            [],
            False,
        )
        print(f"GitHub unavailable: {exc}", file=sys.stderr)
    default_refs = comparison_refs(repo, default, default_tip) if github_ok else []
    if github_ok and not default_refs:
        print(
            "Default branch tracking ref is missing, stale, or belongs to another repository; fetch the matching remote and rerun before cleanup.",
            file=sys.stderr,
        )
    tree_dirty = {}
    for w in tree:
        if "prunable" in w:
            continue
        try:
            status = run(
                "git",
                "status",
                "--porcelain",
                "--untracked-files=all",
                cwd=w["worktree"],
                check=False,
            )
            tree_dirty[w["worktree"]] = status.returncode != 0 or bool(status.stdout)
        except OSError:
            tree_dirty[w["worktree"]] = True
    remotes = run("git", "remote").stdout.splitlines()
    origin = "origin" if "origin" in remotes else (remotes[0] if remotes else None)
    head_repo = remote_repo(origin) if origin else None
    by_branch = {}
    for pr in prs:
        pr_repo = (pr.get("headRepository") or {}).get("nameWithOwner")
        if not pr_repo and not pr.get("isCrossRepository"):
            pr_repo = repo
        if pr_repo and repo.count("/") == 2 and pr_repo.count("/") == 1:
            pr_repo = f"{repo.split('/')[0]}/{pr_repo}"
        if head_repo and pr_repo and pr_repo.lower() == head_repo:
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
            github_ok and bool(default_refs) and bool(head_repo),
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

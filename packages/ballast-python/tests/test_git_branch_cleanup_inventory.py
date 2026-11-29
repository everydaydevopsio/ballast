import importlib.util
import io
import json
import unittest
from contextlib import redirect_stdout
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch


spec = importlib.util.spec_from_file_location(
    "inventory",
    Path(__file__).parents[1]
    / "ballast/skills/common/git-branch-cleanup/scripts/inventory.py",
)
inventory = importlib.util.module_from_spec(spec)
spec.loader.exec_module(inventory)


class CleanupDecisionTests(unittest.TestCase):
    def decide(self, **changes):
        values = dict(
            name="feature",
            sha="new-tip",
            default="main",
            current="other",
            linked=[],
            dirty=[],
            related=[],
            default_refs=["origin/main"],
            github_ok=True,
            primary="/repo",
        )
        values.update(changes)
        return inventory.cleanup_decision(**values)

    @patch.object(
        inventory, "ancestor", side_effect=lambda sha, ref: sha == "merged-commit"
    )
    def test_exact_merged_pr_allows_squash_cleanup(self, _):
        pr = dict(
            state="MERGED",
            baseRefName="main",
            headRefOid="new-tip",
            mergeCommit={"oid": "merged-commit"},
            number=42,
        )
        self.assertEqual(self.decide(related=[pr]), (True, "exact merged PR #42"))
        self.assertFalse(self.decide(related=[dict(pr, headRefOid="old-tip")])[0])
        self.assertFalse(self.decide(related=[dict(pr, baseRefName="develop")])[0])
        self.assertFalse(self.decide(related=[dict(pr, mergeCommit=None)])[0])

    @patch.object(inventory, "ancestor", return_value=True)
    def test_ancestor_stays_protected_when_open_dirty_or_checked_out(self, _):
        self.assertTrue(self.decide()[0])
        self.assertFalse(self.decide(related=[dict(state="OPEN")])[0])
        self.assertFalse(self.decide(dirty=["/worktree"])[0])
        self.assertFalse(self.decide(name="other")[0])
        self.assertFalse(self.decide(name="main")[0])
        self.assertFalse(self.decide(linked=[{"worktree": "/repo"}])[0])
        self.assertFalse(self.decide(github_ok=False)[0])

    @patch.object(inventory, "run")
    def test_comparison_ref_requires_matching_repo_and_current_tip(self, call):
        def fake_run(*args, **_):
            if args == ("git", "remote"):
                return SimpleNamespace(stdout="origin\nupstream\n", returncode=0)
            if args == ("git", "remote", "get-url", "origin"):
                return SimpleNamespace(
                    stdout="git@github.com:fork/ballast.git\n", returncode=0
                )
            if args == ("git", "remote", "get-url", "upstream"):
                return SimpleNamespace(
                    stdout="https://github.com/everydaydevopsio/ballast.git\n",
                    returncode=0,
                )
            if args[:4] == ("git", "rev-parse", "--verify", "--quiet"):
                return SimpleNamespace(stdout="current-tip\n", returncode=0)
            raise AssertionError(args)

        call.side_effect = fake_run
        self.assertEqual(
            inventory.comparison_refs(
                "everydaydevopsio/ballast", "main", "current-tip"
            ),
            ["refs/remotes/upstream/main"],
        )
        self.assertEqual(
            inventory.comparison_refs("everydaydevopsio/ballast", "main", "new-tip"), []
        )

    @patch.object(inventory, "run")
    def test_branch_name_is_stable_when_tag_has_same_name(self, call):
        call.return_value = SimpleNamespace(
            stdout="refs/heads/release\ttip\n", returncode=0
        )
        self.assertEqual(inventory.branches(), [("release", "tip")])
        self.assertIn("%(refname)", call.call_args.args[2])

    @patch.object(inventory, "run", side_effect=FileNotFoundError("gh"))
    def test_missing_gh_is_an_os_error(self, _):
        with self.assertRaises(OSError):
            inventory.github_prs()

    @patch.object(inventory, "github_prs", side_effect=FileNotFoundError("gh"))
    @patch.object(
        inventory,
        "worktrees",
        return_value=[{"worktree": "/repo", "branch": "refs/heads/main"}],
    )
    @patch.object(inventory, "branches", return_value=[["main", "tip"]])
    @patch.object(inventory, "run")
    def test_missing_gh_keeps_inventory_read_only(self, call, *_):
        call.return_value = SimpleNamespace(stdout="", returncode=0)
        output = io.StringIO()
        with (
            patch("sys.argv", ["inventory.py", "--mode", "plan"]),
            redirect_stdout(output),
        ):
            inventory.main()
        self.assertIn("No cleanup is eligible", output.getvalue())
        self.assertIn("Cleanup candidates (0 branches", output.getvalue())

    @patch.object(inventory, "run")
    def test_fork_uses_parent_prs_and_default_tip(self, call):
        calls = []

        def fake_run(*args, **_):
            calls.append(args)
            if args[:3] == ("gh", "repo", "view"):
                value = {
                    "url": "https://github.com/fork/ballast",
                    "nameWithOwner": "fork/ballast",
                    "isFork": True,
                    "parent": {"owner": {"login": "upstream"}, "name": "ballast"},
                }
            elif args == (
                "gh",
                "api",
                "--hostname",
                "github.com",
                "repos/upstream/ballast",
            ):
                value = {"default_branch": "main"}
            elif args == (
                "gh",
                "api",
                "--hostname",
                "github.com",
                "repos/upstream/ballast/git/ref/heads/main",
            ):
                value = {"object": {"sha": "tip"}}
            else:
                value = []
            return SimpleNamespace(stdout=json.dumps(value), returncode=0)

        call.side_effect = fake_run
        self.assertEqual(
            inventory.github_prs(), ("upstream/ballast", "main", "tip", [])
        )
        self.assertTrue(
            any("--repo" in args and "upstream/ballast" in args for args in calls)
        )

    @patch.object(inventory, "run")
    def test_pr_limit_blocks_incomplete_cleanup_evidence(self, call):
        call.side_effect = [
            SimpleNamespace(
                stdout=json.dumps(
                    {
                        "url": "https://github.com/owner/repo",
                        "nameWithOwner": "owner/repo",
                        "isFork": False,
                        "defaultBranchRef": {"name": "main"},
                    }
                )
            ),
            SimpleNamespace(stdout=json.dumps([{}] * 1000)),
        ]
        with self.assertRaisesRegex(RuntimeError, "1000-PR limit"):
            inventory.github_prs()

    @patch.object(inventory, "run")
    def test_remote_url_formats(self, call):
        for url, expected in (
            ("git@github.com:owner/repo.git", "owner/repo"),
            ("ssh://git@github.com:22/owner/repo.git", "owner/repo"),
            ("https://ghe.example.com/owner/repo.git", "ghe.example.com/owner/repo"),
        ):
            call.return_value = SimpleNamespace(stdout=url, returncode=0)
            self.assertEqual(inventory.remote_repo("origin"), expected)

    @patch.object(inventory, "run")
    def test_quoted_worktree_path(self, call):
        call.return_value = SimpleNamespace(
            stdout='worktree "/tmp/space\\nname"\nHEAD abc\nbranch refs/heads/feature\n',
            returncode=0,
        )
        self.assertEqual(inventory.worktrees()[0]["worktree"], "/tmp/space\nname")
        self.assertEqual(inventory.decode_git_path('"/tmp/\\303\\251"'), "/tmp/é")
        self.assertEqual(inventory.decode_git_path('"/tmp/é"'), "/tmp/é")


if __name__ == "__main__":
    unittest.main()

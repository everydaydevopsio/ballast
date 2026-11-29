import importlib.util
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch


spec = importlib.util.spec_from_file_location(
    "inventory", Path(__file__).with_name("inventory.py")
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
    def test_remote_tracking_ref_takes_precedence_over_local_default(self, call):
        def fake_run(*args, **_):
            if args == ("git", "remote"):
                return SimpleNamespace(stdout="origin\n", returncode=0)
            if args[:4] == ("git", "rev-parse", "--verify", "--quiet"):
                return SimpleNamespace(stdout="", returncode=0)
            raise AssertionError(args)

        call.side_effect = fake_run
        self.assertEqual(
            inventory.comparison_refs("main"), ["refs/remotes/origin/main"]
        )
        self.assertNotIn(
            "refs/heads/main",
            [args[0][4] for args in call.call_args_list if len(args[0]) > 4],
        )


if __name__ == "__main__":
    unittest.main()

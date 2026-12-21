import importlib.util
import json
import subprocess
import sys
from pathlib import Path
import unittest
import tempfile


spec = importlib.util.spec_from_file_location("release_policy", Path(__file__).with_name("release-policy.py"))
policy = importlib.util.module_from_spec(spec)
spec.loader.exec_module(policy)


def released(tag, **fields):
    return {"tag_name": tag, **fields}


class ReleasePolicyTests(unittest.TestCase):
    def test_preview_never_moves_stable_tags(self):
        for stage in ("alpha", "beta", "rc"):
            result = policy.plan(f"v1.1.0-{stage}.1", "refs/heads/main", "1.1", [released("v1.0.3")])
            self.assertTrue(result["prerelease"])
            self.assertEqual(result["minor_tag"], "")
            self.assertFalse(result["promote_latest"])
            with self.assertRaises(ValueError):
                policy.plan(f"v1.1.0-{stage}.1", "refs/heads/main", "1.1", [], True)

    def test_maintenance_continues_after_next_minor(self):
        history = [released("v1.0.4"), released("v1.1.0")]
        result = policy.plan("v1.0.5", "refs/heads/stable", "1.0", history)
        self.assertEqual(result["minor_tag"], "1.0")
        self.assertFalse(result["promote_latest"])
        with self.assertRaises(ValueError):
            policy.plan("v1.0.5", "refs/heads/stable", "1.0", history, True)

    def test_highest_stable_is_promoted_automatically(self):
        history = [released("v1.0.9"), released("v1.1.0-rc.2", prerelease=True)]
        self.assertTrue(policy.plan("v1.1.0", "refs/heads/stable", "1.1", history)["promote_latest"])
        self.assertTrue(policy.plan("v1.1.0", "refs/heads/stable", "1.1", history, True)["promote_latest"])
        history += [released("v1.1.0"), released("v1.2.0-alpha.3", prerelease=True)]
        self.assertTrue(policy.plan("v1.1.1", "refs/heads/stable", "1.1", history)["promote_latest"])

    def test_published_latest_uses_numeric_stable_versions(self):
        history = [released("v1.1.9"), released("v1.1.10"), released("v1.2.0-alpha.3"),
                   released("v2.0.0", draft=True), released("v3.0.0", prerelease=True),
                   released("old-tag")]
        self.assertEqual(policy.latest_published(history), "v1.1.10")
        with self.assertRaises(ValueError):
            policy.latest_published([released("v1.2.0-rc.1", prerelease=True)])

    def test_default_download_during_the_1_3_cycle(self):
        history = [released("v1.2.0"), released("v1.1.4"), released("v1.3.0-alpha.1", prerelease=True)]
        self.assertEqual(policy.latest_published(history), "v1.2.0")
        current_patch = policy.plan("v1.2.1", "refs/heads/stable", "1.2", history)
        self.assertTrue(current_patch["promote_latest"])
        self.assertEqual(current_patch["minor_tag"], "1.2")

    def test_rejects_wrong_branch_line_and_noncanonical_versions(self):
        for version, ref, line in [
            ("v1.1.0", "refs/heads/main", "1.1"),
            ("v1.1.0", "refs/heads/release/1.1", "1.1"),
            ("v1.1.0-beta.1", "refs/heads/stable", "1.1"),
            ("v1.1.0", "refs/heads/feature", "1.1"),
            ("v1.0.4", "refs/heads/stable", "1.1"),
            ("v1.01.0", "refs/heads/stable", "1.1"),
            ("v1.1.0-beta.01", "refs/heads/main", "1.1"),
            ("v1.1.0-beta.1", "refs/heads/release/1.1", "1.1"),
        ]:
            with self.subTest(version=version, ref=ref), self.assertRaises(ValueError):
                policy.plan(version, ref, line, [])

    def test_no_republishing_or_minor_tag_regression(self):
        history = [released("v1.0.5"), released("v1.1.0")]
        for version in ("v1.0.5", "v1.0.4"):
            with self.assertRaises(ValueError):
                policy.plan(version, "refs/heads/stable", "1.0", history)
        with self.assertRaises(ValueError):
            policy.plan("v1.1.0-beta.1", "refs/heads/main", "1.1", [released("v1.1.0-beta.1", prerelease=True)])

    def test_native_downloads_for_stable_and_beta_1_1(self):
        for tag, expected in (("v1.1.0", True), ("v1.1.4", True), ("v1.1.0-beta.2", True),
                              ("v1.1.0-alpha.8", False), ("v1.0.9", False),
                              ("v1.2.0-beta.1", True), ("v1.2.0-beta.2", True), ("v1.2.0", True), ("v1.2.0-alpha.4", False)):
            with self.subTest(tag=tag):
                branch = "main" if "-" in tag else "stable"
                result = policy.plan(tag, f"refs/heads/{branch}", tag[1:4], [])
                self.assertEqual(result["native_apps"], expected)

    def test_numeric_precedence(self):
        result = policy.plan("v1.10.0", "refs/heads/stable", "1.10", [released("v1.9.9")], True)
        self.assertTrue(result["promote_latest"])

    def test_maintenance_branch_never_promotes_or_accepts_a_preview(self):
        ref = "refs/heads/release/1.2"
        history = [released("v1.2.3"), released("v1.3.3")]
        result = policy.plan("v1.2.4", ref, "1.2", history)
        self.assertEqual(result, dict(version="v1.2.4", minor_tag="1.2", promote_latest=False,
                                      native_apps=True, prerelease=False))
        for version, line, prior, promote in [
            ("v1.2.4", "1.2", history, True),
            ("v1.2.4", "1.2", [], False),
            ("v1.2.4", "1.2", [released("v1.2.3"), released("v1.3.3", draft=True)], False),
            ("v1.2.4", "1.2", [released("v1.3.0-beta.1")], False),
            ("v1.2.4-rc.1", "1.2", history, False),
            ("v1.2.3", "1.2", history, False),
            ("v1.2.2", "1.2", history, False),
            ("v1.1.5", "1.1", history, False),
            ("v1.3.4", "1.3", history, False),
        ]:
            with self.subTest(version=version, prior=prior), self.assertRaises(ValueError):
                policy.plan(version, ref, line, prior, promote)

    def test_maintenance_checkout_refuses_current_and_other_branches(self):
        releases = json.dumps([[released("v1.2.3"), released("v1.3.3")]])
        command = [sys.executable, str(Path(policy.__file__)), "v1.2.4"]
        for branch in ("main", "stable", "release/1.1", "release/1.20"):
            with self.subTest(branch=branch):
                result = subprocess.run(command + ["refs/heads/" + branch], input=releases,
                                        capture_output=True, text=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("only from release/1.2", result.stderr)
        result = subprocess.run(command + ["refs/heads/release/1.2"], input=releases,
                                capture_output=True, text=True, check=True)
        plan = json.loads(result.stdout)
        self.assertFalse(plan["promote_latest"])
        self.assertEqual(plan["minor_tag"], "1.2")

    def test_release_notes_select_the_exact_version_before_building(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "docs").mkdir()
            path = root / "docs/RELEASE-NOTES.md"
            path.write_text("# v1.3.10\nDifferent patch\n# v1.3.1\n\nFixes\n## Upgrade\nSafe\n# v1.3.0\nOld")
            self.assertEqual(policy.release_notes("v1.3.1", root), "Fixes\n## Upgrade\nSafe\n")
            for invalid in ("# v1.3.10\nOther", "# v1.3.1\n  \n# v1.3.0\nOld", "# v1.3.1\nA\n# v1.3.1\nB"):
                path.write_text(invalid)
                with self.subTest(invalid=invalid), self.assertRaises(ValueError):
                    policy.release_notes("v1.3.1", root)

    def test_mislabelled_release_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            files = {
                "cmd/antennarr/main.go": 'slog.Info("tuner starting", "version", "v1.1.0-beta.1")',
                "internal/admin/index.html": '<footer class="build-footer">v1.1.0-beta.1 · test</footer>',
                "Dockerfile": 'ARG VERSION=v1.1.0-beta.1\n',
            }
            for name, content in files.items():
                (root / name).parent.mkdir(parents=True, exist_ok=True)
                (root / name).write_text(content)
            policy.verify_source("v1.1.0-beta.1", root)
            with self.assertRaises(ValueError):
                policy.verify_source("v1.1.0", root)
            (root / "Dockerfile").write_text('ARG VERSION=v1.0.3\n')
            with self.assertRaises(ValueError):
                policy.verify_source("v1.1.0-beta.1", root)


if __name__ == "__main__":
    unittest.main()

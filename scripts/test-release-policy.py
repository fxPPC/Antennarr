import importlib.util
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

    def test_beta_1_3_builds_all_platforms_without_promoting_stable(self):
        version = "v1.3.0-beta.1"
        ref = "refs/heads/main"
        stable = [released("v1.2.2")]
        beta = policy.plan(version, ref, "1.3", stable)
        self.assertTrue(beta["native_apps"])
        self.assertTrue(beta["prerelease"])
        self.assertFalse(beta["promote_latest"])
        self.assertEqual(beta["minor_tag"], "")
        with self.assertRaises(ValueError):
            policy.plan(version, "refs/heads/1.3", "1.3", stable)

    def test_1_4_beta_and_stable_assets_and_tags(self):
        history = [released("v1.3.3"), released("v1.4.0-beta.1", prerelease=True)]
        version = "v1.4.0-beta.2"
        beta = policy.plan(version, "refs/heads/main", "1.4", history)
        self.assertTrue(beta["native_apps"])
        self.assertTrue(beta["linux_binaries"])
        self.assertTrue(beta["prerelease"])
        self.assertFalse(beta["promote_latest"])
        self.assertEqual(beta["minor_tag"], "")
        with self.assertRaises(ValueError):
            policy.plan(version, "refs/heads/main", "1.4", history, True)
        with self.assertRaises(ValueError):
            policy.plan(version, "refs/heads/stable", "1.4", history)
        history.append(released(version, prerelease=True))
        self.assertEqual(policy.latest_published(history), "v1.3.3")
        stable = policy.plan("v1.4.0", "refs/heads/stable", "1.4", history)
        self.assertTrue(stable["native_apps"])
        self.assertTrue(stable["linux_binaries"])
        self.assertFalse(stable["prerelease"])
        self.assertTrue(stable["promote_latest"])
        self.assertEqual(stable["minor_tag"], "1.4")

    def test_legacy_linux_packages_and_non_beta_previews(self):
        self.assertFalse(policy.plan("v1.2.4", "refs/heads/stable", "1.2", [])["linux_binaries"])
        self.assertTrue(policy.plan("v1.3.3", "refs/heads/stable", "1.3", [])["linux_binaries"])
        for stage in ("alpha", "rc"):
            preview = policy.plan(f"v1.4.0-{stage}.1", "refs/heads/main", "1.4", [])
            self.assertFalse(preview["native_apps"])
            self.assertTrue(preview["linux_binaries"])

    def test_numeric_precedence(self):
        result = policy.plan("v1.10.0", "refs/heads/stable", "1.10", [released("v1.9.9")], True)
        self.assertTrue(result["promote_latest"])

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

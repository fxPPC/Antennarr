"""Verify dangerous publication requests stop before any GitHub write."""
from pathlib import Path
import json
import os
import subprocess
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().parents[1] / 'publish-github-alpha.sh'
SHA = 'a' * 40
VERSION = 'v1.2.0-alpha.4'


class PublicationTests(unittest.TestCase):
    def rejected(self, ref, testing_sha, latest, *, prerelease=False, draft=False, after=None):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            (root / 'candidate').mkdir()
            (root / 'docs').mkdir()
            (root / 'docs/V1.2-ALPHA.4.md').write_text('Fixture release notes')
            command = root / 'gh'
            command.write_text("""#!/bin/sh
echo "$*" >> "$RUNNER_TEMP/calls"
case "$2" in
  */git/ref/heads/testing/v1.2) echo "$MOCK_TESTING";;
  */releases/latest)
    if test -f "$RUNNER_TEMP/latest-read"; then echo "$MOCK_AFTER"; else echo "$MOCK_LATEST"; fi
    touch "$RUNNER_TEMP/latest-read";;
  --paginate)
    test -n "$MOCK_AFTER" || exit 99
    printf '[[{"tag_name":"%s","target_commitish":"%s","prerelease":true,"draft":false}]]\\n' "$VERSION" "$GITHUB_SHA";;
  *) exit 99;;
esac
""")
            command.chmod(0o755)
            env = dict(os.environ, PATH=str(root) + os.pathsep + os.environ['PATH'],
                       RUNNER_TEMP=temp, GITHUB_WORKSPACE=temp, VERSION=VERSION,
                       GITHUB_REPOSITORY='example/fixture', GITHUB_SHA=SHA,
                       GITHUB_REF=ref, BASELINE='v1.1.0', MOCK_TESTING=testing_sha,
                       MOCK_LATEST=json.dumps(dict(tag_name=latest, prerelease=prerelease, draft=draft)),
                       MOCK_AFTER=json.dumps(dict(tag_name=after, prerelease=False, draft=False)) if after else '')
            result = subprocess.run(['bash', str(SCRIPT)], env=env, capture_output=True)
            self.assertNotEqual(result.returncode, 0)
            log = root / 'calls'
            return log.read_text().splitlines() if log.exists() else []

    def test_testing_branch_builds_without_publishing(self):
        self.assertEqual(self.rejected('refs/heads/testing/v1.2', SHA, 'v1.1.0'), [])

    def test_previous_alpha_marker_does_not_publish_this_candidate(self):
        self.assertEqual(self.rejected('refs/heads/release-candidate/v1.2.0-alpha.3', SHA, 'v1.1.0'), [])

    def test_outdated_candidate_stops_before_release_requests(self):
        calls = self.rejected('refs/heads/release-candidate/' + VERSION, 'b' * 40, 'v1.1.0')
        self.assertEqual(len(calls), 1)
        self.assertIn('/git/ref/heads/testing/v1.2', calls[0])

    def test_next_stable_allows_candidate_to_reach_the_release_lookup(self):
        calls = self.rejected('refs/heads/release-candidate/' + VERSION, SHA, 'v1.1.1')
        self.assertEqual(len(calls), 3)
        self.assertIn('releases?per_page=100', calls[-1])

    def test_unstable_latest_stops_before_release_writes(self):
        for tag, fields in ((VERSION, {}), ('v1.1.1', dict(prerelease=True)), ('v1.1.1', dict(draft=True))):
            with self.subTest(tag=tag, fields=fields):
                calls = self.rejected('refs/heads/release-candidate/' + VERSION, SHA, tag, **fields)
                self.assertEqual(len(calls), 2)
                self.assertIn('/releases/latest', calls[-1])

    def test_latest_can_advance_during_an_alpha_upload(self):
        for after in ('v1.1.1', 'v1.1.10'):
            calls = self.rejected('refs/heads/release-candidate/' + VERSION, SHA, 'v1.1.1', after=after)
            self.assertIn('/releases/tags/' + VERSION, calls[-1])
        calls = self.rejected('refs/heads/release-candidate/' + VERSION, SHA, 'v1.1.1', after='v1.1.0')
        self.assertIn('/releases/latest', calls[-1])


if __name__ == '__main__':
    unittest.main()

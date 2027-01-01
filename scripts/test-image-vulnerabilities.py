import importlib.util
import json
import subprocess
import sys
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('gate', Path(__file__).with_name('check-image-vulnerabilities.py'))
gate = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gate)

class GateTests(unittest.TestCase):
    def test_only_fixable_high_and_critical_block(self):
        matches = [{'vulnerability': {'severity': severity, 'fix': {'state': state}}}
                   for severity in ['Critical', 'High', 'Medium', 'Low']
                   for state in ['fixed', 'not-fixed', 'unknown']]
        self.assertEqual(len(gate.blocking_findings({'matches': matches})), 2)
    def test_clean_release_rejects_every_finding(self):
        matches = [{'vulnerability': {'severity': severity, 'fix': {'state': state}}}
                   for severity in ['Critical', 'High', 'Medium', 'Low', 'Unknown']
                   for state in ['fixed', 'not-fixed', 'unknown']]
        self.assertEqual(gate.blocking_findings({'matches': matches}, require_clean=True), matches)
        self.assertEqual(gate.blocking_findings({'matches': []}, require_clean=True), [])
    def test_ignored_findings_block_clean_releases_even_without_a_review(self):
        report = {'matches': [], 'ignoredMatches': [{'appliedIgnoreRules': []}]}
        with self.assertRaisesRegex(ValueError, 'ignored findings'):
            gate.blocking_findings(report, require_clean=True)
        self.assertEqual(gate.blocking_findings({'matches': [], 'ignoredMatches': []}, True), [])
        self.assertEqual(gate.blocking_findings(report), [])

    def test_review_is_exact_and_does_not_hide_new_findings(self):
        approved = {'id': 'CVE-test', 'package': 'ffmpeg', 'version': '1', 'severity': 'High'}
        match = {'vulnerability': {'id': 'CVE-test', 'severity': 'High', 'fix': {'state': ''}},
                 'artifact': {'name': 'ffmpeg', 'version': '1'}}
        self.assertEqual(gate.blocking_findings({'matches': [match]}, True, [approved]), [])
        self.assertEqual(gate.blocking_findings({'matches': [match]}, True), [match])
        match['artifact']['version'] = '2'
        self.assertEqual(gate.blocking_findings({'matches': [match]}, True, [approved]), [match])
        match['artifact']['version'] = '1'
        match['vulnerability']['fix']['state'] = 'fixed'
        self.assertEqual(gate.blocking_findings({'matches': [match]}, True, [approved]), [match])

    def test_exact_review_rejects_missing_duplicate_and_newly_fixable_findings(self):
        approvals = [{'id': 'CVE-test', 'package': 'pkg', 'version': '1', 'severity': 'Low'}]
        match = {'vulnerability': {'id': 'CVE-test', 'severity': 'Low', 'fix': {'versions': ['2']}},
                 'artifact': {'name': 'pkg', 'version': '1'}}
        self.assertTrue(gate.exact_review({'matches': [match]}, approvals))
        self.assertFalse(gate.exact_review({'matches': [match], 'ignoredMatches': [match]}, approvals))
        self.assertFalse(gate.exact_review({'matches': []}, approvals))
        self.assertFalse(gate.exact_review({'matches': [match, match]}, approvals))
        self.assertEqual(gate.blocking_findings({'matches': [match]}, True, approvals), [match])

    def test_missing_fix_metadata_or_available_update_blocks_reviewed_finding(self):
        approved = {'id': 'CVE-test', 'package': 'pkg', 'version': '1', 'severity': 'High'}
        match = {'vulnerability': {'id': 'CVE-test', 'severity': 'High'},
                 'artifact': {'name': 'pkg', 'version': '1'}}
        report = {'matches': [match]}
        self.assertTrue(gate.exact_review(report, [approved]))
        self.assertEqual(gate.blocking_findings(report, True, [approved]), [match])
        match['vulnerability']['fix'] = {'versions': [], 'available': [{'version': '2'}]}
        self.assertEqual(gate.blocking_findings(report, True, [approved]), [match])

    def test_missing_fix_metadata_reports_the_blocked_package(self):
        match = {'vulnerability': {'id': 'CVE-test', 'severity': 'High'},
                 'artifact': {'name': 'pkg', 'version': '1'}}
        result = subprocess.run([sys.executable, gate.__file__, '--require-clean'],
                                input=json.dumps({'matches': [match]}), text=True, capture_output=True)
        self.assertEqual(result.returncode, 1)
        self.assertIn('CVE-test: pkg 1 -> missing fix metadata', result.stdout)
        self.assertIn('1 blocking', result.stdout)
        self.assertEqual(result.stderr, '')

    def test_incomplete_report_fails_closed(self):
        for report in [{}, {'matches': None}, {'matches': {}}]:
            with self.assertRaises(ValueError):
                gate.blocking_findings(report)
    def test_valid_empty_report(self):
        self.assertEqual(gate.blocking_findings({'matches': []}), [])

unittest.main()

"""Regression tests for reading the hosted Windows firewall before an installer smoke test."""
import hashlib
import tempfile
import json
from pathlib import Path
import runpy
import subprocess
import sys
import unittest
from unittest.mock import patch

firewall_state = runpy.run_path(str(Path(__file__).with_name("test-native.py")))["firewall_state"]
STATE = {"privateEnabled": True, "activeProfiles": 2, "rule": None}


class InstallerVerificationTests(unittest.TestCase):
    def test_candidate_is_staged_only_with_matching_build_digest(self):
        stage = runpy.run_path(str(Path(__file__).with_name("test-native.py")))["stage_windows_installer"]
        with tempfile.TemporaryDirectory() as scratch:
            root = Path(scratch)
            archive = root / "build.exe"
            archive.write_bytes(b"packaging fixture")
            for expected in (None, "invalid", "0" * 64):
                with self.assertRaises(ValueError):
                    stage(archive, root, expected)
                self.assertFalse((root / "candidate-setup.exe").exists())
            verified = stage(archive, root, hashlib.sha256(archive.read_bytes()).hexdigest())
            self.assertEqual(verified.name, "candidate-setup.exe")
            self.assertEqual(verified.read_bytes(), archive.read_bytes())


class FirewallStateTests(unittest.TestCase):
    def test_reads_state_once(self):
        with patch.object(subprocess, "check_output", return_value=json.dumps(STATE)) as query:
            self.assertEqual(firewall_state(), STATE)
        query.assert_called_once()

    def test_timed_out_process_is_reaped_before_retry(self):
        check_output, popen = subprocess.check_output, subprocess.Popen
        children = []

        def record_process(*args, **kwargs):
            child = popen(*args, **kwargs)
            children.append(child)
            return child

        def cold_query(*args, **kwargs):
            if children:
                self.assertIsNotNone(children[0].returncode)
                return json.dumps(STATE)
            # Exercise the real check_output timeout and cleanup with a short-lived fixture.
            return check_output([sys.executable, "-c", "import time; time.sleep(30)"], timeout=0.1)

        with patch.object(subprocess, "Popen", side_effect=record_process), \
             patch.object(subprocess, "check_output", side_effect=cold_query) as query:
            self.assertEqual(firewall_state(), STATE)
        self.assertEqual(len(children), 1)
        self.assertEqual(query.call_count, 2)

    def test_repeated_timeout_fails(self):
        error = subprocess.TimeoutExpired(["powershell.exe"], 60)
        with patch.object(subprocess, "check_output", side_effect=error) as query:
            with self.assertRaisesRegex(RuntimeError, "Windows firewall state query timed out twice") as failure:
                firewall_state()
        self.assertIs(failure.exception.__cause__, error)
        self.assertEqual(query.call_count, 2)

    def test_query_errors_and_invalid_output_fail_immediately(self):
        with patch.object(subprocess, "check_output", side_effect=subprocess.CalledProcessError(1, "powershell.exe")) as query:
            with self.assertRaises(subprocess.CalledProcessError):
                firewall_state()
        query.assert_called_once()
        with patch.object(subprocess, "check_output", return_value="invalid") as query:
            with self.assertRaises(json.JSONDecodeError):
                firewall_state()
        query.assert_called_once()


if __name__ == "__main__":
    unittest.main()

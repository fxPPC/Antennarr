"""Regression tests for the disposable upgrade installations."""
import importlib.util
from pathlib import Path
import socket
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("alpha13", Path(__file__).with_name("alpha13-upgrade.py"))
alpha13 = importlib.util.module_from_spec(spec)
spec.loader.exec_module(alpha13)
compat = alpha13.compat


class ListenerTests(unittest.TestCase):
    def test_avoids_the_hosts_outgoing_ports(self):
        for first, last in [(32768, 60999), (1024, 49151)]:
            with self.subTest(first=first), patch.object(Path, "read_text", return_value=f"{first} {last}"):
                ports = compat.listener_ports()
                self.assertEqual(len(set(ports)), 3)
                self.assertTrue(all(16384 <= p <= 65535 and not first <= p <= last for p in ports))

    def test_skips_an_occupied_listener(self):
        with socket.socket() as busy:
            busy.bind(("127.0.0.1", 0))
            busy.listen()
            available = compat.listener_ports()
            candidates = [busy.getsockname()[1], *available]
            with patch.object(compat.secrets.SystemRandom, "sample", return_value=candidates):
                self.assertEqual(compat.listener_ports(), available)


class UpgradeTests(unittest.TestCase):
    @staticmethod
    def snapshot(**settings):
        return {"tuner": {"settings": settings}, "guide_subscription": {"channel": "fixture"}}

    def test_older_default_and_explicit_guide_maintenance_are_equivalent(self):
        expected = self.snapshot(roster_target=11)
        alpha13.check_candidate(self.snapshot(roster_target=11), expected, "original")
        alpha13.check_candidate(self.snapshot(roster_target=11, xmltv_disabled=False), expected, "upgrade")
        self.assertEqual(expected, self.snapshot(roster_target=11))

    def test_rejects_unexpected_changes(self):
        expected = self.snapshot(roster_target=11)
        for current in [self.snapshot(roster_target=11, xmltv_disabled=True),
                        self.snapshot(roster_target=11, xmltv_disabled=0),
                        self.snapshot(roster_target=11, other=False),
                        self.snapshot(roster_target=12, xmltv_disabled=False),
                        self.snapshot(xmltv_disabled=False),
                        {**expected, "guide_subscription": {}}]:
            with self.subTest(current=current), self.assertRaises(RuntimeError):
                alpha13.check_candidate(current, expected, "upgrade")


if __name__ == "__main__":
    unittest.main()

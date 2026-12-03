#!/usr/bin/env python3
"""Exercise the universal packager with small, signed Mach-O bundles."""
from contextlib import redirect_stderr
from importlib import import_module
import io
from pathlib import Path
import plistlib
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

builder = import_module("build-macos-universal")


class DiskImageTests(unittest.TestCase):
    def test_create_retries_only_a_busy_image_and_preserves_verified_output(self):
        busy = "hdiutil: create failed - Resource busy\n"
        denied = "hdiutil: create failed - Permission denied\n"
        cases = [
            ([busy, None], False, [5]),
            ([busy + "hdiutil: WARNING: deprecated option\n", None], False, [5]),
            ([busy, busy, None], False, [5, 10]),
            ([busy, busy, busy], False, [5, 10]),
            ([denied], False, []),
            ([busy + denied], False, []),
            ([None], True, []),
        ]
        for failures, bad_checksum, delays in cases:
            with self.subTest(failures=failures, bad_checksum=bad_checksum), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                layout = root / "layout"
                layout.mkdir()
                image = root / "verified.dmg"
                image.write_bytes(b"previous verified image")
                errors = iter(failures)
                commands = []

                def hdiutil(args, **kwargs):
                    self.assertEqual(args[0], "/usr/bin/hdiutil")
                    commands.append(args[1])
                    candidate = args[-1]
                    self.assertNotEqual(candidate, image)
                    if args[1] == "create":
                        self.assertFalse(candidate.exists(), "a retry reused partial image data")
                        error = next(errors)
                        candidate.write_bytes(b"partial" if error else b"complete")
                        return subprocess.CompletedProcess(args, 1 if error else 0, stderr=error or "")
                    self.assertEqual(args[1], "verify")
                    self.assertEqual(candidate.read_bytes(), b"complete")
                    if bad_checksum:
                        raise subprocess.CalledProcessError(1, args)

                with mock.patch.object(subprocess, "run", side_effect=hdiutil), \
                        mock.patch.object(builder.native.time, "sleep") as sleep, redirect_stderr(io.StringIO()) as log:
                    if failures[-1] or bad_checksum:
                        with self.assertRaises(subprocess.CalledProcessError):
                            builder.native.create_mac_disk_image(layout, root)
                        self.assertEqual(image.read_bytes(), b"previous verified image")
                    else:
                        self.assertEqual(builder.native.create_mac_disk_image(layout, root), image)
                        self.assertEqual(image.read_bytes(), b"complete")
                self.assertEqual(commands, ["create"] * len(failures) + ([] if failures[-1] else ["verify"]))
                self.assertEqual(sleep.call_args_list, [mock.call(delay) for delay in delays])
                for failure in filter(None, failures):
                    self.assertIn(failure, log.getvalue())
                self.assertEqual(set(root.iterdir()), {image, layout})


@unittest.skipUnless(sys.platform == "darwin", "Apple's codesign and lipo are required")
class UniversalMacTests(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name)
        self.app = self.bundle("arm64")
        self.intel = self.bundle("x86_64")
        self.output = self.root / "Antennarr.app"

    def bundle(self, arch):
        app = self.root / arch / "Antennarr.app"
        main = app / "Contents/MacOS/Antennarr"
        main.parent.mkdir(parents=True)
        plist = {"CFBundleExecutable": "Antennarr", "CFBundleIdentifier": "org.antennarr.desktop.beta",
                 "CFBundleShortVersionString": "1.2.0", "CFBundleVersion": "1.2.0b2",
                 "CFBundlePackageType": "APPL"}
        (app / "Contents/Info.plist").write_bytes(plistlib.dumps(plist))
        subprocess.run(["clang", "-arch", arch, "-x", "c", "-", "-o", main], input=b"int main(void){return 0;}", check=True)
        for binary in ("ffmpeg", "ffprobe"):
            tool = app / "Contents/Resources/media/bin" / binary
            tool.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(main, tool)
            builder.sign(tool)
        lib = app / "Contents/Frameworks/libTest.dylib"
        lib.parent.mkdir()
        subprocess.run(["clang", "-arch", arch, "-dynamiclib", "-install_name", "@rpath/libTest.dylib",
                        "-x", "c", "-", "-o", lib], input=b"int library(void){return 0;}", check=True)
        builder.sign(lib)
        (app / "Contents/Resources/notice.txt").write_text("shared resource")
        builder.sign(app)
        return app

    def test_signs_both_slices_of_every_tool_and_library(self):
        builder.merge_apps(self.app, self.intel, self.output, "v1.2.0-beta.2")
        for binary in builder.REQUIRED | {Path("Contents/Frameworks/libTest.dylib")}:
            self.assertEqual(builder.arches(self.output / binary), {"arm64", "x86_64"})
            subprocess.run(["codesign", "--verify", "--strict", "--all-architectures", self.output / binary], check=True)

    def test_rejects_signed_input_with_different_resources(self):
        (self.intel / "Contents/Resources/notice.txt").write_text("different release")
        builder.sign(self.intel)
        with self.assertRaisesRegex(ValueError, "different resources"):
            builder.merge_apps(self.app, self.intel, self.output, "v1.2.0-beta.2")

    def test_rejects_wrong_architecture_or_version(self):
        with self.assertRaisesRegex(ValueError, "Unexpected application or build"):
            builder.merge_apps(self.app, self.intel, self.output, "v1.2.0-beta.1")
        with self.assertRaisesRegex(ValueError, "Expected arm64 and x86_64"):
            builder.merge_apps(self.app, self.app, self.output, "v1.2.0-beta.2")


if __name__ == "__main__":
    unittest.main()

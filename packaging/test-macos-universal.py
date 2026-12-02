#!/usr/bin/env python3
"""Exercise the universal packager with small, signed Mach-O bundles."""
from importlib import import_module
from pathlib import Path
import plistlib
import shutil
import subprocess
import sys
import tempfile
import unittest

builder = import_module("build-macos-universal")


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

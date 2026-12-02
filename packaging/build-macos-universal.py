#!/usr/bin/env python3
"""Combine two verified native Antennarr disk images into a universal Mac app."""
import argparse
from contextlib import contextmanager
from filecmp import cmp
from importlib import import_module
import os
from pathlib import Path
import plistlib
import shutil
import subprocess
import tempfile

native = import_module("build-native")
MACH64 = b"\xcf\xfa\xed\xfe"
FAT = {b"\xca\xfe\xba\xbe", b"\xca\xfe\xba\xbf"}
REQUIRED = {Path("Contents/MacOS/Antennarr"), Path("Contents/Resources/media/bin/ffmpeg"),
            Path("Contents/Resources/media/bin/ffprobe")}


@contextmanager
def mounted(image, mount):
    mount.mkdir()
    subprocess.run(["/usr/bin/hdiutil", "verify", "-quiet", image], check=True)
    subprocess.run(["/usr/bin/hdiutil", "attach", "-quiet", "-readonly", "-nobrowse", "-noautoopen",
                    "-mountpoint", mount, image], check=True)
    try:
        yield mount
    finally:
        subprocess.run(["/usr/bin/hdiutil", "detach", "-quiet", mount], check=True)


def inventory(app):
    return {path.relative_to(app) for path in app.rglob("*")
            if not path.relative_to(app).is_relative_to("Contents/_CodeSignature")}


def arches(path):
    return set(subprocess.check_output(["/usr/bin/lipo", "-archs", path], text=True).split())


def sign(path):
    subprocess.run(["/usr/bin/codesign", "--force", "--sign", "-", "--timestamp=none", path], check=True)


def merge_apps(arm, intel, out, version):
    number, _, beta = version.removeprefix("v").partition("-beta.")
    build = number + ("b" + beta if beta else "")
    for app in (arm, intel):
        subprocess.run(["/usr/bin/codesign", "--verify", "--deep", "--strict", "--all-architectures", app], check=True)
        info = plistlib.loads((app / "Contents/Info.plist").read_bytes())
        if (info["CFBundleExecutable"], info["CFBundleIdentifier"], info["CFBundleShortVersionString"],
            info["CFBundleVersion"]) != ("Antennarr", "org.antennarr.desktop.beta", number, build):
            raise ValueError(f"Unexpected application or build in {app}")

    paths = inventory(arm)
    if paths != inventory(intel) or not REQUIRED <= paths:
        raise ValueError("The two app bundles have different or missing files")
    subprocess.run(["/usr/bin/ditto", arm, out], check=True)
    binaries = set()
    for rel in sorted(paths):
        left, right, dst = arm / rel, intel / rel, out / rel
        if left.is_symlink() or right.is_symlink():
            if (not left.is_symlink() or not right.is_symlink() or
                    os.readlink(left) != os.readlink(right) or Path(os.readlink(left)).is_absolute() or
                    not left.resolve(strict=True).is_relative_to(arm.resolve())):
                raise ValueError(f"Different or external bundle symlinks at {rel}")
            continue
        if left.is_dir() and right.is_dir():
            continue
        if not left.is_file() or not right.is_file():
            raise ValueError(f"Different bundle file types at {rel}")
        with left.open("rb") as stream:
            magic = stream.read(4)
        if magic != MACH64:
            if rel in REQUIRED or rel.suffix == ".dylib" or magic in FAT or not cmp(left, right, shallow=False):
                raise ValueError(f"Unexpected executable or different resources at {rel}")
            continue
        if arches(left) != {"arm64"} or arches(right) != {"x86_64"}:
            raise ValueError(f"Expected arm64 and x86_64 inputs for {rel}")
        subprocess.run(["/usr/bin/lipo", "-create", left, right, "-output", dst], check=True)
        if arches(dst) != {"arm64", "x86_64"}:
            raise ValueError(f"Incomplete universal binary at {rel}")
        binaries.add(rel)

    if not REQUIRED <= binaries:
        raise ValueError("Missing universal launcher, FFmpeg, or FFprobe")
    # Seal helpers first. Signing the app then signs both slices of its main
    # executable and binds the finished helper signatures into the resource seal.
    for rel in sorted(binaries - {Path("Contents/MacOS/Antennarr")}):
        sign(out / rel)
        subprocess.run(["/usr/bin/codesign", "--verify", "--strict", "--all-architectures", out / rel], check=True)
    sign(out)
    subprocess.run(["/usr/bin/codesign", "--verify", "--deep", "--strict", "--all-architectures", out], check=True)


def build(version, inputs, output):
    with native.release_directory(output) as dest, tempfile.TemporaryDirectory(prefix="antennarr-universal-") as tmp:
        work = Path(tmp)
        inputs = inputs.resolve(strict=True)
        # Give system tools private paths, independent of caller-supplied names.
        for arch in ("arm64", "amd64"):
            shutil.copyfile(inputs / f"antennarr-{version}-macos-{arch}.dmg", work / f"{arch}.dmg")
        with mounted(work / "arm64.dmg", work / "arm64") as arm, mounted(work / "amd64.dmg", work / "intel") as intel:
            layout = work / "layout"
            layout.mkdir()
            merge_apps(arm / "Antennarr.app", intel / "Antennarr.app", layout / "Antennarr.app", version)
            for rel in ("Read Me.txt", ".DS_Store"):
                if not cmp(arm / rel, intel / rel, shallow=False):
                    raise ValueError(f"Different installation layout at {rel}")
                shutil.copyfile(arm / rel, layout / rel)
            (layout / "Applications").symlink_to("/Applications")

        image = work / "universal.dmg"
        subprocess.run(["/usr/bin/hdiutil", "create", "-quiet", "-volname", "Antennarr", "-fs", "HFS+", "-format", "UDZO",
                        "-srcfolder", layout, image], check=True)
        subprocess.run(["/usr/bin/hdiutil", "verify", "-quiet", image], check=True)
        dmg = image.rename(work / f"antennarr-{version}-macos-universal.dmg")
        native.publish(dmg, dest)
        print(output / dmg.name)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("version", type=native.release_version)
    parser.add_argument("inputs", type=Path, help="Directory containing the Intel and Apple Silicon DMGs")
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    build(args.version, args.inputs, args.output)

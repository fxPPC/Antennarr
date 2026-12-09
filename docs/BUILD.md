# Build Antennarr

To reproduce stable v1.2.3, start from its tag on every machine and follow the [build guide from that tag](https://github.com/fxPPC/Antennarr/blob/v1.2.3/docs/BUILD.md) for the matching tools and checksums. The tool versions listed on this page apply to the 1.3 development branch. Keep output outside the checkout so Docker doesn’t include it in the build.

```sh
git clone --branch v1.2.3 --depth 1 https://github.com/fxPPC/Antennarr.git
cd Antennarr
version=$(git describe --tags --exact-match)
revision=$(git rev-parse HEAD)
out=$(mktemp -d)
```

Use Go 1.27.5 and Python 3.9 or later. Go checks modules against `go.sum`. The desktop build checks the SHA-256 of FFmpeg 9.1 and the Windows cross-compiler. To supply FFmpeg yourself, set `FFMPEG_SOURCE_ARCHIVE` to the absolute path of `ffmpeg-9.1.tar.xz`. The same check applies.

## Linux Docker image

The Dockerfile pins the Go builder and Wolfi base by digest. The build applies the pinned Wolfi updates to each verified runtime layer, including FFmpeg 9.1-r1, its seven media libraries, and the glibc iconv modules. Archive `wolfi-runtime-linux-amd64.tar.gz` and `wolfi-runtime-linux-arm64.tar.gz` with the release source. [Runtime digests](../packaging/runtime/lock.json)

`docker build -t antennarr:local .` fetches the runtime layer. To cache it first, run `go run ./packaging/runtime -arch amd64 -out packaging/runtime/wolfi-runtime-linux-amd64.tar.gz`. Use `arm64` in both places on ARM64. The build verifies pinned updates against Wolfi’s signed package index. For an archived build, extract the release’s `wolfi-updates-linux-<arch>.tar.gz` under `packaging/runtime/`. You’ll also need the pinned base images and Go modules. [Pinned updates](../packaging/runtime/updates.lock)

Run the release checks on a disposable Linux runner for each architecture. CI uses Ubuntu 24.04, Docker Buildx, Skopeo, and FFmpeg.

```sh
arch=amd64  # use arm64 on ARM64
builder=$(docker buildx create --driver docker-container)
docker buildx build --builder "$builder" --platform "linux/$arch" --pull \
  --provenance=false --sbom=false \
  --build-arg "VERSION=$version" --build-arg "REVISION=$revision" \
  --output "type=oci,dest=$out/candidate.tar" .
docker buildx rm "$builder"
skopeo copy "oci-archive:$out/candidate.tar" docker-daemon:antennarr:candidate
export ANTENNARR_TEST_IMAGE=antennarr:candidate
python3 packaging/test-permissions.py
export ANTENNARR_TEST_FIXTURES="$out/fixtures"
sh scripts/fixtures.sh "$ANTENNARR_TEST_FIXTURES"
sh packaging/test-runtime-media.sh
```

The workflow scans each tested image, records its digest, and publishes both architectures together. Stable 1.2.3 has the Docker tags `v1.2.3`, `1.2`, and `latest`. The `testing` tag follows published previews. [Release procedure](RELEASING.md)

## Universal macOS disk image

Build `macos-arm64` on Apple silicon and `macos-amd64` on an Intel Mac. Both need Xcode Command Line Tools, make, curl, and tar with xz support. Install NASM on Intel.

```sh
target=macos-arm64  # use macos-amd64 on Intel
sh packaging/build-native-media.sh "$target" "$out/$target/media"
python3 packaging/build-native.py "$version" "$out/downloads" \
  --target "$target" --media-dir "$out/$target/media"
```

Put both disk images in one directory on a Mac. The builder combines both versions of Antennarr, FFmpeg, and FFprobe. Test the resulting disk image on both processors.

```sh
python3 packaging/build-macos-universal.py "$version" "$out/downloads" "$out/release"
python3 packaging/test-native.py "$out/release/antennarr-$version-macos-universal.dmg"
```

The test mounts the image, copies the app, ejects the image, and runs the installed copy. Add `--previous-macos-dmg PATH` to test an upgrade from an older single-architecture installer. CI covers macOS 15 and 26.

## Windows installer for x64 and ARM64

Build both native payloads on Ubuntu 24.04 x86-64 with make, curl, NASM, and xz-capable tar. The media script downloads LLVM-MinGW 20261202 and verifies its SHA-256.

```sh
for target in windows-amd64 windows-arm64; do
  sh packaging/build-native-media.sh "$target" "$out/$target/media"
  python3 packaging/build-native.py "$version" "$out/downloads" \
    --target "$target" --media-dir "$out/$target/media"
done
```

Copy both ZIPs to `downloads` on Windows. Run PowerShell from the same tagged checkout. The script verifies Inno Setup 6.7.3, builds one installer, and prints its SHA-256.

```powershell
$version = git describe --tags --exact-match
./packaging/build-windows-installer.ps1 -Version $version `
  -Amd64PayloadZip "downloads/antennarr-$version-windows-amd64.zip" `
  -Arm64PayloadZip "downloads/antennarr-$version-windows-arm64.zip" -OutputDir installers
```

Test the same installer on native x64 and ARM64 Windows. Supply the SHA-256 printed by the installer build (or the value in the published `SHA256SUMS`). It selects the matching payload at install time. CI covers Windows 11 on ARM64 and Windows Server 2022 and 2025 on x64.

```powershell
$expected = Read-Host "Trusted installer SHA-256"
python packaging/test-native.py "installers/antennarr-$version-windows-universal-setup.exe" --sha256 $expected
```

The desktop tests play generated audio and video through the tuner, check the menu, and restart the app to check saved settings. On Windows they also check that uninstalling keeps the data. Hosted tests set `ANTENNARR_TEST_FIREWALL=1` to check the firewall on disposable machines. [Desktop build and tests](../.github/workflows/native-downloads.yml)

## Verify a download

Get `SHA256SUMS` from the installer’s release. Compare its entry with `shasum -a 256 <file>` on macOS or `Get-FileHash -Algorithm SHA256 <file>` in PowerShell. For Docker, see the multi-platform digest in `IMAGE-DIGEST.txt`.

The sums identify the published downloads. Local rebuilds can differ because of timestamps, SDK versions, and installer metadata. [Release downloads](https://github.com/fxPPC/Antennarr/releases)

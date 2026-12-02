# Build Antennarr 1.1

Build v1.1.3 from the same tag on every machine. Keep output outside the checkout so Docker doesn’t include it in the build.

```sh
git clone --branch v1.1.3 --depth 1 https://github.com/fxPPC/Antennarr.git
cd Antennarr
version=$(git describe --tags --exact-match)
revision=$(git rev-parse HEAD)
out=$(mktemp -d)
```

Use Go 1.27.4 and Python 3.9 or later. Go checks modules against `go.sum`. The desktop build checks the SHA-256 of FFmpeg 9.1 and the Windows cross-compiler. To supply FFmpeg yourself, set `FFMPEG_SOURCE_ARCHIVE` to the absolute path of `ffmpeg-9.1.tar.xz`. The same check applies.

## Linux Docker image

The Dockerfile pins the Go builder and Wolfi base by digest. Each architecture has a verified runtime layer with FFmpeg 9.1-r0. Archive `wolfi-runtime-linux-amd64.tar.gz` and `wolfi-runtime-linux-arm64.tar.gz` with the release source. [Runtime digests](../packaging/runtime/lock.json)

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

The workflow scans each tested image, records its digest, and publishes both architectures together. Stable 1.1.3 has the Docker tags `v1.1.3`, `1.1`, and `latest`. The `testing` tag follows published previews. [Release procedure](RELEASING.md)

## macOS disk image

Install Xcode Command Line Tools, make, curl, and tar with xz support. Intel Macs also need NASM. Set the target to `macos-arm64` on Apple silicon or `macos-amd64` on Intel. CI builds on macOS 15 and tests both processors on macOS 15 and 26.

```sh
target=macos-arm64
sh packaging/build-native-media.sh "$target" "$out/$target/media"
python3 packaging/build-native.py "$version" "$out/downloads" \
  --target "$target" --media-dir "$out/$target/media"
python3 packaging/test-native.py "$out/downloads/antennarr-$version-$target.dmg"
```

The DMG test mounts the image read-only, copies the app, ejects the image, then runs the installed app with its bundled FFmpeg and FFprobe.

## Windows installer

Build the Windows payload on Ubuntu 24.04 x86-64 with make, curl, and xz-capable tar. Install NASM for the x64 target. The media script downloads LLVM-MinGW 20261117 and verifies its SHA-256. Run once for `windows-amd64` and once for `windows-arm64`, using a separate output directory for each build.

```sh
target=windows-amd64
sh packaging/build-native-media.sh "$target" "$out/$target/media"
python3 packaging/build-native.py "$version" "$out/downloads" \
  --target "$target" --media-dir "$out/$target/media"
```

Copy the ZIP to `downloads` on Windows. Run PowerShell from the same tagged checkout with the matching architecture. The script verifies Inno Setup 6.7.3, builds the installer, and prints its SHA-256. CI builds both installers on Windows Server 2025.

```powershell
$version = git describe --tags --exact-match
$arch = 'amd64'  # use arm64 for the ARM64 payload
./packaging/build-windows-installer.ps1 -Version $version -Arch $arch `
  -PayloadZip "downloads/antennarr-$version-windows-$arch.zip" -OutputDir installers
```

Test the resulting installer on Windows with a clean user profile and the matching CPU. CI covers Windows 11 on ARM64 and Windows Server 2022 and 2025 on x64.

```powershell
python packaging/test-native.py "installers/antennarr-$version-windows-$arch-setup.exe"
```

The desktop tests play generated audio and video through the tuner, check the menu, and restart the app to check saved settings. On Windows they also check that uninstalling keeps the data. Hosted tests set `ANTENNARR_TEST_FIREWALL=1` to check the firewall on disposable machines. [Desktop build and tests](../.github/workflows/native-downloads.yml)

## Verify a download

Get `SHA256SUMS` from the installer’s release. Compare its entry with `shasum -a 256 <file>` on macOS or `Get-FileHash -Algorithm SHA256 <file>` in PowerShell. For Docker, see the multi-platform digest in `IMAGE-DIGEST.txt`.

The sums identify the published downloads. Local rebuilds can differ because of timestamps, SDK versions, and installer metadata. [Release downloads](https://github.com/fxPPC/Antennarr/releases)

# Container packaging

Build the image with the root [Dockerfile](../Dockerfile). Publish a tested image through the [release workflow](../.github/workflows/release.yml). [Release instructions](../docs/RELEASING.md)

## What goes into the image

CI runs the source and race tests on both architectures. The builder compiles a static Go binary and collects corresponding source with `packaging/source-bundle.sh`. The runtime uses a digest-pinned Wolfi base with FFmpeg 9.1, FFprobe, CA certificates, curl, tini, and util-linux-misc/bins. GNU ownership tools support `PUID`, `PGID`, and Docker’s `--user`. The image includes package metadata for scans, the application, source, and licence notices. The Go toolchain stays in the builder.

Keep accounts, playable URLs, appdata, private settings, and credentials out of both the Docker build context and the source archive. Update `.dockerignore` and the source allowlist when adding files.

`VERSION` and `REVISION` set image labels. The app and web interface have their own version strings. Native Linux amd64 and ARM64 runners test permissions and fresh settings and generate SPDX inventories. The release workflow publishes those same images.

## Local build and permission tests

From the repository root, build and test the image.

```sh
docker build -t antennarr:permissions-test .
ANTENNARR_TEST_IMAGE=antennarr:permissions-test python3 packaging/test-permissions.py
```

The tests create temporary containers and a volume, disable networking, and check default and custom IDs, existing ownership, non-root launch, limited capabilities, and startup errors.

On a Linux Docker host, run `ANTENNARR_TEST_IMAGE=antennarr:permissions-test python3 packaging/test-docker-deployment.py` to test loopback ports, container DNS, host networking, decoding, restart persistence, and error reporting. It uses generated media, unique container names, and disposable data.

When started as root, the entrypoint sets ownership on `/data` and runs Antennarr as UID and GID 10001. Use `PUID` and `PGID` for other non-zero IDs. If you set `--user UID:GID`, give that user access to the data directory first. [Installation](../docs/INSTALL.md)

## Source and licences

Find the corresponding source at `/usr/share/doc/antennarr/source.tar.gz` and the bundled notices under `/usr/share/doc/antennarr/licenses`. Antennarr uses GPL-3.0-or-later. APK metadata and the release SBOM list runtime licences and sources. Keep the notices and check the inventory when dependencies change. [Wolfi build recipes](https://github.com/wolfi-dev/os)

Edit the [Docker Hub overview](../docs/DOCKER-HUB.md) in this repository. Operators choose when to update their installations.

Test the packaged media tools with `ANTENNARR_TEST_IMAGE=antennarr:test ANTENNARR_TEST_FIXTURES=/absolute/fixtures sh packaging/test-runtime-media.sh`. It uses synthetic inputs and needs no external network or existing appdata.

Scan every severity. A maintainer can approve a specific finding for one release, package version, and severity. Review new findings and available fixes before publishing. Keep the full reports, including failed scans.

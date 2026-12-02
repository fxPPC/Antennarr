<img src="docs/images/logo.png" alt="Antennarr mascot" width="140">

# Antennarr

Antennarr brings IPTV streams into Plex Live TV & DVR. The 1.2 beta also works with Jellyfin. Pick a city and import your account list. Antennarr finds and tests feeds for each channel. Plex sees an HDHomeRun-compatible tuner and supplies the guide and recordings.

## Get Antennarr 1.1.3

Install the [Mac or Windows app](docs/NATIVE.md), or use Docker on Linux amd64 or ARM64. The desktop apps include FFmpeg and FFprobe. On Docker, `latest` follows the newest stable release, `1.1` follows this series, and `v1.1.3` pins this version. [Release notes](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.3)

```sh
docker pull antennarr/antennarr:latest
```

1. Start the app or [run the container](docs/INSTALL.md#start-a-fresh-installation). Sign in with `admin/admin` and change the login under **Admin**.
2. Pick one of the 20 city presets in the wizard and add your sources. A fresh installation starts empty.
3. Add the tuner address to **Live TV & DVR** in Plex, choose the guide for that city, and map the channels. You can run up to six tuners on the default port range. Each has its own lineup and Plex address. [City and tuner setup](docs/MULTI-TUNER.md)

**Coming from 1.0?** Make a full backup under **Admin → Backup & restore** before upgrading. Keep your appdata, network, ports, and Plex addresses. You’ll need the 1.0 backup to go back. The final US-only release was v1.0.9, with one tuner and 150 editable channels. [Upgrade guide](docs/INSTALL.md#upgrade) · [v1.0.9](https://github.com/fxPPC/Antennarr/releases/tag/v1.0.9)

## Try Antennarr 1.2 beta 2

The beta adds Jellyfin Live TV. Each tuner supplies an M3U playlist and an XMLTV programme guide from your subscriptions. You can see what’s on now and next, which feeds work, and where listings are missing. Beta 2 also improves station matching and requests longer schedules.

Try `antennarr/antennarr:v1.2.0-beta.2` on Linux amd64 or ARM64 with a copy of your data. [Universal Mac disk image](https://github.com/fxPPC/Antennarr/releases/download/v1.2.0-beta.2/antennarr-v1.2.0-beta.2-macos-universal.dmg) · [Windows x64 and ARM64 installer](https://github.com/fxPPC/Antennarr/releases/download/v1.2.0-beta.2/antennarr-v1.2.0-beta.2-windows-universal-setup.exe) · [Beta release notes](https://github.com/fxPPC/Antennarr/releases/tag/v1.2.0-beta.2)

## How playback works

Channels with the fewest working feeds get checked first. People watching the same channel share a primary feed and, when available, a live backup. The web interface shows which channels are ready and which need more sources.

![Feed selection, roster checks, and failover](docs/images/feed-flow.svg)

## Project links

- [Releases and roadmap](https://github.com/fxPPC/Antennarr/discussions/137) · [GitHub downloads](https://github.com/fxPPC/Antennarr/releases) · [Docker tags](https://hub.docker.com/r/antennarr/antennarr/tags)
- [Release notes](docs/RELEASE-NOTES.md) · [Versioning and rollbacks](docs/VERSIONING.md) · [1.1 acceptance tests](docs/V1.1-PLAN.md)
- [Build from source](docs/BUILD.md) · [Contributing](CONTRIBUTING.md) · [Architecture](docs/ARCHITECTURE.md) · [HTTP API](docs/API.md) · [Testing](docs/TESTING.md)
- [Setup questions](https://github.com/fxPPC/Antennarr/discussions) · [Bug reports](https://github.com/fxPPC/Antennarr/issues/new/choose) · [Private security reports](https://github.com/fxPPC/Antennarr/security/advisories/new)

Antennarr uses [GPL-3.0-or-later](LICENSE). The Docker image includes [third-party notices](docs/licenses/README.md) and the source at `/usr/share/doc/antennarr/source.tar.gz`.

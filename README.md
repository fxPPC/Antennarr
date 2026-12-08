<img src="docs/images/logo.png" alt="Antennarr mascot" width="140">

# Antennarr

Bring your IPTV streams into Plex Live TV & DVR or Jellyfin Live TV. Pick a city and import your sources. Antennarr finds and tests feeds for each channel.

## Download Antennarr 1.2

Use 1.2 for new installations. [Latest stable release and downloads](https://github.com/fxPPC/Antennarr/releases/latest) · [Support by series](docs/VERSIONING.md#branches-and-support)

[Universal Mac disk image](https://github.com/fxPPC/Antennarr/releases/download/v1.2.2/antennarr-v1.2.2-macos-universal.dmg) · [Windows x64 and ARM64 installer](https://github.com/fxPPC/Antennarr/releases/download/v1.2.2/antennarr-v1.2.2-windows-universal-setup.exe) · [Desktop setup](docs/NATIVE.md)

On Linux amd64 or ARM64, use `1.2` to follow the stable 1.2 series, `v1.2.2` to pin this release, or `latest` to follow the newest stable series. [Docker installation](docs/INSTALL.md#start-a-fresh-installation) · [Release notes](https://github.com/fxPPC/Antennarr/releases/tag/v1.2.2)

```sh
docker pull antennarr/antennarr:1.2
```

1. Start Antennarr, sign in with `admin/admin`, and change the login under **Admin**.
2. Pick one of the 20 city presets in the wizard and import your sources. Each enabled tuner has its own lineup.
3. In Plex **Live TV & DVR**, add the tuner address, choose its local guide, and map your channels. In Jellyfin **Dashboard → Live TV**, add the tuner's M3U playlist and its XMLTV guide. **Connect to Jellyfin** shows both URLs. [City and tuner setup](docs/MULTI-TUNER.md)

**Upgrading?** Save a full backup in your current version before switching. Stable 1.2 uses database schema 11. It upgrades older catalogues and preserves tuner and channel IDs. To return to 1.0, 1.1, or a preview using an earlier schema, restore the backup made in that version. [Upgrade and rollback](docs/INSTALL.md#upgrade)

## Try 1.3 beta

The beta adds a redesigned web interface, an import API for account-list URLs, independent rules for full accounts, and live thumbnails from the existing playback stream. It is available for Docker, Mac, and Windows.

Use a separate data directory and ports while you try it, or make a full backup before upgrading. [Beta release and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.3.0-beta.2) · [Where to find things in the new interface](docs/UI-1.3.md)

## How playback works

Channels with the fewest working feeds get checked first. People watching the same channel share a primary feed and, when available, a live backup. The web interface shows which channels are ready and which need more sources.

![Feed selection, roster checks, and failover](docs/images/feed-flow.svg)

## Project links

- [Releases and roadmap](https://github.com/fxPPC/Antennarr/discussions/137) · [All releases and previews](https://github.com/fxPPC/Antennarr/releases) · [Docker tags](https://hub.docker.com/r/antennarr/antennarr/tags)
- [Release notes](docs/RELEASE-NOTES.md) · [Versioning and rollbacks](docs/VERSIONING.md)
- [Build from source](docs/BUILD.md) · [Contributing](CONTRIBUTING.md) · [Architecture](docs/ARCHITECTURE.md) · [HTTP API](docs/API.md) · [Testing](docs/TESTING.md)
- [Setup questions](https://github.com/fxPPC/Antennarr/discussions) · [Bug reports](https://github.com/fxPPC/Antennarr/issues/new/choose) · [Private security reports](https://github.com/fxPPC/Antennarr/security/advisories/new)

Antennarr uses [GPL-3.0-or-later](LICENSE). The Docker image includes [third-party notices](docs/licenses/README.md) and the source at `/usr/share/doc/antennarr/source.tar.gz`.

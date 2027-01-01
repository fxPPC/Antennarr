<img src="docs/images/logo.png" alt="Antennarr mascot" width="140">

# Antennarr

Bring your IPTV streams into Plex Live TV & DVR or Jellyfin Live TV. Pick a city and import your sources. Antennarr finds and tests feeds for each channel.

## Latest stable release · v1.3.4

Use 1.3 for new installations and ongoing updates. [Latest stable release and downloads](https://github.com/fxPPC/Antennarr/releases/latest) · [Support by series](docs/VERSIONING.md#branches-and-support)

[Universal Mac disk image](https://github.com/fxPPC/Antennarr/releases/download/v1.3.4/antennarr-v1.3.4-macos-universal.dmg) · [Windows x64 and ARM64 installer](https://github.com/fxPPC/Antennarr/releases/download/v1.3.4/antennarr-v1.3.4-windows-universal-setup.exe) · [Desktop setup](docs/NATIVE.md)

On Linux amd64 or ARM64, use `1.3` to follow the stable 1.3 series, `v1.3.4` to pin this release, or `latest` to follow the newest stable series. [Docker installation](docs/INSTALL.md#start-a-fresh-installation) · [Release notes](https://github.com/fxPPC/Antennarr/releases/tag/v1.3.4)

```sh
docker pull antennarr/antennarr:latest
```

1. Start Antennarr, sign in with `admin/admin`, and change the login under **Settings → Login & backups**.
2. Pick one of the 20 city presets in the **Overview** wizard and import your sources. Each enabled tuner has its own lineup. The [setup wizard](docs/MULTI-TUNER.md#first-run-setup) also asks whether to maintain XMLTV guides.
3. In Plex **Live TV & DVR**, add the tuner address, choose its local guide, and map your channels. In Jellyfin **Dashboard → Live TV**, add the M3U playlist and, if enabled, the XMLTV guide from **Connect to Jellyfin**. [City and tuner setup](docs/MULTI-TUNER.md)

**Upgrading?** Save a full backup in your current version before switching. Version 1.3 uses database schema 12. To return to 1.2, restore a backup made with that version. [Upgrade and rollback](docs/INSTALL.md#upgrade) · [The 1.3 interface](docs/UI-1.3.md)

## Testing 1.4

The 1.4 beta adds automatic and custom [channel logos](docs/MULTI-TUNER.md#channel-logos) for Antennarr and Jellyfin. Back up your current installation and test on a separate copy. [Beta notes](docs/RELEASE-NOTES.md#v140-beta1)

## How playback works

Channels with the fewest working feeds get checked first. People watching the same channel share a primary feed and, when available, a live backup. The web interface shows which channels are ready and which need more sources.

![Feed selection, roster checks, and failover](docs/images/feed-flow.svg)

## Project links

- [Unraid Docker template](templates/antennarr.xml) · [Community Apps profile](ca_profile.xml)
- [Releases and roadmap](https://github.com/fxPPC/Antennarr/discussions/137) · [All releases and previews](https://github.com/fxPPC/Antennarr/releases) · [Docker tags](https://hub.docker.com/r/antennarr/antennarr/tags)
- [Release notes](docs/RELEASE-NOTES.md) · [Versioning and rollbacks](docs/VERSIONING.md)
- [Build from source](docs/BUILD.md) · [Contributing](CONTRIBUTING.md) · [Architecture](docs/ARCHITECTURE.md) · [HTTP API](docs/API.md) · [Testing](docs/TESTING.md)
- [Setup questions](https://github.com/fxPPC/Antennarr/discussions) · [Bug reports](https://github.com/fxPPC/Antennarr/issues/new/choose) · [Private security reports](https://github.com/fxPPC/Antennarr/security/advisories/new)

Antennarr uses [GPL-3.0-or-later](LICENSE). The Docker image includes [third-party notices](docs/licenses/README.md) and the source at `/usr/share/doc/antennarr/source.tar.gz`.

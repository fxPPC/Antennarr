<img src="docs/images/logo.png" alt="Antennarr mascot" width="140">

# Antennarr

Antennarr brings authorised IPTV streams into Plex Live TV & DVR. The current stable 1.2 series also supports Jellyfin Live TV with M3U playlists and XMLTV guides.

## Install the supported 1.2 series

On Linux amd64 or ARM64, use the `1.2` Docker tag to follow this series. The `latest` tag follows the newest stable release. [Docker setup](https://github.com/fxPPC/Antennarr/blob/stable/docs/INSTALL.md) · [Mac and Windows downloads](https://github.com/fxPPC/Antennarr/releases/latest)

```sh
docker pull antennarr/antennarr:1.2
```

**Upgrading from 1.1?** Save a full backup under **Admin → Backup & restore** before upgrading. Keep your appdata, ports, and tuner addresses. To return to 1.1, restore the backup taken on 1.1. [Upgrade to 1.2](https://github.com/fxPPC/Antennarr/blob/stable/docs/INSTALL.md#upgrade)

## Existing 1.1 installations

This branch contains the deprecated 1.1 series. A final fixes-only release, v1.1.4, is planned. Existing users staying on 1.1 can follow the `1.1` Docker tag. [1.1 Docker instructions](docs/INSTALL.md) · [1.1 desktop downloads](docs/NATIVE.md) · [Support policy](docs/VERSIONING.md#branches-and-support)

In 1.1, Plex sees each lineup as an HDHomeRun-compatible tuner and supplies the guide and recordings. Choose from 20 editable city presets. The default port range supports up to six tuners, each with its own Plex address and lineup. [Cities, guides, and tuner setup](docs/MULTI-TUNER.md)

## How playback works

Antennarr gives channels with the fewest working feeds first pick as it fills their rosters. When Plex tunes a channel, viewers share a primary feed and, when available, a live backup. The web UI shows which channels are ready and which need more sources.

![Feed selection, roster checks, and failover](docs/images/feed-flow.svg)

## Project links

- [Docker Hub tags](https://hub.docker.com/r/antennarr/antennarr/tags) and [GitHub releases](https://github.com/fxPPC/Antennarr/releases)
- [Release notes](docs/RELEASE-NOTES.md), [data compatibility](docs/VERSIONING.md), and [1.1 acceptance tests](docs/V1.1-PLAN.md)
- [Build from source](docs/BUILD.md), [contributing](CONTRIBUTING.md), [architecture](docs/ARCHITECTURE.md), [HTTP API](docs/API.md), and [testing](docs/TESTING.md)
- [Setup questions](https://github.com/fxPPC/Antennarr/discussions), [bug reports](https://github.com/fxPPC/Antennarr/issues/new/choose), and [private security reports](https://github.com/fxPPC/Antennarr/security/advisories/new)

Antennarr is licensed under [GPL-3.0-or-later](LICENSE). Images include [third-party notices](docs/licenses/README.md) and corresponding source at `/usr/share/doc/antennarr/source.tar.gz`.

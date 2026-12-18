# Antennarr

Bring your IPTV sources into Plex Live TV & DVR or Jellyfin Live TV. Pick a city preset and import your sources. Antennarr checks each feed and keeps a live backup when one is available.

## Stable · v1.3.2

Use `latest` for the default stable release on Linux amd64 or ARM64. Use `1.3` to stay on that series, or `v1.3.2` to pin this release.

```sh
docker pull antennarr/antennarr:latest
```

Version 1.3 adds a redesigned interface, account-list imports, Redlisten Autofeed, live thumbnails, and independent failure rules. Back up your data before upgrading. To return to 1.2, restore a backup made with 1.2.

[Docker setup and rollback](https://github.com/fxPPC/Antennarr/blob/stable/docs/INSTALL.md) · [Mac and Windows downloads](https://github.com/fxPPC/Antennarr/releases/latest) · [Release notes](https://github.com/fxPPC/Antennarr/releases/tag/v1.3.2)

## Available images

| Series | Versioned tag | Series tag |
| --- | --- | --- |
| Current stable 1.3 | `v1.3.2` | `1.3`, `latest` |
| Previous stable 1.2 | `v1.2.3` | `1.2` |
| Final 1.1 release | `v1.1.4` | `1.1` |
| Final 1.0 release | `v1.0.9` | `1.0` |

Development and maintenance focus on 1.3. The 1.2 series may receive one or two bug-fix backports. The 1.0 and 1.1 releases are unmaintained. Docker Hub retains every stable 1.3 release and the newest stable release from each earlier series. Save your current image and back up your data before upgrading if you need an exact rollback. Older source and release downloads remain in [GitHub Releases](https://github.com/fxPPC/Antennarr/releases).

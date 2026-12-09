# Antennarr

Bring your IPTV sources into Plex Live TV & DVR or Jellyfin Live TV. Pick a city preset and import your sources. Antennarr checks each feed and keeps a live backup when one is available.

## Stable · v1.2.3

Run `docker pull antennarr/antennarr:1.2` on Linux amd64 or ARM64. Use `v1.2.3` to pin that version, or `latest` to follow stable.

[Docker setup and rollback](https://github.com/fxPPC/Antennarr/blob/stable/docs/INSTALL.md) · [Stable Mac and Windows downloads](https://github.com/fxPPC/Antennarr/releases/latest)

## Try the 1.3 beta

Use `antennarr/antennarr:v1.3.0-beta.2` to pin the beta, or `antennarr/antennarr:testing` to follow previews. The beta has a redesigned web interface, an account-list import API, live thumbnails, and separate rules for accounts that stay full. The beta 3 draft replaces the built-in Autofeed integration with optional declarative provider notice modules.

Back up your stable data before upgrading, or try the beta with separate data and ports. To return to 1.2 after an in-place upgrade, restore your 1.2 backup. [Beta notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.3.0-beta.2)

Docker Hub keeps v1.0.9, v1.1.4, and all three stable 1.2 patches. [Source and support](https://github.com/fxPPC/Antennarr)

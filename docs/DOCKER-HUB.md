# Antennarr

Antennarr brings IPTV streams into Plex Live TV & DVR and Jellyfin Live TV. Choose a city and import your sources. Antennarr tests feeds and keeps a live backup when one is available. Viewers on the same channel can share playback across both servers.

## Install the current stable 1.2 series

```sh
docker pull antennarr/antennarr:1.2
```

The image runs on Linux amd64 and ARM64. Use `1.2` to follow this series, `v1.2.0` to pin this release, or `latest` for the newest stable series.

Open the web interface, choose one of the 20 city presets, and import your sources. For Plex, add the tuner address in **Live TV & DVR** and map the guide. For Jellyfin, use **Connect to Jellyfin** to get the tuner's M3U and XMLTV URLs for **Dashboard → Live TV**. Each of the six default tuner slots has its own lineup. [Docker installation](https://github.com/fxPPC/Antennarr/blob/stable/docs/INSTALL.md) · [City and tuner setup](https://github.com/fxPPC/Antennarr/blob/stable/docs/MULTI-TUNER.md)

**Before upgrading**, save a full backup in the version you currently run. Keep the same appdata, network, ports, and tuner addresses. Stable 1.2 upgrades older catalogues to schema 11. To go back to 1.0 or 1.1, restore the full backup made in that version.

[Current stable release and desktop downloads](https://github.com/fxPPC/Antennarr/releases/latest) · [Source and support](https://github.com/fxPPC/Antennarr)

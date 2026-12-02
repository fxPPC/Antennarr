# Antennarr

Antennarr brings your IPTV streams into Plex Live TV & DVR. Choose a city and import your Xtream account list. Antennarr finds and tests primary and backup feeds. Plex supplies the guide and handles recordings.

## Run stable 1.1.3

```sh
docker pull antennarr/antennarr:latest
```

The image runs on Linux amd64 and ARM64. Use `latest` for the current stable release, `1.1` to follow the 1.1 series, or `v1.1.3` to stay on this patch.

This patch fixes playback when a second viewer joins a channel, improves station matching, and restores the seven-port setup when Plex shares a Docker network.

Start the container and open the web interface. Choose from 20 city presets, import your sources, and copy the tuner address and guide location into Plex. You can run six tuners on the default port range, each with its own lineup. [Docker installation](https://github.com/fxPPC/Antennarr/blob/release/1.1/docs/INSTALL.md) · [Cities and Plex guides](https://github.com/fxPPC/Antennarr/blob/release/1.1/docs/MULTI-TUNER.md)

**Upgrading from 1.0?** Make a full backup under **Admin → Backup & restore** before you switch. Keep your appdata mount, ports, network, and Plex addresses. Restore the 1.0 backup if you want to go back.

The original US-only series remains available as `antennarr/antennarr:v1.0.9`, with one tuner and 150 editable channels. [Previous release](https://github.com/fxPPC/Antennarr/releases/tag/v1.0.9)

[1.1.3 release and desktop downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.3) · [Source and support](https://github.com/fxPPC/Antennarr)

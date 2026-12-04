# Antennarr

Use the supported 1.2 series for new Linux amd64 or ARM64 installations. It supports Plex Live TV & DVR and Jellyfin Live TV. [Docker installation](https://github.com/fxPPC/Antennarr/blob/stable/docs/INSTALL.md) · [Mac and Windows downloads](https://github.com/fxPPC/Antennarr/releases/latest)

```sh
docker pull antennarr/antennarr:1.2
```

The `latest` tag follows the newest stable release. To move an existing 1.1 installation to 1.2, take a full backup first. [Upgrade to 1.2](https://github.com/fxPPC/Antennarr/blob/stable/docs/INSTALL.md#upgrade)

## Existing 1.1 installations

Version 1.1.4 is the final patch for the deprecated 1.1 series. Existing installations can use `1.1` or pin `v1.1.4`.

This patch keeps DVR recordings in real time when source clocks drift, fixes H.264 and audio codec handoffs, and verifies reserve streams from a second provider when available.

Start the container, open the web UI, and follow the first-run wizard. Choose from 20 editable city presets and import your authorised sources. The wizard gives you the tuner address and guide location to enter in Plex. The default port range supports six tuners, each with its own lineup. [Docker installation](https://github.com/fxPPC/Antennarr/blob/v1.1.4/docs/INSTALL.md) · [Cities and Plex guides](https://github.com/fxPPC/Antennarr/blob/v1.1.4/docs/MULTI-TUNER.md)

**Upgrading from 1.0?** Download a full backup under **Admin → Backup & restore**. Keep your appdata mount, ports, network, and Plex addresses when replacing the image. Returning to 1.0 requires restoring that backup.

The unsupported 1.0 series remains archived as `antennarr/antennarr:v1.0.9`, with one tuner and 150 editable channels. [Previous release](https://github.com/fxPPC/Antennarr/releases/tag/v1.0.9)

[1.1.4 release and desktop downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.4) · [Source and support](https://github.com/fxPPC/Antennarr)

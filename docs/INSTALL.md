# Installation, upgrades, and manual recovery

These examples install the current stable 1.2 series on Linux amd64 or ARM64. To pin a specific patch, use its exact tag, such as `v1.2.2`. Docker includes FFmpeg and FFprobe. Give SQLite a dedicated, writable directory on local storage. [Mac and Windows installers](NATIVE.md)

## Start a fresh installation

Replace `YOUR_SERVER_LAN_IP` and the appdata path below. Keep the seven ports on your private network. The first serves the web interface and the other six serve tuners.

```sh
docker run -d --name antennarr --restart unless-stopped \
  -p YOUR_SERVER_LAN_IP:39192-39198:39192-39198 \
  -e ANTENNARR_PORT_RANGE=39192-39198 \
  -e ANTENNARR_BASE_URL=http://YOUR_SERVER_LAN_IP \
  --log-driver json-file --log-opt max-size=5m --log-opt max-file=2 \
  -v /YOUR/APPDATA/antennarr:/data \
  antennarr/antennarr:1.2
```

Open `http://YOUR_SERVER_LAN_IP:39192` and sign in with `admin/admin`. Change the login under **Admin**. In **Status**, pick a city and import your sources. In Plex **Live TV & DVR**, add the tuner address, choose its local guide, and map the channels. For Jellyfin, open **Connect to Jellyfin** in Antennarr and enter the M3U and XMLTV URLs in **Dashboard → Live TV**. Add cities or edit channels under **Tuners**. A channel needs a working feed to play. [Tuner setup](MULTI-TUNER.md)

## Compose

Use Docker Compose 2.24.4 or later for the port-range overlay. Start with the files from the release you’ll run.

```sh
git clone --branch stable --depth 1 https://github.com/fxPPC/Antennarr.git
cd Antennarr
cp portable.env.example .env
```

In `.env`, set `ANTENNARR_DATA_DIR` to your data directory. The example selects `antennarr/antennarr:1.2`. Set `ANTENNARR_BIND` and `ANTENNARR_PLEX_HOST` to the server’s private LAN address, then pull and start the image.

```sh
docker compose -f compose.portable.yaml -f compose.range.yaml pull
docker compose -f compose.portable.yaml -f compose.range.yaml up -d --no-build
```

The base Compose file alone uses the older port layout. Keep your existing overlays when upgrading. [Build from source](BUILD.md)

### Plex on a shared Docker network

For a shared user-defined bridge, set `PLEX_NETWORK` to its name and `ANTENNARR_PLEX_HOST=antennarr`. Include `compose.network.yaml` **before** `compose.range.yaml` in both the pull and start commands.

```sh
docker compose -f compose.portable.yaml -f compose.network.yaml -f compose.range.yaml up -d --no-build
```

For Docker without Compose, substitute your network name and local appdata directory below. The web interface is available on the Docker host at `http://127.0.0.1:39192`. On the shared network, Plex can reach the first tuner at `http://antennarr:39193`.

```sh
docker run -d --name antennarr --network YOUR_PLEX_NETWORK --restart unless-stopped \
  -p 127.0.0.1:39192:39192 \
  -e ANTENNARR_PORT_RANGE=39192-39198 -e ANTENNARR_BASE_URL=http://antennarr \
  --log-driver json-file --log-opt max-size=5m --log-opt max-file=2 \
  -v /YOUR/APPDATA/antennarr:/data antennarr/antennarr:1.2
```

## NAS permissions

The default UID and GID are `10001:10001`. To use your NAS user and group, set `PUID` and `PGID` in `.env` or pass `-e PUID=YOUR_UID -e PGID=YOUR_GID`. The entrypoint sets ownership in `/data` before dropping root privileges.

If your NAS blocks ownership changes, grant the chosen account write access to the appdata directory and its contents. Run with `--user YOUR_UID:YOUR_GID` and remove or match any `PUID` and `PGID` overrides. With `--cap-drop ALL`, use explicit non-root mode or the ownership and setup capabilities in the Compose template. Keep privileged mode off and restrict write access to the account that needs it.

## HTTPS reverse proxy

Forward the admin hostname to the web port (39192 by default, or your existing admin port). Terminate HTTPS at the proxy and keep tuner ports private. Set `ANTENNARR_TRUSTED_PROXIES` to the proxy IP Antennarr sees. Have the proxy send the client’s address in `X-Forwarded-For`, then recreate the container.

## Upgrade

1. Download a full backup under **Admin → Backup & restore**. Save your deployment configuration separately. For Docker, also save the image you currently run if you want to roll back to that exact patch.
2. Stop playback. Change only the image tag to `antennarr/antennarr:1.2`. Keep your data mount, Docker network and aliases, port mappings, listener variables, and advertised Plex address.
3. Pull and recreate the container. With Compose, use `pull` followed by `up -d --no-build` with the same files and project. Check the tuner addresses and lineups in Plex or Jellyfin.

Stable 1.2 uses schema 11, introduced in beta 3. Antennarr upgrades the catalogue before serving requests. It keeps existing tuner and channel IDs. [Jellyfin setup](MULTI-TUNER.md#connect-jellyfin-live-tv-in-12)

### Try the 1.3 beta

For a standalone Linux install, download the archive for AMD64 or ARM64 from the beta release. Extract `antennarr`, install `ffmpeg` and `ffprobe` on your PATH, and run Antennarr as an unprivileged user with `ANTENNARR_DATA` set to a writable directory.

Prefer a separate data directory and seven unused ports if you want to keep stable running. Use `antennarr/antennarr:v1.3.0-beta.2` to pin the beta. If you upgrade in place, save a full backup from 1.2 first. To return to 1.2, stop the beta, set aside its schema 12 data, and use the 1.2 image with your original data or restore the 1.2 backup into an empty data directory.

In the beta, backups are under **Settings → Login & backups**. **Settings → Network** can save the tuner URL and an application-managed port range for the next restart. When Compose supplies listener settings, edit its port mappings and environment together.

**Save the current Docker image.** For a container named `antennarr` running v1.2.0, run these commands before upgrading. Substitute your container name and current version as needed. Keep the archive with your deployment backup.

```sh
docker image tag "$(docker container inspect --format '{{.Image}}' antennarr)" antennarr-rollback:v1.2.0
docker image save -o antennarr-v1.2.0-image.tar antennarr-rollback:v1.2.0
```

**Rollback from v1.2.2 to v1.2.1.** Both patches use schema 11. Stop playback and Antennarr. If needed, reload the saved image with `docker image load -i antennarr-v1.2.1-image.tar`. Set your deployment image to `antennarr-rollback:v1.2.1`, keep the same appdata, ports, and network, and recreate the service. With Compose, use `docker compose up -d --no-deps --pull never antennarr` with your existing project and Compose files. On a desktop, stop the app and reinstall the [v1.2.1 package](https://github.com/fxPPC/Antennarr/releases/tag/v1.2.1). GitHub also retains the [v1.2.1 build instructions](https://github.com/fxPPC/Antennarr/blob/v1.2.1/docs/BUILD.md) and release inputs for rebuilding an older image.

**Rollback to an earlier schema.** Stop 1.2 and save its data separately. Run the earlier version with its original data directory or restore the full backup made in that version into a fresh directory. This applies to 1.0 (schema 8), 1.1 (schema 9), and 1.2 previews using schema 10. Restore the same network, ports, and tuner URLs. Changes made since the backup belong to the newer installation.

## Manual backup, restore, and channel files

**Admin → Backup & restore** saves the accounts and credentials, queue, rosters, check progress, settings, channels, login, and tuner assignments and identities. Backups are manual. Keep the ZIP private. Save Docker settings, proxy configuration, and Plex’s own database separately.

Antennarr takes a consistent SQLite snapshot and copies the configuration, then releases the admin lock before compressing. You can check status or tune during compression. Allow up to 2 GiB of staging space plus the database snapshot and archive on `/data`. Finished archives stay in `/data/backups` until you remove them. Each archive excludes earlier backups.

Stop viewing before restoring. A restore replaces the app data and restarts Antennarr. A backup can contain up to **10,000 application files**, totalling at most **1 GiB compressed and 2 GiB unpacked**. Keep the same Plex server and tuner URL to preserve Plex’s Live TV setup.

To share channel definitions, use **Channel lineup export & import** on the selected tuner. Import replaces that tuner’s channels and rebuilds its rosters. Other tuners keep their channels. Use a full backup if you also need accounts, passwords, streams, or rosters.

## Troubleshooting and logs

- **Web interface won’t open.** Check the bind address, port mapping, and container. A loopback address works only on the host.
- **Plex can’t find the tuner.** From Plex’s network, try the tuner address shown under **Tuners**. You can add it manually. The web port is for administration.
- **A channel won’t play.** Check its roster and recent events for a working feed.
- **Permission denied.** Check the UID, GID, and ownership throughout the appdata directory.
- **Status looks idle.** Full rosters pause checks. Playback and provider cooldowns can also defer work. **Status** shows the current task and warnings.

Read recent logs with `docker logs --tail 200 antennarr`. In **Admin → Application logging**, choose **Normal** for warnings and errors, **Debug** for more detail, or **None** for quiet operation. Changes apply immediately. At startup, errors are logged until listeners are ready. The supplied Docker commands and templates limit log retention.

Remove source URLs, tokens, credentials, and backups from public reports. Event history has a size limit, so removal counts can outlast individual events.

For an installed service, use `--restart unless-stopped`. The `--rm` option removes the container when it stops, and Docker’s `system prune` removes stopped containers. For narrower cleanup, prune images or build cache. Keep your appdata volumes.

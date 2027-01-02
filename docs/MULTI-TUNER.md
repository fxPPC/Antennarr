# Setting up city tuners

Each tuner has its own channels and Plex address. Choose from these 20 presets. The guide locations are starting points. Check the station and local edition in Plex when mapping channels.

| City | Editable channels | Guide location | Verified Plex lineup |
| --- | ---: | --- | --- |
| New York City | 148 | 10001 | — |
| London | 109 | SW1A 1AA | — |
| Mexico City | 15 | 06000 | — |
| Mumbai | 23 | 400001 | — |
| Berlin | 34 | 10115 | — |
| Amsterdam | 22 | 1012 JS | — |
| Toronto | 28 | M5V 2T6 | Bell Fibe TV |
| Madrid | 28 | 28001 | Movistar TV |
| Paris | 30 | 75001 | Free |
| Rome | 26 | 00184 | Sky Q |
| Warsaw | 30 | 00-001 | Canal+ |
| Lisbon | 29 | 1100 | MEO Fibra |
| São Paulo | 29 | 01001 | Net TV |
| Stockholm | 20 | 11120 | Tele2 |
| Copenhagen | 22 | 1050 | Norlys |
| Oslo | 19 | 0150 | Telenor |
| Buenos Aires | 9 | C1064 | Cablevisión - Capital Federal |
| Bogotá | 13 | 110111 | Claro TV Colombia (DTH) |
| Brussels | 16 | 1000 | Proximus |
| Zürich | 16 | 8001 | Sunrise TV (Deutschschweiz) |

## First-run setup

Open the web interface on the first port (39192 by default). Sign in with `admin/admin` and change the login. On a fresh installation, open **Overview** and choose a city in the setup wizard. In 1.3.1, the first screen also asks whether to [maintain XMLTV guides](#plex-and-guides). Select **Next** to save your choice and enable the tuner. Import your sources, then add the tuner address in Plex or use **Connect to Jellyfin** for the playlist and any available guide URL. [Docker setup](INSTALL.md#start-a-fresh-installation) · [Desktop setup](NATIVE.md)

You can skip the wizard and reopen it under **Settings → Login & backups**. Add other cities in **Tuners**. New tuners start disabled until you enable them. An upgrade keeps your tuners, channels, and enabled settings.

After **Finish setup**, allow time to find feeds. Filling every channel can take more than 24 hours. **Open Sources** lets you add accounts for missing channels and backups.

Disabling a tuner reserves its port. Removing it frees the slot immediately. The next tuner takes the lowest free slot and gets a new Plex device ID.

## Web and tuner ports

Set `ANTENNARR_PORT_RANGE` to seven consecutive TCP ports. For example, `41000-41006` puts the web interface on 41000 and six tuners on 41001–41006. Restart after changing the range and update the addresses in Plex.

| Fresh-install default | Purpose |
| --- | --- |
| 39192 | Web UI and administration API |
| 39193–39198 | Six tuner slots, with independent device IDs and channel lineups |

The [Compose setup](INSTALL.md#compose) uses Compose 2.24.4 or later and binds to loopback by default. For Plex on another computer, set `ANTENNARR_BIND` to the Docker host’s private LAN IP and `ANTENNARR_PLEX_HOST` to an address Plex can reach. The web interface will share that private interface. To keep the web UI on the host and the tuners on the LAN, publish them separately.

```sh
docker run -d --name antennarr --restart unless-stopped \
  -p 127.0.0.1:41000:41000 \
  -p YOUR_SERVER_LAN_IP:41001-41006:41001-41006 \
  -e ANTENNARR_PORT_RANGE=41000-41006 \
  -e ANTENNARR_BASE_URL=http://YOUR_SERVER_LAN_IP \
  -v /YOUR/APPDATA/antennarr:/data antennarr/antennarr:1.3
```

If Plex shares Antennarr’s private Docker network, give Antennarr the `antennarr` network alias and set `ANTENNARR_BASE_URL=http://antennarr`. Antennarr adds the tuner port. Forward only the web port through an HTTPS reverse proxy.

### Upgrading an existing Plex installation

Make a full backup in **Settings → Login & backups** and save your deployment configuration. Stop playback and change the image tag. Keep your existing Compose files, network and aliases, port mappings, listener variables, advertised address, and appdata. Plex can keep using its saved addresses and device IDs.

Older setups keep their primary tuner on 9192, additional tuners from 9200, and the primary-only listener on 5004 if previously enabled. Switch to the range overlay only for a fresh installation or when you’re ready to update the ports in Plex.

## Plex and guides

If you only use [Plex’s own guide](https://support.plex.tv/articles/using-an-xmltv-guide/), choose **No, save data** in the wizard or turn off **Maintain XMLTV guides** under **Settings → Guides**. This stops guide downloads, disables XMLTV exports, and hides XMLTV links across all tuners. Leave it on if any client uses Antennarr’s listings.

The global switch preserves saved listings and each tuner’s guide preference. Turning off **Maintain programme guides** under an individual tuner’s **Tuner settings** clears that tuner’s listings.

Add each enabled tuner separately in Plex. For New York, try ZIP **10001**. For London, try **SW1A 1AA** and choose BBC One London and ITV1 London. London’s preset numbers are local tuner numbers. When two tuners use the same number, check the guide mapping for each device.

All devices advertise the same global viewer limit and share account and provider limits. Adding a tuner doesn’t increase capacity. Viewers of the same channel share its primary feed and live backup. Channels on different tuners have separate IDs and playback sessions, even when names or numbers match.

## Data and future markets

Each tuner owns its channels, aliases, exclusions, policies, and rosters (the lists of tested feeds). Accounts and source catalogues are shared. Imports, exports, clears, and resets affect only the selected tuner. Disabling it stops background checks and new streams. Existing viewers can finish. Removing the tuner requires confirmation.

Choose **Automatic**, **720p**, **1080p**, or **UHD (4K)** for each tuner. Entering or leaving UHD rebuilds its rosters or restores assignments saved in the last hour. The other settings exclude feeds labelled UHD, Ultra HD, 4K, 8K, or 2160p/i.

A preset copies channel definitions when you add it. It contains no accounts or playable URLs. Updates preserve your edits. To add a market, add a preset to the registry and test its matching rules. For example, London accepts a UK-labelled CNN feed as CNN International when the guide ID is `cnn.uk`. Conflicting or uncertain UK/US labels stay unassigned.

Version 1.3 upgrades older catalogues to schema 12 before workers start. Save a full backup before upgrading, and keep your Docker settings and media server database separately. [Upgrade and rollback](INSTALL.md#upgrade)

## Connect Jellyfin Live TV

1. In the wizard or **Tuners**, choose a city and select **Connect to Jellyfin**.
2. In Jellyfin **Dashboard → Live TV**, add an **M3U Tuner** and paste that tuner’s `/playlist.m3u` URL.
3. If you want Antennarr’s listings, choose **Yes, keep listings up to date** in the wizard and leave the tuner’s own guide enabled. In Jellyfin, add **XMLTV** under guide data providers, paste the tuner’s `/guide.xml` URL, and refresh. Use an address the Jellyfin server can reach.

Repeat for each city. The playlist and guide share persistent channel IDs.

## Checking a channel’s backup

Choose **One provider host** in **Overview** or a tuner’s **Lineup**. **One catalogue host** means all eligible matches use the same host. **One verified host** means the verified roster relies on a single host, even if other candidates exist. A channel can be ready to watch and still depend on one provider.

For cross-country playlists, include a single quoted country code such as `tvg-country="IT"` alongside the station name and ID. Reimport a saved playlist if an older release discarded those country codes. Conflicting country information needs review.

During playback, open **Delivery details** to compare the shared output with the last successful write to each viewer. **Recent viewer connections** lists the last 32 closures and refusals across all tuners. A client cancellation can be an ordinary channel change. Compare the UTC time and viewer number with server logs before attributing a drop to a source.

## Channel logos

In **Tuners**, open a tuner’s **Lineup**, expand a channel, and select **Edit channel**. Choose **Upload logo** or **Replace logo**. Save a new channel first. Logo changes take effect immediately and leave other edits alone. **Use automatic logo** removes your upload and restores the cached provider image if there is one.

[Desktop example](images/channel-logos-desktop.png) · [Phone example](images/channel-logos-mobile.png)

- Use a PNG, JPEG, or WebP file up to 2 MiB, 8 megapixels, and 4,096 pixels on either side. Antennarr stores a PNG up to 320 pixels on its longest side.
- Use **Missing logo**, **Logo download issues**, or **Shared logos** to find channels to review. Expand the channel to see its artwork source, failures, and any pending retry. Several stations may legitimately use the same image.
- When a provider reuses one link across channels on the same tuner, Antennarr prefers an available station-specific link. It keeps shared links as alternatives.
- Your upload takes priority. Otherwise, Antennarr looks for the matched XMLTV station’s icon, then artwork from a mapped M3U, portal, or Xtream stream. Only channel artwork is used. The live preview remains separate.
- **After upgrading**, reimport a one-off playlist to pick up its logo links. A catalogue or guide refresh can supply logos from those sources. Images arrive gradually while playback is idle and source checks are enabled. Large lineups can take several hours. A missing image leaves the channel name visible.
- Antennarr serves the logo from the tuner’s own address in the M3U playlist and, when enabled, the XMLTV guide. Users of the playlist need access to that address. Disabling XMLTV leaves playlist logos available.
- Refresh guide data in Jellyfin to pick up changes. If an older logo persists, save the XMLTV provider again in Jellyfin and refresh the guide. This worked with Jellyfin 12.4.0, which can cache the [XMLTV file for an hour](https://github.com/jellyfin/jellyfin/blob/master/src/Jellyfin.LiveTv/Listings/XmlTvListingsProvider.cs#L28).
- Full backups include logos and private source information. Lineup JSON excludes artwork. Replacing a lineup or deleting a channel removes its uploaded logos.

## Account programme guides

In **Tuners**, filter the city’s channels by **Missing guide** or **Conflicting listings**. Open **Compare guide sources** on a channel to see candidate stations, the last successful update, and why listings are missing. Use **Find another guide station** to search by name or ID. Check the local edition and programme times before choosing **Pin station**. **Use automatic selection** clears that station’s listings and lets the next refresh fill them again.

Antennarr first looks for guide data in the tuner’s subscriptions. To add an external feed, open **Programme guide settings**, enter the **External XMLTV URL**, select **Save feed**, then **Refresh listings**. Valid listings stay available during outages. While guides are enabled, the tuner exports them at `/guide.xml` using the channel IDs from `/playlist.m3u`.

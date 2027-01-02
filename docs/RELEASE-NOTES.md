# v1.4.0-beta.5

- If the last feed drops, Antennarr searches immediately and tries again after half a second if needed. Longer outages still slow the search to protect provider limits.
- At the viewer limit, one reconnect to a channel already playing can wait up to 250 ms for a slot. Existing viewers keep their slots. Plex controls its own sessions.
- **Overview** shows delivery gaps, source recovery, and the last 32 ended or refused connections. This history is private to the administration interface and clears on restart.
- **One provider host** highlights channels whose matches or verified feeds depend on a single host. **Lineup** also shows missing, shared, and failing logos. Channel-specific provider images take priority over reused links.
- Playlist imports use a single valid `tvg-country` code to distinguish regional stations. Conflicting or malformed declarations need review. Reimport older playlists to restore country codes that earlier versions discarded.
- The Linux runtime has [41 reviewed findings, including 15 rated High](https://github.com/fxPPC/Antennarr/blob/v1.4.0-beta.5/docs/security/1.4.0-beta.5-runtime-review.md). Both final scans must match the review and report no available fixes.

**Back up the catalogue before upgrading.** The first start rechecks saved matches once. This beta keeps schema 12.

Use `antennarr/antennarr:v1.4.0-beta.5`. The `1.3` and `latest` tags stay on the stable release. [Upgrade and recovery](https://github.com/fxPPC/Antennarr/blob/v1.4.0-beta.5/docs/INSTALL.md#upgrade)

# v1.4.0-beta.4

This beta focuses on feeds that keep sending data while the picture repeats or breaks up, and on viewers joining an existing live channel.

- Antennarr checks H.264 pictures for sustained, byte-identical loops even when the broadcast timestamps keep advancing. A single replay prompts a closer check. A persistent loop can trigger a switch to a working backup.
- The decoder checks now recognise missing slices that the decoder conceals and damaged reference pictures that it replaces. Two separate affected samples are needed for a switch. Antennarr keeps the connection open if there is no usable alternative.
- A new viewer waits for a fresh frame before receiving cached video. A slow reader making progress gets up to ten seconds for a large write. A stalled reader still times out after five seconds.
- The monitor reports replay and damage observations. Tuner logs show how long it has been since a viewer last received a successful flush. Plex controls its own library and playback sessions.
- The Linux runtime has [41 reviewed findings, including 15 rated High](https://github.com/fxPPC/Antennarr/blob/v1.4.0-beta.4/docs/security/1.4.0-beta.4-runtime-review.md). Both final scans must match the review and report no available fixes.

**Test on separate data and back up before upgrading.** This is a prerelease. Sparse corruption and loops that have been re-encoded can still go undetected.

Use `antennarr/antennarr:v1.4.0-beta.4`. The `1.3` and `latest` tags stay on the stable release. [Upgrade and recovery](https://github.com/fxPPC/Antennarr/blob/v1.4.0-beta.4/docs/INSTALL.md#upgrade)

# v1.4.0-beta.3

This beta focuses on keeping live TV and recordings playable when a feed fails or a viewer reconnects.

- Antennarr checks the video format of each backup before switching. It can keep a player running across a resolution change. If only an incompatible format is available, Antennarr ends the stream after looking for a match. A player that does not reconnect automatically will need a fresh tune.
- A stalled viewer has its own write deadline. Cancelling or reconnecting one player releases its slot and leaves other players on the channel running. The logs give each connection a temporary number and report delays, bytes sent, and why it ended.
- New H.264 streams repeat matching video headers to help decoders that start between keyframes. This adds a small amount of data. A seek can still need the next independent picture, and existing recordings are unchanged.
- New tests decode audio and video through a feed change, compare pictures and timestamps, and check overlapping viewers and slow connections.
- The Linux images retain [41 reviewed findings, including 15 rated High](https://github.com/fxPPC/Antennarr/blob/v1.4.0-beta.3/docs/security/1.4.0-beta.3-runtime-review.md). Neither scan reports a packaged fix.

**Back up before upgrading and test on separate data.** Beta data formats can change. Restore the original backup to return to an earlier build. [Upgrade and recovery](https://github.com/fxPPC/Antennarr/blob/v1.4.0-beta.3/docs/INSTALL.md#upgrade)

Use `antennarr/antennarr:v1.4.0-beta.3`. The `1.3` and `latest` tags stay on the stable release.

# v1.4.0-beta.2

This beta speeds up playlist imports and channel matching. Antennarr now prepares database statements once per batch and skips unnecessary scans of channel names. Thanks to jsvzhsgsh for [the performance improvements](https://github.com/fxPPC/Antennarr/pull/245).

- The New York City preset now has 148 channels. REVOLT 291 has left the Spectrum guide. Ovation 187 was already absent. **Existing tuners keep their saved channels.** If you use this guide, remove REVOLT from your lineup and disable its old mapping in Plex.
- New tests compare the stations selected for 17,567 channel labels across seven region settings and check the results of importing a playlist twice.
- The Linux images update 28 runtime packages, including security fixes in GLib and OpenSSL. Both scans still report [41 known findings, including 15 rated High](https://github.com/fxPPC/Antennarr/blob/v1.4.0-beta.2/docs/security/1.4.0-beta.2-runtime-review.md), with no packaged fix reported. This build also updates the date formatting library, browser test tools, and Windows build tools.

**Test on a separate copy.** Back up your data first. Version 1.4 keeps schema 12. Restore your original backup to return to the stable version.

Use the exact Docker tag `antennarr/antennarr:v1.4.0-beta.2`. The `1.3` and `latest` tags stay on the stable release. [Upgrade and recovery](https://github.com/fxPPC/Antennarr/blob/v1.4.0-beta.2/docs/INSTALL.md#upgrade)

# v1.4.0-beta.1

This beta adds channel logos to Overview, Lineup, and Guide. Jellyfin can read the same logos from the tuner’s M3U playlist and XMLTV guide. Channel IDs and playback addresses stay the same.

- Open **Tuners → Lineup → Edit channel** to upload a PNG, JPEG, or WebP. Choose **Use automatic logo** to remove your upload.
- Antennarr looks for a matched XMLTV icon, then artwork from eligible M3U, portal, or Xtream streams. Reimport a one-off playlist to pick up its image links. Logos arrive gradually while playback is idle and checks are enabled.
- If Jellyfin keeps an old logo after a guide refresh, save the XMLTV provider again and refresh the guide.
- Both Linux container images use the updated Wolfi glibc packages (2.44-r43). The [Linux runtime review](https://github.com/fxPPC/Antennarr/blob/v1.4.0-beta.1/docs/security/1.4.0-beta.1-runtime-review.md) lists 41 findings without a packaged fix. The release check requires both final scans to match the approved list exactly.

**Test on a separate copy.** Make a full backup in your current version first. Version 1.4 keeps schema 12. Full backups include logos, while lineup JSON excludes them. Use your original backup to return to the stable version.

The beta uses the exact Docker tag `v1.4.0-beta.1`. The `1.3` and `latest` tags stay on the stable release. [Channel logo setup](https://github.com/fxPPC/Antennarr/blob/v1.4.0-beta.1/docs/MULTI-TUNER.md#channel-logos) · [Upgrade and recovery](https://github.com/fxPPC/Antennarr/blob/v1.4.0-beta.1/docs/INSTALL.md#upgrade)

# v1.3.4

- Large playlists import faster. Antennarr reuses database statements and avoids repeated work when matching channel names. Thanks to jsvzhsgsh for [the original changes](https://github.com/fxPPC/Antennarr/pull/245).
- Saving a channel and moving to another draft no longer lets a late reply change the new draft. Opening **Edit** from the guide returns you to the channel editor.
- If you change a channel’s aliases during a guide refresh, Antennarr discards the old match.
- The New York City preset now contains 148 channels. REVOLT 291 has left the Spectrum guide. Ovation 187 was already absent. Existing tuners keep their saved channels. Remove REVOLT and its Plex mapping manually if needed.
- The Linux image updates 33 packages, including glibc, GLib, and OpenSSL. The [Linux review](https://github.com/fxPPC/Antennarr/blob/v1.3.4/docs/security/1.3.4-runtime-review.md) covers 41 remaining findings, including 15 rated High, with no packaged fix reported.

Back up your data before upgrading. This patch keeps schema 12 and remains compatible with earlier 1.3 releases. [Upgrade and restore](https://github.com/fxPPC/Antennarr/blob/v1.3.4/docs/INSTALL.md#upgrade)

```sh
docker pull antennarr/antennarr:v1.3.4
```

# v1.3.3

- Antennarr remembers recent playback failures when choosing a replacement stream and prefers a backup on a different host when equally suitable sources are available.
- H.264 source changes discard unfinished pictures and wait for a usable entry point. Overlapping AAC audio no longer moves the video clock backwards during a handoff.
- Overview reports the age of roster checks and distinguishes primary, standby, and startup failures. Removing a source no longer erases its contribution to playback totals.
- Background checks avoid unnecessary catalogue downloads and read less media during probes.
- Sources hides guide bandwidth and the Programme guides row when XMLTV is off or no enabled tuner uses it.
- Updated the Linux container base and cleared source colour primaries before resizing thumbnails. The [Linux runtime review](https://github.com/fxPPC/Antennarr/blob/v1.3.3/docs/security/1.3.3-runtime-review.md) covers the remaining package findings.

Download the universal macOS or Windows installer, the standalone Linux archive for AMD64 or ARM64, or the Docker image for either Linux architecture. Standalone Linux installations require FFmpeg and FFprobe on your PATH.

Back up your appdata and deployment settings before upgrading. Version 1.3.3 keeps database schema 12. [Installation and recovery](https://github.com/fxPPC/Antennarr/blob/v1.3.3/docs/INSTALL.md)

```sh
docker pull antennarr/antennarr:v1.3.3
```

# v1.3.2

- Added the [Unraid Docker template](https://github.com/fxPPC/Antennarr/blob/main/templates/antennarr.xml) and [Community Apps repository profile](https://github.com/fxPPC/Antennarr/blob/main/ca_profile.xml). The template follows the stable Docker image.
- Updated the Linux container base and its OpenSSL packages from Wolfi. The [Linux runtime security review](https://github.com/fxPPC/Antennarr/blob/v1.3.2/docs/security/1.3.2-runtime-review.md) documents the remaining package findings.

Download the universal macOS or Windows installer, the standalone Linux archive for AMD64 or ARM64, or the Docker image for either Linux architecture. Standalone Linux installations require FFmpeg and FFprobe on your PATH.

Back up your appdata and deployment settings before upgrading. Version 1.3.2 keeps database schema 12. [Installation and recovery](https://github.com/fxPPC/Antennarr/blob/v1.3.2/docs/INSTALL.md)

```sh
docker pull antennarr/antennarr:v1.3.2
```

# v1.3.1

- Turn XMLTV guide maintenance on or off for all tuners in Settings. First-run setup asks which to use. M3U playlists remain available when XMLTV is off.
- Guide refreshes share a rolling hourly data limit and prioritise channels with missing listings. The scheduler defers oversized downloads and preserves existing listings when a partial refresh would leave gaps.
- Sources shows hourly guide usage and the busiest feeds. Overview and Activity omit duplicate diagnostics.

Download the universal macOS or Windows installer, the standalone Linux archive for AMD64 or ARM64, or the Docker image for either Linux architecture. Standalone Linux installations require FFmpeg and FFprobe on your PATH.

The Linux images include a glibc update from Wolfi. The [Linux runtime security review](https://github.com/fxPPC/Antennarr/blob/v1.3.1/docs/security/1.3.1-runtime-review.md) documents the fixes and remaining findings.

Back up your data and deployment settings before upgrading. Version 1.3.1 keeps database schema 12. [Installation and recovery](https://github.com/fxPPC/Antennarr/blob/v1.3.1/docs/INSTALL.md)

```sh
docker pull antennarr/antennarr:v1.3.1
```

# v1.3.0

Antennarr 1.3 introduces the redesigned workspace, account-list imports and Redlisten Autofeed, separate account and stream failure rules, and live thumbnails. Guide maintenance can be switched off for individual tuners, and each tuner’s M3U playlist can be downloaded.

This release includes the v1.2.3 backup and restore fixes, FFmpeg and FFprobe validation, and refreshed dependencies. The bundled FFmpeg scan findings and their applicability to Antennarr are documented in the [security review](https://github.com/fxPPC/Antennarr/blob/v1.3.0/docs/security/1.3.0-ffmpeg-review.md). Download the universal macOS or Windows installer, or the standalone Linux archive for AMD64 or ARM64. Linux requires FFmpeg and FFprobe on your PATH. The Docker image supports both architectures.

Back up your data and deployment settings before upgrading. Version 1.3 uses database schema 12. To return to 1.2, restore a backup made with the previous release. [Installation and recovery](https://github.com/fxPPC/Antennarr/blob/v1.3.0/docs/INSTALL.md)

```sh
docker pull antennarr/antennarr:v1.3.0
```

# v1.3.0-beta.2

- Redlisten Autofeed is available in Sources and in the first-run setup wizard.
- The updated workspace groups diagnostics and lets you download a tuner’s M3U playlist.
- Programme guide maintenance can be switched off for each tuner.

Download the universal macOS or Windows installer, or the standalone Linux archive for AMD64 or ARM64. The Linux binary requires FFmpeg and FFprobe on your PATH. The Docker image supports both Linux architectures. Both Docker scan reports record the approved unfixed Low-severity FFmpeg finding, [CVE-2026-137076](https://images.chainguard.dev/security/CGA-8pv7-qjp5-pmcr).

```sh
docker pull antennarr/antennarr:v1.3.0-beta.2
```

Back up your data and deployment settings before upgrading. If you are keeping stable alongside the beta, use a separate data directory and ports. Stable v1.2.2 uses schema 11 and the beta uses schema 12. To return to v1.2.2 after an in-place upgrade, restore the pre-upgrade backup with the previous release. [Installation and recovery](https://github.com/fxPPC/Antennarr/blob/v1.3.0-beta.2/docs/INSTALL.md)

# v1.3.0-beta.1

## What’s new since v1.2.2

The first 1.3 beta keeps Plex and Jellyfin tuner setup familiar and redesigns the web interface. The sidebar leads to Overview, Tuners, Sources, Activity, and Settings. Switch between tuners from Overview, see channel health beside account activity, and choose System, Light, or Dark appearance. [Find your way around the new workspace](https://github.com/fxPPC/Antennarr/blob/v1.3.0-beta.1/docs/UI-1.3.md)

- **Sources and imports.** Submit one or more plain or Base64-encoded list URLs in the web interface or authenticated API. Each submission has its own result and history entry. Search and filter shared accounts and inspect their checks and related streams.
- **Separate strike rules.** Account failures, full accounts, and stream failures have independent rules. New installations default to two account failures, five confirmed full checks, and two stream failures. Full checks count at least six hours apart. A confirmed free slot resets the capacity streak.
- **Live thumbnails.** Overview takes a small still from the stream Antennarr is already sending. Reloads reuse it, and a successful failover refreshes it. Capturing a still uses the existing playback connection.
- **Network settings.** Save the advertised tuner address and an application-managed TCP port range for the next restart. Docker Compose and the Windows installer retain control of the ports they set.

**Autofeed is in development.** Sources includes a placeholder **Autofeed settings** page while the internal automation comes together. Manual imports and the authenticated import API are available in this beta.

## Try the beta

Use the universal Mac disk image (Apple silicon and Intel), Windows Setup (x64 and ARM64), or Docker (Linux amd64 and ARM64):

```sh
docker pull antennarr/antennarr:v1.3.0-beta.1
```

**[v1.2.2 remains the default stable release](https://github.com/fxPPC/Antennarr/releases/tag/v1.2.2).** Try the beta on a separate copy of your data and separate ports, or make a full backup from 1.2 before updating. The beta upgrades the catalogue to schema 12. To return to 1.2, stop the beta and restore the pre-upgrade backup with your previous version, ports, and tuner addresses. [Upgrade and rollback](https://github.com/fxPPC/Antennarr/blob/v1.3.0-beta.1/docs/INSTALL.md#upgrade)

The Docker image includes FFmpeg 9.1. Both Docker scan reports document the approved unfixed Low-severity finding, [CVE-2026-137076](https://images.chainguard.dev/security/CGA-8pv7-qjp5-pmcr).

# v1.2.3

This stable patch enforces the 10,000-file backup limit during creation and preserves files with SQLite sidecar names outside the catalogue directory on restore. The desktop launcher checks FFmpeg and FFprobe before running either. Release scans reject ignored findings. The catalogue stays on schema 11. [Stable release and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.2.3)

# v1.2.2

Automatic guide refreshes reuse current XMLTV listings per feed. Busy or failing sources no longer force healthy feeds to download again. Bulk transfers have a per-pass budget, repeated failures back off, and targeted station lookups still fill gaps in the published XMLTV schedule.

Antennarr checks repeated backwards H.264 picture timestamps and can switch away from a source with repeated decoded picture damage when a healthy standby is available. These checks accept normal frame reordering and tolerate isolated picture damage. The tuner output stays open across the switch.

Keep your existing data directory, tuner addresses, and ports. The catalogue stays on schema 11. Save a full backup and the running image before upgrading. [Upgrade and rollback](https://github.com/fxPPC/Antennarr/blob/stable/docs/INSTALL.md#upgrade)

The Linux release review allows one unfixed Low finding, CVE-2026-137076 in Wolfi FFmpeg 9.1-r1, only when both architecture scans match it exactly. [Version-specific security review](https://github.com/fxPPC/Antennarr/blob/v1.2.2/scripts/release-security-reviews.json)

# v1.2.1

Antennarr now checks each source’s audio and video timing against elapsed time during Plex and Jellyfin recordings. If a source runs fast or slow for a sustained period, Antennarr switches to an eligible backup. A change between AAC and Dolby audio keeps complete audio packets and preserves the shared tuner's recording clock.

A channel whose verified sources all come from one provider now checks an eligible feed from a different provider. A full roster keeps its existing sources until the new feed passes a fresh media check. Background checks respect known retry times and provider capacity. An active tune can still try an otherwise eligible source when it has run through its alternatives.

Guide retries reuse successful bulk listings while waiting for a busy source. Live status shows when Antennarr selected the replacement, submitted its first video, and next wrote to the shared output. **Upstream data received** shows HTTP response bytes by task and live source role since Antennarr started.

This is a schema 11 patch. Keep your existing data directory, ports, and tuner URLs when upgrading from v1.2.0. Both versions can read and write the same catalogue. Save a full backup before changing versions. [Upgrade and rollback](INSTALL.md#upgrade)

The Linux runtime has one known unfixed Low finding, CVE-2026-137076, in Wolfi FFmpeg 9.1-r1. The v1.2.1 review requires both final architecture scans to match this finding exactly. [Upstream FFmpeg fix](https://code.ffmpeg.org/FFmpeg/FFmpeg/pulls/26211) · [Version-specific review](../scripts/release-security-reviews.json)

# v1.2.0

Each tuner now works with Jellyfin through its M3U playlist and XMLTV programme guide. Plex and Jellyfin can share an upstream feed. The lineup shows current and upcoming programmes, conflicting listings, the first guide gap, and whether a busy subscription delayed a refill.

Recordings keep a continuous timeline when compatible backup feeds use different frame rates or picture reordering. Antennarr also prevents overlapping AAC audio frames. For H.264 feeds without a buffered decoder refresh picture, it waits up to two seconds for one before continuing with a logged fallback. Some open-GOP feeds can still produce a brief picture timing irregularity. Live status shows startup time and the output gap when playback switches sources. Event history retains failovers after a source is pruned. Diagnostics distinguish failed initial tune candidates from attempts to replace a primary or standby.

Admin requests have input limits, and stream lookup keys use an installation-specific hash. Back up before upgrading. Version 1.2 migrates older catalogues to schema 11 and keeps the existing tuner, channel, and stream IDs. For rollback to 1.1, restore the full backup made on 1.1. Beta.3 already uses schema 11.

Linux images are available for AMD64 and ARM64 under `v1.2.0`, `1.2`, and `latest`. The Mac disk image supports Intel and Apple silicon. Windows Setup selects x64 or ARM64.

The Linux images use Wolfi FFmpeg 9.1-r1. The maintainer reviewed one unfixed Low decoder finding, CVE-2026-137076, for this release. [Security review](https://github.com/fxPPC/Antennarr/blob/v1.2.0/scripts/release-security-reviews.json)

# v1.2.0-beta.3

**Save a full backup before upgrading.** Beta 3 migrates the catalogue to schema 11 and preserves channel and stream IDs. Returning to beta 2 or an older version requires a backup from that version.

The live status panel shows time to first output and the output gap across a source switch. Failure events identify whether the primary, standby, or a startup candidate stopped. Repeatedly busy accounts give other eligible accounts a turn, and become eligible again when Antennarr observes a free slot.

Each channel shows how many continuous hours of guide listings remain, when the first gap begins, and whether a busy source deferred the refill. Plex and Jellyfin continue to share upstream playback. Jellyfin uses each tuner’s M3U playlist and XMLTV guide.

Beta 3 bounds admin inputs, migrates stream lookup keys to a per-installation keyed hash, checks database paths, and verifies the Windows installer against the build checksum before the native smoke test runs it.

The Linux images include the OpenSSL security update. Both architectures retain one approved Low FFmpeg decoder finding, CVE-2026-137076. [Beta 3 security review](../scripts/release-security-reviews.json)

# v1.2.0-beta.2

Add the tuner’s M3U playlist and XMLTV guide to **Dashboard → Live TV** in Jellyfin. Plex and Jellyfin can share a stream. The lineup shows what’s on now and next, gaps in the guide, and which sources disagree. Antennarr can read account guides and import mixed or Base64-encoded source lists.

Beta 2 requests up to eight days of listings and checks individual station schedules when coverage falls below three days. Callsign and regional matching found 659 of 667 preset stations in the four-catalogue test, up from 651. Busy providers and viewers joining an existing channel cause fewer interruptions to other tuners.

The beta has one installer per desktop platform and a Linux amd64/ARM64 Docker image, `antennarr/antennarr:v1.2.0-beta.2`. **Back up your 1.1 data before upgrading** so you can restore it if you go back. [Mac disk image](https://github.com/fxPPC/Antennarr/releases/download/v1.2.0-beta.2/antennarr-v1.2.0-beta.2-macos-universal.dmg) · [Windows installer](https://github.com/fxPPC/Antennarr/releases/download/v1.2.0-beta.2/antennarr-v1.2.0-beta.2-windows-universal-setup.exe) · [Linux package scan and review](https://github.com/fxPPC/Antennarr/blob/v1.2.0-beta.2/scripts/release-security-reviews.json) [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.2.0-beta.2)

# v1.2.0-beta.1

The first 1.2 beta added shared Plex and Jellyfin playback, guide listings from subscriptions, and imports for MAC, Xtream, and direct-stream records in one list. MAC accounts need a subscriber playlist or supported login to supply channels. Try the beta on a copy of your 1.1 data and keep the original backup for rollback. [Runtime review](https://github.com/fxPPC/Antennarr/blob/v1.2.0-beta.1/scripts/release-security-reviews.json) [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.2.0-beta.1)

# v1.1.3

Plex gets a decodable picture when a second viewer joins a channel. Joining an existing stream or reaching the tuner’s viewer limit also lets background roster checks continue. Opening a new upstream feed still gives playback priority.

The patch recognises more city stations, including WPIX in New York and CNN International in London, and rechecks existing feeds on upgrade. On Docker, apply the port-range Compose file last when using it with the Plex network file. On Mac and Windows, the desktop log rotates while the app is running, and a log write failure no longer stops the tuner.

Use `antennarr/antennarr:v1.1.3` with your existing 1.1 data, ports, and network. To return from 1.1 to 1.0, restore a backup made in 1.0. The bundled FFmpeg 9.1 has a low-severity decoder finding. [Security notice](https://www.cve.org/CVERecord?id=CVE-2026-137076) [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.3)

# v1.1.2

Plex can read tuner names such as `News & Sport`. M3U imports keep commas in channel names and assign guide IDs to the right entry, including in Base64 playlists. The Linux images include glibc 2.44-r31 with the upstream fix for CVE-2026-124024. This patch uses the same data as 1.1.0 and 1.1.1. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.2)

# v1.1.1

The Tuners page clears its loading message, retries failed requests, and shows the right controls when you switch tuners. Full backup downloads work on hosts that restrict direct file-to-socket transfers and can still resume. The 1.1 data format stays the same. The Linux scan reported two medium and one low glibc finding. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.1)

# v1.1.0

Run several Plex tuners from one installation. Choose from 20 editable city lineups, each with its own Plex address and local guide. The default port range supports six tuners. The setup wizard helps add a city and import sources. Mac and Windows installers include FFmpeg and FFprobe.

**Back up your 1.0 data before upgrading.** 1.1 migrates it automatically. To go back, restore the 1.0 backup. Keep your network, ports, and Plex tuner addresses. Overlapping DVR recordings and recovery on real Plex clients still needed testing when 1.1.0 shipped. [1.1.0 test results](https://github.com/fxPPC/Antennarr/blob/v1.1.0/docs/V1.1-PLAN.md) · [Linux runtime review](https://github.com/fxPPC/Antennarr/blob/v1.1.0/scripts/release-security-reviews.json) [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.0)

# v1.1.0-beta.2

Ten new cities brought the total to 16. Removing a tuner freed its port, while existing tuners kept their ports and IDs. The Mac app waited for the tuner to stop on quit. New presets dropped Flix and 5DRAMA. Saved lineups kept their channels. The Linux scans reported two unfixed glibc findings. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.0-beta.2)

# v1.1.0-beta.1

The first 1.1 beta shipped desktop apps and six city presets. The wizard helped add a tuner, import sources, and connect Plex. Channels with the fewest working feeds got priority. The upgrade moved 1.0 data to schema 9. Rollback required the pre-upgrade backup. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.0-beta.1)

# v1.1.0-alpha.8

This ARM64 preview added a first-run choice of New York or London, saved the scan switch across restarts, and offered a playback quality setting for each tuner. Fresh installs started empty. Upgrading 1.0 preserved the primary tuner, channel edits, and rosters. Keep a 1.0 backup for rollback. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.0-alpha.8)

# v1.1.0-alpha.7

Output counted channels across all saved tuners in one query. Plex read the selected tuner’s lineup. Removing the last tuner kept administration available. Mac WebKit previews used a smaller entry page. The data stayed on schema 9. [Original development notes](https://github.com/fxPPC/Antennarr/blob/9f61b5977cd029da70ff619f2ae91494188e908c/docs/RELEASE-NOTES.md#v110-alpha7)

# v1.1.0-alpha.6

Busy history writes kept playback failure counts. One query counted catalogue reserves across channels. Tuners gained quality preferences. HTTP 503 responses deferred checks without adding a failure, while malformed authentication still counted. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.0-alpha.6)

# v1.1.0-alpha.5

Missing or unrecognised provider authentication flags counted towards the account’s consecutive failure limit. [Original development notes](https://github.com/fxPPC/Antennarr/blob/9f61b5977cd029da70ff619f2ae91494188e908c/docs/RELEASE-NOTES.md#v110-alpha5)

# v1.1.0-alpha.4

Full accounts waited an hour before discovery retried, while other providers could still fill rosters. New installations used a target of 15 streams per channel. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.0-alpha.4)

# v1.1.0-alpha.3 — GitHub preview

This GitHub preview brought 1.0.6 catalogue, playback, and media diagnostic fixes to the multi-tuner branch. Tests covered packaged FFmpeg on amd64 and ARM64 and upgrades from 1.0.0 and 1.0.4. To return to 1.0, restore its pre-upgrade backup. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.0-alpha.3)

# v1.1.0-alpha.2 — GitHub source preview

This GitHub source preview added independent New York and London tuners, each with its own port, identity, and channel numbers. Upgrading from schema 8 preserved the primary tuner and added London disabled. Real-client guide mapping and overlapping recordings were still open. Use separate test data and keep a 1.0 backup for rollback. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.1.0-alpha.2)

# v1.1.0-alpha.1 — unreleased development foundation

This unreleased milestone set out the multi-tuner and rollback plans. It included the 1.0.4 matching and playback fixes and tests for edited and disabled channels. Multi-tuner runtime support and the schema change came later. [Original development notes](https://github.com/fxPPC/Antennarr/blob/9f61b5977cd029da70ff619f2ae91494188e908c/docs/RELEASE-NOTES.md#v110-alpha1--unreleased-development-foundation)

# v1.0.4

The matcher covered more provider names across the US preset and rejected conflicting regional or service IDs. Existing feeds were checked again without changing saved channel definitions. Streams with late AAC audio got more time to start. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.0.4)

# v1.0.3

The US preset grew to 150 channels. An optional required station ID protected both primary and backup feeds. Conflicting names and guide IDs stayed unassigned. The Go update included the HTTP server fix for GO-2026-6859. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.0.3)

# v1.0.2

Full accounts released their roster places without gaining failure strikes. A fresh media check was required before readmission. The dashboard recovered from stalled requests, logs gave clearer playback errors, and backups released the admin lock before ZIP compression. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.0.2)

# v1.0.1

Dashboard counts refreshed in the background. Idle cleanup limited automatic spare feeds while keeping manual and rostered streams. Backups supported 1 GiB compressed and 2 GiB unpacked. Restores streamed to appdata. Set any reverse proxy’s upload limit accordingly. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.0.1)

# v1.0.0

The first stable release served one US lineup to Plex. It added lineup import and export, manual backups, application logging, and feed checks that give playback priority. The data format was schema 8. Installations on pre-v1 schemas 1–7 needed to upgrade through Beta 2 first. [Full release notes and downloads](https://github.com/fxPPC/Antennarr/releases/tag/v1.0.0)

[All releases, including the final 1.0 patches](https://github.com/fxPPC/Antennarr/releases) · [Release policy and roadmap](https://github.com/fxPPC/Antennarr/discussions/137)

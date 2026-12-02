# v1.2.0-beta.2

Antennarr 1.2 adds Jellyfin Live TV and DVR alongside Plex. Each enabled tuner supplies Jellyfin with an M3U playlist and an XMLTV programme guide built from the subscriptions that serve its channels.

## Upgrading from stable 1.1.2

- **Connect Jellyfin.** Choose **Connect to Jellyfin** in setup or **Tuners**. Add the two URLs under Jellyfin’s **Dashboard → Live TV** as an **M3U Tuner** and **XMLTV** guide, then refresh. Channel IDs survive renaming and renumbering. Plex keeps its HDHomeRun address, and both clients share playback.
- **Get listings from your accounts.** Guide IDs from each channel’s roster link it to account XMLTV feeds, guides advertised in playlists, and Xtream station schedules. Each provider counts once when comparing listings. You can also add an external XMLTV feed per tuner.
- **See what is on and fix gaps.** The lineup shows current and next programmes, working and backup feeds, and guide coverage. Filter for **Missing guide** or **Conflicting listings**. Under **Compare guide sources**, check the last update, search for a station, or pin a local edition.
- **Import subscriptions together.** Paste a list URL or its Base64 encoding in setup or **Sources** to import Xtream accounts, streams, and MAC-based subscriptions together. MAC subscriptions need an operator-issued playlist or subscriber login to supply channels.
- **Download once per platform.** One Mac disk image runs natively on Intel and Apple silicon. One Windows installer selects the native x64 or ARM64 app. Both include FFmpeg and FFprobe. On Linux AMD64 and ARM64, use `antennarr/antennarr:v1.2.0-beta.2`. [Mac disk image](https://github.com/fxPPC/Antennarr/releases/download/v1.2.0-beta.2/antennarr-v1.2.0-beta.2-macos-universal.dmg) · [Windows installer](https://github.com/fxPPC/Antennarr/releases/download/v1.2.0-beta.2/antennarr-v1.2.0-beta.2-windows-universal-setup.exe)

## Improvements since beta 1

- **Longer guides.** Antennarr asks supported Xtream accounts for eight days ahead and checks individual station schedules when coverage falls short of three days. Providers determine how much they supply. Gaps remain where no source supplies a usable listing.
- **More accurate stations.** Callsigns such as WNET and country-qualified station IDs help resolve local and national channels, including provider-decorated names. Matches distinguish regional editions, subchannels, and delayed feeds. Clearing a pin clears the old station’s listings. Antennarr recognises provider airing flags and rejects placeholder schedules.
- **City lineups.** All 20 presets were tested individually and together against four subscription catalogues. The matcher found 659 of 667 preset stations, up from 651, and recognised 81 additional feed assignments. Reusing each tuner’s matching rules reduces memory use during large refreshes.
- **Shared tuners and the queue.** Other city tuners can keep fetching guides when one provider is busy. A second viewer joining a stream leaves background checks running. **Status** distinguishes provider waiting periods from accounts at capacity. Setup explains how long rosters can take to fill and where to add more sources.

Before upgrading, save a full backup under **Admin → Backup & restore**. Returning to 1.1.2 requires that backup. Verify installers against `SHA256SUMS`. [Installation and upgrades](https://github.com/fxPPC/Antennarr/blob/v1.2.0-beta.2/docs/INSTALL.md) · [Desktop installation](https://github.com/fxPPC/Antennarr/blob/v1.2.0-beta.2/docs/NATIVE.md)

The Linux runtime review covers three glibc findings (CVE-2026-121758, CVE-2026-124024, and CVE-2026-126765) and one low-severity FFmpeg finding (CVE-2026-137076). Wolfi records the three glibc fixes before the installed 2.44-r31 package. The FFmpeg issue concerns decoder contexts reused across users. Antennarr starts a separate process for each media probe or stream. The release gate requires the same four findings on both architectures. [Package review and upstream references](https://github.com/fxPPC/Antennarr/blob/v1.2.0-beta.2/scripts/release-security-reviews.json)

# v1.2.0-beta.1

The first 1.2 beta adds account-sourced programme listings, shared Plex and Jellyfin playback, and MAC-based subscriber list imports. Test the beta on a copy of your data. To return to stable 1.1, restore the backup made before upgrading.

- Install the beta on Linux amd64 or ARM64 with `docker pull antennarr/antennarr:v1.2.0-beta.1`. Desktop downloads cover Apple silicon, Intel Macs, Windows x64, and Windows ARM64. Each download has a checksum in `SHA256SUMS`.
- The tuner now starts shared viewers at a decodable picture boundary. Legacy tuners report the device ID already used by Plex.
- The guide uses XMLTV feeds advertised in playlists, account-specific XMLTV, and short or extended station schedules from Xtream accounts. A tune can interrupt a refresh and completed guide work is retained. The guide shows why listings are missing and lets you search known stations.
- Enter a list URL in setup or Sources to import MAC, Xtream, and direct-stream records together. Base64-encoded list URLs are supported. An operator-issued playlist or subscriber REST account enables a MAC subscription. Records with only a portal address and MAC are saved for completion.
- Guide refreshes skip expired or revoked subscriptions, keep valid cached listings through provider outages, and discard billing notices supplied as programmes. Normal logs group guide errors and suppress repeated warnings. Desktop logs rotate during use.
- Channels keep their established lineup IDs across an upgrade. Listing coverage depends on the schedules supplied by your subscriptions or a configured XMLTV feed.

The Linux images use Wolfi glibc 2.44-r31. Grype reports two medium findings (CVE-2026-121758 and CVE-2026-124024) and one low finding (CVE-2026-126765). The packaged upstream revision includes all three fixes. The release includes both scan reports. [Runtime review and upstream fixes](https://github.com/fxPPC/Antennarr/blob/v1.2.0-beta.1/scripts/release-security-reviews.json)

# v1.1.2

This stable patch backports two fixes shipped in [v1.2.0-alpha.4](https://github.com/fxPPC/Antennarr/releases/tag/v1.2.0-alpha.4).

- **Plex tuner discovery.** Antennarr now serves valid UPnP device descriptions, including for tuner names such as `News & Sport`. In v1.1.1 and v1.2.0-alpha.3, strict XML readers could reject the description even though the tuner responded. [PR #110](https://github.com/fxPPC/Antennarr/pull/110)
- **M3U imports.** Channel names containing commas, such as `News, Los Angeles`, are preserved. Each channel keeps its own guide ID, even when the previous entry is incomplete or a channel name contains text resembling a playlist attribute. The fix covers plain and Base64-encoded playlists. [PR #111](https://github.com/fxPPC/Antennarr/pull/111)

The Linux images update glibc to 2.44-r31, which includes the upstream fix for CVE-2026-124024. [Upstream fix](https://gitlab.com/gnutools/glibc/-/commit/18d998ebe1af122188e5b08f6904f38a0d2ec217)

To upgrade on Docker, pull `antennarr/antennarr:v1.1.2` and recreate the container with its existing data volume, network, and ports. This patch uses the same data format as v1.1.0 and v1.1.1. [macOS and Windows installers](https://github.com/fxPPC/Antennarr/blob/v1.1.2/docs/NATIVE.md)

# v1.1.1

- The Tuners tab clears its loading message when the directory is ready. Choose a tuner name to open its lineup. Fresh installations and links to removed tuners each show their own message.
- When a settings, directory, or lineup request fails, the page explains the failure and retries automatically. Switching tuners hides the previous controls while loading and ignores late responses for the earlier selection. [Issue #101](https://github.com/fxPPC/Antennarr/issues/101)
- Full backup downloads now stream reliably on hosts that restrict direct file-to-socket transfers. Interrupted downloads can still resume.

For Docker, use `antennarr/antennarr:v1.1.1`. Existing installations can use their current data volume and port mappings. This patch keeps the v1.1.0 database format.

The Linux runtime scan reports three findings in glibc 2.44-r29, two medium and one low. The release includes the full scan and checksums.

# v1.1.0

Bring your authorised IPTV streams into Plex with separate local lineups, tested backup feeds, and a wizard that walks you through setup. For Docker on Linux amd64 or ARM64, pull `antennarr/antennarr:v1.1.0`. The `1.1` and `latest` tags also select this stable release. The previous US-only version remains available as `v1.0.9`. [Previous release](https://github.com/fxPPC/Antennarr/releases/tag/v1.0.9)

## Changes since 1.0

- Choose from 20 optional city tuners, including Brussels, Zürich, Buenos Aires, and Bogotá. Each has its own Plex address, local guide, and editable channels. The default port range supports six tuners at once, with shared viewer and source limits.
- Set up a new installation with the first-run wizard. The web UI lets you browse each tuner, find channels with thin rosters, and check their feeds. Channels with the fewest working feeds get priority when Antennarr fills rosters.
- Recover from a failed feed even when its replacement needs a later keyframe. Repeatedly full accounts yield their roster slots and wait longer between checks. Stream diagnostics distinguish denied requests, timeouts, and invalid media.
- Run the app on Apple silicon or Intel Macs, and on ARM64 or x64 Windows. Each download bundles FFmpeg and FFprobe. Use the menu bar or notification area to check activity, open settings, start at login, or quit. Docker remains the best-supported platform. [Choose a desktop installer](https://github.com/fxPPC/Antennarr/blob/v1.1.0/docs/NATIVE.md)

Verification of overlapping DVR recordings and playback recovery on real Plex clients remains open. [Test coverage](https://github.com/fxPPC/Antennarr/blob/v1.1.0/docs/V1.1-PLAN.md)

Before upgrading, download a full backup under **Admin → Backup & restore**. Keep the existing data mount, network, port mappings, and Plex tuner address. Returning to 1.0 requires restoring that backup. [Upgrade guide](https://github.com/fxPPC/Antennarr/blob/v1.1.0/docs/MULTI-TUNER.md#upgrading-an-existing-plex-installation)

Grype reports five findings in glibc 2.44-r29 on Linux amd64 and ARM64 (three medium and two low). Wolfi records fixes for two of them in 2.44-r25. Publication requires both final scans to match the approved review. [Wolfi advisory database](https://packages.wolfi.dev/os/security.json) · [Security review](https://github.com/fxPPC/Antennarr/blob/v1.1.0/scripts/release-security-reviews.json)

# v1.1.0-beta.2

- Choose from 16 city presets. The new choices are Toronto, Madrid, Paris, Rome, Warsaw, Lisbon, São Paulo, Stockholm, Copenhagen, and Oslo. The 261 new channels each matched at least eight distinct provider catalogues in the test sample. Each preset uses a Plex guide for its city. On a fresh installation, six tuner slots share the same account and viewer limits.
- Removing a tuner frees its port on both legacy and range-based installations. Previously removed tuners stop counting against capacity on upgrade. Saved tuners keep their ports and device IDs.
- New York City and London have 149 and 109 channels respectively in new presets. This release removes Flix and 5DRAMA from the defaults. Existing installations retain their saved channel selections and numbers.
- On macOS, quitting the app or logging out now waits for the tuner service to stop.
- The embedded database uses the updated SQLite Go driver, v1.63.0.
- Authenticated dashboard assets have their own request limit so a quick browser refresh can load the modules needed by the admin page.

The Linux runtime has two known, unfixed findings in glibc 2.44-r24, CVE-2026-115819 (medium) and CVE-2026-100290 (low). The private Linux test images report the same two findings on amd64 and ARM64.

# v1.1.0-beta.1

## What changes when you upgrade from 1.0

- **Run several Plex tuners from one installation.** Each tuner has its own Plex address, channel lineup, and playback quality preference. Choose from New York City, London, Mexico City, Mumbai, Berlin, and Amsterdam. Fresh installs use one configurable seven-port range for web administration and six tuners. Upgrades preserve existing tuner addresses, identities, and channel edits.
- **Run Antennarr directly on macOS or Windows.** Drag the Mac app into Applications or run the Windows installer. Both are available for ARM64 and Intel/AMD processors. FFmpeg and FFprobe are bundled. From the Mac menu bar or Windows notification area, check live viewers and channel coverage, open settings, set Antennarr to start at login, or quit. Docker remains the best-supported option. [Desktop downloads and setup](https://github.com/fxPPC/Antennarr/blob/v1.1.0-beta.1/docs/NATIVE.md)
- **Give channels with the fewest feeds first pick.** Antennarr spreads working feeds across more source accounts and can still use an account that supplies other channels when alternatives are scarce. Channel matching distinguishes local editions and time-shifted feeds.
- **A first-run wizard walks you through setup.** Choose a city tuner, import an authorised source list, and find the address to add in Plex. The wizard is optional for existing installations.
- **Find and manage channels more easily in the web UI.** Select an empty or partial roster count in Status to see the channels, search across tuners, or pause scans in Sources while existing channels keep playing.

**Before upgrading**, make a manual backup of your 1.0 data and try the beta on a separate copy. The beta upgrades the database to schema 9. Returning to 1.0 requires the pre-upgrade backup. Multi-tuner guide mapping and recordings with overlapping channel numbers still need testing in Plex.

Stable 1.0 remains the default. To try the beta on Linux amd64 or ARM64, pull `antennarr/antennarr:v1.1.0-beta.1`. [Multi-tuner setup](https://github.com/fxPPC/Antennarr/blob/v1.1.0-beta.1/docs/MULTI-TUNER.md)

# v1.1.0-alpha.8

## Changes since v1.0.x

- A single installation can serve several Plex tuners, each with its own guide, channel numbers, channel rules, and rosters. New York City and London are available as editable presets. You can also run with one tuner or none.
- Fresh installs start with zero tuners, channels, and accounts. First-time setup lets you choose a market. Adding a preset creates a disabled tuner so you can check its guide and address before enabling it.
- The **Scans active** switch in Sources pauses background checks and saves your choice across restarts. Existing rosters remain available for playback.
- Status links each coverage count to the affected channels. Open a tuner to search and edit its channels or find its Plex address. Sources shows how many accounts an import added and how many were already present.
- Each tuner has a single preferred playback quality setting: Automatic, 720p, 1080p, or UHD (4K). All tuners share the outgoing stream limit. Viewers watching the same channel share its upstream feeds.
- Opening a 1.0 data directory upgrades it from schema 8 to 9. The primary tuner keeps its identity, channel edits, and rosters. Existing 1.1 installations reopen their saved lineup. Make a manual backup before upgrading if you need a route back to 1.0.

The ARM64 Docker image is `antennarr/antennarr:v1.1.0-alpha.8`. Stable tags `1.0` and `latest` point to v1.0.7. Multi-market Plex recordings with overlapping channel numbers still need wider testing.

# v1.1.0-alpha.7

- Output counts channels across all saved tuners in one query. Plex reads only the selected tuner’s enabled lineup.
- Zero, one, and multiple tuners are supported. Removing the final tuner keeps administration available after restart.
- Bare Mac WebKit previews get a lightweight entry page, preserving the request allowance for the dashboard.
- The 1.1 beta format baseline remains schema 9.

# v1.1.0-alpha.6

- Preserve playback failure strikes while history writes are busy.
- Count catalogue reserves across channels in one local query.
- Choose Automatic, 720p, or 1080p under each tuner in Output. Other resolutions can still serve as fallbacks.
- Honour provider HTTP 503 responses as deferrals without striking accounts. Malformed authentication responses still count.

# v1.1.0-alpha.5

Missing or unrecognised provider authentication flags are reported as malformed responses. They count towards the configured consecutive account failure limit.

# v1.1.0-alpha.4

Full accounts wait an hour between discovery retries. Roster checks continue across available providers while others are blocked. New installations default to 15 streams per channel.

# v1.1.0-alpha.3 — GitHub preview

- Bring the v1.0.6 catalogue, HLS playback, guarded demuxing, and credential-safe media diagnostic fixes into the multi-tuner branch.
- Refresh the container runtime and run native amd64/ARM64 media and permission tests against its packaged FFmpeg.
- Test upgrades and manual restore from published v1.0.0 and v1.0.4 images, preserving user-edited channels and tuner identities.
- Keep the independent US and London tuners, London matching rules, and existing 1.1 data format unchanged.

GitHub prerelease only. Docker Hub and Slander remain on the stable 1.0 series. Use separate test appdata; returning to 1.0 requires a manually created pre-upgrade backup.

---

# v1.1.0-alpha.2 — GitHub source preview

- Add independently enabled **USA - New York City** and **UK - London** tuners. London has 110 editable channels, informed by 22 provider catalogues and current broadcaster listings, with conservative region, service, timeshift, and sister-channel exclusions.
- Give each tuner a stable identity and private listening port. The existing primary address stays unchanged; additional devices use a configurable `9200–9207` range. Channel numbers may overlap between tuners.
- Add tuner cards, enable checkboxes, scoped editing, roster counts, lineup import/export, reset, removal, and preset addition under Output. Mobile layouts and cross-tuner search are supported.
- Share account budgets, provider pacing, and the global outgoing-stream limit. Viewers of the same channel share upstream work; different market channels remain separate.
- Upgrade schema 8 transactionally to schema 9, preserving primary channel IDs, edits, mappings, rosters, and device identity. Add London disabled once; fresh installations start both tuners disabled. Removing a tuner does not make it reappear on restart.
- Tighten country parsing around channel brands such as 5USA and Al Jazeera. Reject uncertain cross-market matches and contradictory regional identifiers.

**Distribution:** GitHub only. Docker Hub and existing 1.0 installations are unchanged. Build this source against separate disposable appdata. Returning from schema 9 to 1.0 requires a manual pre-upgrade backup. No backup is created automatically.

**Still to verify:** actual Plex registration with independent US/UK guides, overlapping-number recordings, and long-duration multi-market client playback. Controlled routing, sharing, migration, and media tests do not establish those behaviours. See [London metadata review](UK-LONDON.md), [port setup](MULTI-TUNER.md), and [remaining release gates](V1.1-PLAN.md).

---

# v1.1.0-alpha.1 — unreleased development foundation

- Include all v1.0.4 channel-matching, preset, and delayed-audio startup fixes. Preserve the v1.1.0-alpha.1 identity and release line.
- Add a published-v1.0.4 upgrade and backup/restore regression check, including edited and disabled custom channels. Define **USA - New York City** as the only initial, optional tuner preset; additional locations follow later.
- Start the v1.1 development line, with multiple independently configurable Plex tuners and same-minor stable-patch downgrades as the release goals.
- Define the compatibility boundary: preserve `/data` on minor upgrades; restore a pre-upgrade backup to return from 1.1 to 1.0. The new downgrade guarantee starts at stable 1.1.0.
- Add branch/version validation, opt-in prerelease publishing, stable minor Docker tags, and explicit latest promotion. Maintenance releases cannot replace a newer stable version as latest.

Multi-tuner runtime support, the new database migration, and the stable-patch downgrade harness are not implemented in this foundation. No new schema is applied yet. Development/prerelease builds do not carry the stable downgrade guarantee. See [the implementation plan](V1.1-PLAN.md).

---

# v1.0.4

- Review all 150 US channel definitions and expand provider aliases for 27 channels, including numbered New York affiliates, Investigation Discovery, ESPN, American Heroes, and legacy premium-network names. Keep existing guide numbers and station requirements.
- Reject conflicting regional and service metadata more consistently: compact guide IDs now respect exclusions such as `-pacific` and `-latin america`, and dotted country suffixes distinguish feeds such as `.in` from `.us`. A conflicting affiliate ID cannot override the required station in the name.
- Recognise additional unrelated guide services and reject catalogue section headings. Ambiguous feeds stay unassigned; missing sources are preferable to the wrong programme.
- Handle provider `VIP` quality decoration and bracketed `[BK]` backup markers without relaxing complete-name matching or the UHD setting.
- Allow more input probing time and bytes for valid MPEG-TS feeds whose AAC audio arrives late, fixing a startup failure seen with NBC. Video is still copied; startup deadlines remain bounded.

Schema 8, account history, channel IDs, and tuner identity are retained. Saved streams are rematched once; contradictory memberships are removed without failure strikes. Existing channel definitions are not overwritten. The improved preset is used for fresh installs or an explicit reset. Backups remain manual. Metadata checks cannot prove programme content or uninterrupted playback across every provider and Plex client.

---

# v1.0.3

- Build with Go 1.27.4, including the HTTP server security fix for GO-2026-6859.
- Reject conflicting recognised stream names and guide IDs during import and rematching, even when the guide ID has never been learned. Ambiguous identities stay unassigned; manual assignments cannot bypass exclusions or station constraints.
- Add an optional **Required station ID** to channel editing, lineup export/import, and manual backups. Primary and hot-backup feeds must identify that station. Changing the rule removes incompatible roster memberships without adding failure strikes.
- Fresh installs include **150 editable US channels**, adding seven broadcast channels with New York station requirements. Existing channel definitions are preserved; missing channels can be added individually, or the US preset can be reset explicitly.
- Correct country-tag parsing for `The CW`, `(The CW)`, and bracketed station labels. Discovery and saved assignments share the same ambiguity checks.

Schema 8, existing channel IDs, accounts, and tuner identity are retained. Saved feed assignments are re-evaluated once under the corrected matching rules. Recognising station metadata cannot prove programme content or detect provider holding screens; check the picture and guide before scheduling recordings. Controlled tests do not establish uninterrupted playback across every provider and Plex client.

---

# v1.0.2

- Full accounts release their roster places and return to the random input queue without gaining or resetting strikes. Their accounts and catalogue remain available for later auditions. Antennarr's own live feeds are excluded from external occupancy. The old option to count full connections as failures has been removed, including when loading an older saved configuration.
- Cached UHD rosters cannot restore streams evicted for account capacity. A new successful media audition is required.
- New roster check passes prioritise the oldest verification, with random ties. Input accounts and retry queue positions remain random; checks still run in continuous passes and yield to playback.
- Browser API requests have deadlines, allowing status refreshes to recover from a hanging request. Read requests time out after 15 seconds; mutations allow three minutes and are never retried automatically.
- Docker logs identify unexpected pipeline termination and slow-viewer disconnections without revealing source credentials. Media probes distinguish early endings, process failures, invalid transport, missing timestamp progression, and stalled samples.
- Backup creation releases the administration lock after capturing its input files, before ZIP compression. Snapshot failures and completed staging clean up temporary files. Backups remain manual.

Schema 8 is unchanged. Existing channels, accounts, login, and tuner identity are preserved. Full accounts already saved in rosters are evaluated on their next access check, not removed based solely on old metadata. Controlled tests cover recovery and sharing; they do not establish uninterrupted playback across every provider and Plex client.

---

# v1.0.1

- Dashboard statistics refresh in the background, keeping live activity responsive. Loading counts are explicit, saved counts remain visible during failures, and read snapshots no longer reserve SQLite's writer lock.
- Automatic discovery stops building extra reserves for full rosters; one matching candidate per queued account remains. Idle cleanup bounds saved alternatives to three roster targets (minimum 60 per channel and quality class), retaining provider diversity, current rosters, explicit assignments, and reserved sources. One matching candidate per queued account is retained for future recruitment.
- Bulk reserve trimming produces one summary event instead of flooding removal history. SQLite temporary sorting uses RAM to avoid exhausting small container temporary filesystems. Database failure codes are logged without credential-bearing error text.
- Full backups support up to 1 GiB compressed / 2 GiB expanded. Restore uploads stream to appdata staging instead of filling RAM-backed temporary storage. Backup failures are reported in Docker logs.
- Update modernc.org/sqlite from 1.61.0 to 1.61.1.

Schema 8 is retained. Existing accounts, channels, settings, and tuner identity are preserved. Excess unrostered automatic candidates may be removed during idle cleanup and rediscovered later; rostered/manual/reserved sources are protected. SQLite reuses freed pages, so an existing database file may remain large until separately compacted. Backups remain manual. Reverse proxies must allow the chosen restore upload size.

---

# v1.0.0

- Restore extraction uses a filesystem-rooted staging handle as well as ZIP-name validation. Provider connection counts are bounded before integer conversion so oversized occupancy remains full instead of wrapping negative.

- Verified roster entries survive unused startup-race cancellation and temporary account capacity limits. Actual media/account failures and explicit channel edits retain their removal policies.
- Optional playing-channel replenishment fills active-channel vacancies while routine checks and idle-channel recruitment remain paused. Connection budgets and provider pacing still apply.
- Status distinguishes queued reserves from runnable work when rosters are full, and shows provider retry windows instead of a false stalled-checker warning.
- Status eligibility starts from vacancies and pending work, avoiding repeated whole-catalogue scans. A failed summary refresh retains live activity and shows a warning instead of blanking the page.
- Channel lineup JSON export/import includes names, numbers, country, aliases/exclusions, enabled state, and per-channel policies. Import atomically replaces channels and rebuilds rosters, retaining accounts, settings, and tuner identity.
- Admin offers immediate, persistent None / Normal (warnings and errors) / Debug logging. Debug records safe capacity, source lifecycle, failure type, and media-check diagnostics.
- Catalogue size/response bounds defer discovery without counting an account failure. Retained false failure streaks from Beta 4 catalogue limits are repaired once. Full accounts remain in the random input queue without failure strikes by default; our own live connections are excluded from external occupancy.
- Compact count formatting supports K/M/B/T units while APIs, IDs, settings, and pagination retain exact values.
- Quality-mode roster restoration preserves verified surplus above a subsequently lowered target.

The v1 data format remains schema 8. Existing data and channel identities are retained. Backups remain manual. Pre-v1/schema-1–7 installations must first upgrade through Beta 2.

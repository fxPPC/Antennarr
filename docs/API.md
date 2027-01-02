# HTTP API

On a fresh install, the first port in `ANTENNARR_PORT_RANGE` serves administration (39192 by default). The next six serve private tuner discovery and playback (39193–39198). Each tuner has its own identity. Upgrades keep existing listeners and the primary address. [Ports and upgrades](MULTI-TUNER.md#web-and-tuner-ports)

Admin requests use HTTP Basic authentication. Changes also require `X-Antennarr-Request: 1`. The health check and branding image are public. Requests have size limits, and errors omit credentials.

## Tuner

| Method / path | Purpose |
|---|---|
| GET `/discover.json` | Tuner identity, lineup URL, and configured viewer limit |
| GET `/device.xml` | UPnP device description with tuner name, model, serial number, and base URL |
| GET `/lineup.json`, `/lineup_status.json` | Enabled channels, stable stream URLs, and scan state |
| POST `/lineup.post` | Plex-compatible scan acknowledgement |
| GET `/auto/v{number}` | MPEG-TS session; viewers of a channel share its upstream pair |
| GET `/playlist.m3u`, `/guide.xml` | Jellyfin M3U playlist and XMLTV guide for the selected tuner |
| GET `/logos/{revision}.png` | Cached channel image for the private tuner's enabled lineup (since 1.4) |
| GET `/stream/{id}` | MPEG-TS session for a persistent Jellyfin channel ID |
| GET `/healthz` | Process liveness |

A disabled tuner or a request that cannot obtain a viewer slot returns 503. An unused listener or unknown channel returns 404. Every device advertises the same shared viewer limit. Playback returns 502/504 on startup failure and 200 once media arrives. HEAD requests consume no viewer slot. Check the player to confirm decoding after a source change.

### Tuner connections and diagnostics

Each admitted playback GET uses a separate viewer slot. Cancelling a request frees just that viewer’s slot, even if a write is still pending. A quick reconnect can reuse the channel during its grace period. Before sending cached video to a new viewer, the tuner waits for another complete frame. If it is still waiting for media after 30 seconds, it returns 504. Existing viewers can stay connected through a longer recovery.

When all viewer slots are occupied, one request across all tuners can wait up to 250 ms for capacity on an already active channel. The channel ID must match, even when two tuners use the same channel number. The waiting request consumes no slot or upstream connection. Antennarr checks capacity, cancellation, and channel identity again before joining. It never displaces a viewer or restarts a stopped channel for a waiting request. Other requests that find the tuner full return 503 immediately.

The tuner allows five seconds for a write and flush. On a large frame or replay, each completed 256 KiB write renews that deadline, up to ten seconds in total. The deadline clears between frames.

A live connection keeps the same video codec across feed changes. If the controller ends the response with `video_codec_change`, tune the same URL again to start a new decoder. An HTTP 200 describes the start of the stream. It cannot report failures after the first bytes have been sent.

Use `channel_id` and `viewer_id` to match the server’s `tuner viewer started` and `tuner viewer ended` log entries. The viewer ID identifies one connection within a server run. Multiple players behind a media server may share that connection.

- `route` distinguishes `hdhr` and `m3u`. The `join` field records a new pipeline (`fresh`), another connection to an active channel (`shared`), reuse during the grace period (`reconnect`), or a tune waiting for a previous controller to finish (`retune`).
- `first_byte_ms` measures time to the first successful flush. The end entry includes `duration_ms`, `bytes_flushed`, and the longest interval between successful flushes (`max_flush_gap_ms`).
- `last_flush_age_ms` measures the time from the last successful flush to disconnect. It can reveal a stall at the end of a session even when earlier flushes were close together. Both `first_byte_ms` and `last_flush_age_ms` are `-1` if no flush succeeded. Only the player can confirm playback.
- `reason` distinguishes a cancelled request, a stopped channel, a full viewer queue, a startup timeout, and write or flush failures and timeouts. If the controller and HTTP writer report different causes, `stream_reason` records the controller’s cause. A `viewer_buffer_full` warning includes the queue size in bytes and chunks.

### Checking delivery during playback

On the authenticated administration listener, read `outgoing_streams[]` in `GET /api/status` or `playback.outgoing_streams[]` in `GET /api/monitor`. A channel shows `reconnect_pending: true` while a request waits for capacity. Its `connections[]` lists only active viewers.

- `viewer_id`, `join`, and `admission_wait_ms` also appear in the viewer logs. The wait measures time spent waiting for an overlapping slot, separate from startup. Rejection logs give the reason and total admission time in `admission_ms`.
- `duration_ms`, `first_byte_ms`, `bytes_flushed`, `max_flush_gap_ms`, and `last_flush_age_ms` update during playback. A successful flush confirms what the server sent. It cannot confirm what the player displayed.
- `queued_bytes` and `queued_chunks` measure data waiting behind the HTTP writer. `peak_queued_bytes` and `peak_queued_chunks` also appear in the end log. Look for rising queue sizes and an ageing last flush on one connection while other viewers keep receiving the same channel.

The authenticated `GET /api/monitor` response also includes `recent_viewers`, the 32 most recent connection endings and tune admission refusals across all tuners, newest first. This list stays in memory, works with informational logging disabled, and clears on restart. It excludes client addresses, request headers, and source URLs.

Each event has a UTC `at` timestamp, `channel_id`, `route`, and `reason`. For `kind: ended`, match the `viewer_id` to the logs and compare the final flush timings, queue peaks, and optional `stream_reason`. For `kind: rejected`, the viewer ID is zero, `admission_wait_ms` measures the admission attempt, and `first_byte_ms` and `last_flush_age_ms` are `-1`. A refusal during an administration operation reports `admission_paused`. A cancelled request can be a normal player stop.

Compare those connections with the channel in `GET /api/monitor` → `live`. Its `last_output_age_ms` measures time since the shared output last produced media, or `-1` before its first output. If this age grows along with every viewer’s last flush age, check `recovery` and `last_issue`.

After an established channel loses its last working source, the controller reports recovery on its next tick. A ready backup can take over directly. Otherwise the controller checks for a replacement, tries again after 500 ms if the search was empty, and doubles the interval up to 10 seconds while searches remain empty. Provider limits and the compatible video deadline still apply.

- `source_retry_ms` gives the delay until the next scheduled source check during recovery, or zero if none is scheduled. `retry_seconds` applies separately to restarting the output process.
- `last_handoff.source_checks` counts catalogue searches for the last completed switch. A ready backup needs zero searches. `last_handoff.last_output_age_ms` preserves the age at the time of the failure.

## Administration

| Method / path | Purpose |
|---|---|
| GET `/`, `/admin` | Web interface |
| GET `/api/status` | Viewer and channel-controller counts, [active connections and delivery](#checking-delivery-during-playback) |
| GET `/api/timeline` | Paginated playback, source checks, capacity, retirements and imports. Optional `profile` (a tuner ID or `shared`), `type`, `hours` (1–720), `q`, and `offset`. |
| GET, POST, DELETE `/api/channel-logo?profile_id=…&id=…` | Read, replace, or remove a saved channel’s custom logo. [Channel logos](#channel-logos) |
| GET `/api/outgoing/{id}/thumbnail` | Cached JPEG from the live outgoing channel, 204 while pending and 404 when inactive. Use `playback.outgoing_streams[].thumbnail_revision` from monitor as the image revision. |
| GET `/api/monitor` | Playback, primary/backup feeds, work, coverage, queue stages, and saved check-pass progress |
| GET `/api/connection` | Active client addresses |
| GET, POST `/api/network` | Read active and saved addresses, or stage a partial update with `tuner_url` and `port_range`. An empty URL restores the deployment default. Changes take effect on restart. Deployment-managed ports are read-only. |
| GET `/api/system` | Host, resource, and background/streaming load information |
| GET, POST `/api/login` | Current username/change login; current password required |
| GET, POST `/api/setup` | Read first-run progress and whether an enabled tuner and source account exist. Save wizard progress with `state` (`active`, `dismissed`, or `complete`). |
| GET, POST `/api/settings` | Settings; immediate changes and restart requirements are reported by the save response |
| GET, POST `/api/removal-policy` | `{account_failures,stream_failures,account_capacity}`, 0–100; zero disables retirement under that rule. POST preserves omitted values. New installs use 2 account failures, 2 stream failures, and 5 full checks. |
| POST `/api/removal-policy/preview` | Accepts proposed thresholds and returns counts under the same three keys. Counts cover newly enabled or lowered rules. Saving applies the change on the next eligible observation for each rule. |
| POST `/api/import` | `{text,authorised:true}` accepts list URLs, optionally Base64 encoded, and returns an asynchronous job ID |
| GET `/api/input/import` | Latest import state and result. Optionally filter by `origin=manual` or `origin=autofeed`. |
| GET `/api/input/import/{id}` | Status and redacted result of one submission |
| GET `/api/input/import/history?offset=0` | Redacted submissions, newest first, with `items,total,offset,limit,has_next` |
| GET `/api/input/accounts?q=...&offset=0&status=full` | Paginated, redacted accounts; search provider/status or account/stream IDs. Optional status values are `full`, `ready`, `suspect`, `queued`, `inactive`, `retired`, `manually_blocked`, and `needs_playlist`. |
| GET `/api/input/accounts/{id}?offset=0` | Redacted `{account,checks,streams}`. The account has `consecutive_failures` and `capacity_strikes`, checks are bounded recent outcomes, and streams are paginated with their own consecutive failure counts. |
| GET `/api/output/search?q=...` | Redacted stream metadata and matching channel IDs; at most 100 stream detail rows, with `truncated` when more match |
| POST `/api/input/clear` | Confirmed removal of unassigned input accounts; active/rostered accounts protected |
| GET `/api/profiles`, `/api/presets` | Saved tuners with addresses and channel counts; available portable presets |
| POST `/api/profiles` | Add `{preset_id}` as a disabled tuner with a new identity |
| POST `/api/profiles/{id}` | Partial name, enabled-state, country, market, timezone, or guide-location update |
| DELETE `/api/profiles/{id}` | Confirmed removal; requires idle playback |
| GET, POST `/api/channels` | List/save channels, permanent IDs, numbers, names, region, optional required station ID, enabled state, and aliases |
| DELETE `/api/channels/{id}` | Remove a channel |
| POST `/api/channels/bulk` | Confirmed clear or reset-to-own-preset, scoped by `profile_id` |
| GET `/api/channels/{id}/excluded` | Excluded stream mappings |
| POST `/api/mappings` | `{channel_id,stream_id,enabled}`; explicit channel inclusion/exclusion |
| GET `/api/roster` | Enabled-tuner coverage; `?profile_id=...` includes that tuner’s saved disabled data; `?queue=1` adds global input totals |
| GET `/api/roster/{id}` | Verified stream memberships |
| POST `/api/roster/{id}/policy` | Channel overrides: `{target,preference,race}`; zero/empty inherits output settings |
| GET `/api/events` | Bounded recent events |
| POST `/api/outgoing/{id}/stop` | Stop a channel's outgoing viewers |
| POST `/api/backup` | Manual full application ZIP; returns download address |
| GET `/api/backups/{name}` | Download a manually created backup |
| POST `/api/restore` | Upload/validate/restore a full backup; requires idle playback |
| POST `/api/reset` | Confirmed application reset; requires idle playback |

### Roster verification and playback totals

Each entry in `GET /api/monitor` → `live` includes `video_replays` (observed runs of repeated primary video), `damaged_windows` (decoder samples with picture damage), and `looping` (whether the current primary is in a confirmed loop). Counts cover the active channel session, including feed changes. A single observation need not cause a switch. The log classifications `video_loop` and `video_invalid` distinguish these failures from stalls.

`GET /api/monitor` reports roster freshness in `database.coverage`. Counts cover enabled channels on enabled tuners. A stream shared by two channels occupies two roster places.

- `oldest_verification_age_seconds` and `newest_verification_age_seconds` measure the time since the last successful verification of each place, relative to `database.collected`. Both are `null` when no usable timestamps exist. An age of zero means the verification and snapshot were in the same second.
- `overdue` counts places last verified at least `overdue_after_seconds` ago (86,400 seconds, or 24 hours). This is a freshness indicator. The checker still runs continuous passes and keeps older entries eligible for playback.
- `unknown_verification` counts places with missing, non-positive, or future timestamps. These still occupy roster places but are excluded from the ages and overdue count. Wait for `database.collected` to be non-zero before using the cached figures. Check `database_error` for delayed updates.

The same endpoint samples `playback_totals` on every request. Counts cover all tuners since the server started (`since`, Unix seconds). They reset on restart. Pruning a source, clearing the queue, or expiring detailed events leaves the totals intact. The counters store no identifiers or provider data.

| Field | What it counts |
| --- | --- |
| `starts` | Channel pipelines that started playback. Additional viewers sharing a pipeline do not add starts. |
| `failovers` | Source switches, including promotions of live backups and switches to replacement feeds. |
| `source_failures` | All failed playback sources. `primary_failures`, `standby_failures`, and `candidate_failures` distinguish the on-air feed, its live backup, and attempts to find a primary or backup. |
| `source_releases` | Sources released without a failure, including unused startup candidates. |
| `output_recoveries` | Output recovery events, including retries. |

These are engine events. A failed candidate can leave playback uninterrupted. Activity and `/api/events` show bounded details and can have fewer entries because the engine counts events before queueing history writes.

[Overview](images/monitor-overview.png) shows playback totals under **Account activity** after the first start or source failure. Open **Background work → Queue and check progress** for verification age and the number of places at least 24 hours old.

### Upstream transfers

`GET /api/monitor` includes `upstream_transfers`, which reports the application bytes read from guarded external HTTP response bodies since the server start time in `since`. The same figures appear under **Sources → Accounts → Upstream data received**. `body_bytes` contains fixed buckets for `guide`, `catalogue_access` (including imports and subscription renewal), `media_probe`, `live_candidate`, `live_primary`, `live_standby`, and `other`. `total_body_bytes` is their sum. Open live responses follow the feed's role at each read, including across promotions. HLS manifests, keys, and segments count at their external response, before the local gateway forwards them. Bytes read while a source is relinquishing its role count as `other`.

`transport_decoded_bytes` is the subset measured **after** the HTTP client transparently decompressed a response. A compressed file delivered as identity-encoded content counts at its compressed size. HTTP headers, TLS and network overhead, unread bodies, and loopback exchanges are outside these measurements. Totals reset when the server restarts. The public tuner and XMLTV interfaces do not expose them.

The same endpoint reports `guide_bandwidth` for the rolling hour. Its `used_bytes` includes downloads in progress. The display shows this alongside `limit_bytes`, `remaining_bytes`, and the amount reserved for individual lookups (`station_reserve_bytes`). The reserve is part of the limit. The `top_feeds` array lists up to five feeds by `received_bytes`, using the same opaque `feed_id` and `kind` as the guide transfer logs. An idle hour returns an empty array.

When XMLTV is off or no enabled tuner maintains guides, [Sources hides the guide figures](UI-1.3.md). The monitor still reports `guide_bandwidth` and `body_bytes.guide`, and `total_body_bytes` still includes earlier guide traffic.

### Operation payloads

Send JSON with `Content-Type: application/json`, Basic authentication, and `X-Antennarr-Request: 1`.

| Operation | JSON body | Playback requirement |
| --- | --- | --- |
| POST `/api/input/clear` | `{"confirmed":true}` | Active/rostered accounts are protected |
| POST `/api/channels/bulk` — clear | `{"confirmed":true,"default_us":false}` | Idle |
| POST `/api/channels/bulk` — US preset | `{"confirmed":true,"default_us":true}` | Idle |
| POST `/api/reset` | `{"confirmed":true}` | Idle; restarts the application |
| POST `/api/lineup` | `{"confirmed":true,"lineup":{"version":1,"channels":[...]}}` | Idle; replaces channels and rebuilds rosters |

`GET /api/channels` lists channels across saved tuners. Use `?profile_id=...` to select one. Include `profile_id` in writes for that tuner. Omitting it targets the primary tuner. Lineup import, export, and bulk operations also take `?profile_id=...`. Use `{"confirmed":true,"reset_preset":true}` to restore the selected tuner’s preset.

Channel IDs are global. Numbers are unique within a tuner. Disabling a tuner keeps its channels and rosters, stops background work, and refuses new tunes. Existing viewers can finish.

Portable lineups allow 1,000 channels and 2 MiB per JSON file. Export `GET /api/lineup` for the full format. Each channel has `id`, `number`, `name`, `region`, `enabled`, `aliases`, `policy` (`target`, `preference`, `race`), and optional `station`. IDs and numbers must be unique in the lineup. Empty or zero policy values inherit output settings. A station ID accepts up to 32 letters, digits, dots, or hyphens, ignoring case. An empty value removes the requirement. Editing keeps the channel ID and rechecks affected assignments.

POST `/api/restore` takes **multipart/form-data** with the ZIP in a file field named `backup`. Use the request header and Basic authentication. No JSON or `confirmed` field is required. Playback must be idle. A backup can contain up to 10,000 application files and is limited to 1 GiB compressed and 2 GiB unpacked. Success returns `restoring`, `restart_required`, and the saved `tuner_url` before restarting.

POST `/api/backup` needs authentication and the request header, with no JSON body. It returns `backup` (archive name) and `download` (authenticated relative URL). The archive excludes earlier backups and Docker configuration.

Conflicting operations or active playback when idle is required return 409. A confirmation field still requires authentication. Backups are manual and contain credentials. Restoring the same tuner ID, channels, and reachable URL preserves Antennarr’s Plex registration details. Plex manages its own database.

### URL imports

Send list URLs in `text`, one per line. Each URL can be plain text or Base64. The dashboard and external tools use the same authenticated endpoint. Confirm that you are authorised to use the submitted sources by setting `authorised` to `true`.

An accepted submission returns HTTP 202 with `job_id`, `state`, and a `Location` header for its status URL. Poll that URL through `queued` and `running` until it reports `imported`, `failed`, or `interrupted`. A result includes `processed`, `accounts_added`, `accounts_existing`, `failed_items`, `pages`, `duplicates`, and `warnings`. An import can add accounts while reporting a failed page or record. The `origin` field indicates manual URL submission or a submission by the bundled Autofeed integration.

External tools can send an `Idempotency-Key` header of up to 200 printable ASCII characters without spaces. A retry with the same key and text returns the original job, with HTTP 200 once it has finished. The same key with different text returns HTTP 409. Use a fresh key for a deliberate resubmission. The queue holds up to eight pending jobs and returns HTTP 429 when full. A restart marks unfinished jobs as interrupted, keeping any accounts already saved. The history receipts exclude the submitted URLs and keys.

### Autofeed

Configure the module at **Sources → Autofeed settings**. It starts disabled. Enabling it requires a Redlisten API key, a subreddit, and confirmation that you are authorised to use the sources. The default refill threshold is 5,000 queued accounts, with at least 63 seconds between submissions and a 10-day post age limit. Redlisten's plan limits may make fewer days available. [Redlisten API documentation](https://redlisten.com/docs)

Autofeed checks the newest posts first. It accepts an external Reddit link post, a body containing just one HTTP(S) URL or its Base64 encoding, or a text post whose only content is a URL in the title. The shared importer receives one URL per job and performs its usual validation. Autofeed checks the global account queue again immediately before submitting each job. At or above the threshold, it waits and then checks again. One import can add enough accounts to exceed the threshold. When no new posts qualify, or Redlisten is temporarily unavailable, Autofeed waits 15 minutes before checking again. The wait doubles after each empty or unsuccessful check, up to six hours. A longer Redlisten retry interval takes precedence. The normal submission pace resumes when it finds a new candidate.

The authenticated `GET /api/autofeed` endpoint returns settings, whether a key is stored, the most recent queue count and import result, the next Redlisten check during backoff, and the recent module log. `POST /api/autofeed` saves the full settings object with the standard mutation header. Its fields are `enabled`, `authorised`, `subreddit`, `refill_threshold`, `pacing_seconds`, and `max_age_days`. Supply `api_key` to replace the key, omit it or leave it blank to keep the saved key, or set `clear_api_key` to remove it. Backups include the saved key. The module log is kept in memory, and import receipts remain in shared import history across restarts.

## Matching and checking

Aliases and exclusions ignore case. An alias starting with `-` and optional whitespace excludes a whole word or contiguous phrase, even when a name or learned TV ID matches. Region matters. Joined names like `ESPNUHD` count as UHD.

Saved check passes retain stream order and per-account validation. Pacing leaves work pending. A failed account releases its roster places and returns to the random queue. The configured failure threshold retires it. A successful usable-account check resets the streak. HTTP 429 and cancellation add no strikes. Deletion waits until reservations end. `check_pass.released` counts memberships removed for replacement separately from completed media checks.


## Search navigation

Use `account:42` or `stream:42` for one exact ID. `account #42` and `stream #42` also work. A plain number can match either ID or, in Output, a channel number. ASCII name search ignores case and treats `%` and `_` literally. Queries allow 120 bytes. Searches return redacted metadata without opening a source.

Filters stay in the URL, for example `#input?q=account%3A42`, `#input?q=provider&offset=50`, and `#output?q=stream%3A42`. A missing explicit ID shows as removed or unavailable. Output searches saved candidates outside rosters and can expand channels. The cap applies to stream details. All matching channel IDs are returned.

A valid but full account releases roster places and returns to the queue with its ordinary failure count intact. Consecutive checks confirming external occupancy can add one capacity strike at least six hours after the previous strike. A confirmed free slot resets the capacity streak. Unknown occupancy leaves the streak intact. Antennarr excludes its own connections when checking provider capacity. Imports can reintroduce capacity-retired accounts with zero account strikes. Saved configs may contain the retired `count_full_connections_as_failures` setting. Antennarr ignores it. Lowering a roster target preserves existing eligible members.

Imports validate endpoints before the first write and commit in small batches so playback can write health updates. A database error rolls back the current batch. Earlier batches stay committed, and a retry deduplicates their entries.

## v1.0.0 additions

- `GET /api/lineup`: download version-1 channel JSON; no accounts or rosters.
- `POST /api/lineup`: `{ "confirmed": true, "lineup": { "version": 1, "channels": [...] } }`; 2 MiB maximum, strict portable fields, idle playback required. Replacement is atomic; sources/settings/device identity remain.
- Settings: `replenish_while_playing` (boolean, default false); `logging_level` (`none`, `normal`, `debug`, default debug). Logging applies immediately and persists.
- Monitor `database_error` describes a delayed summary without hiding live state. Check-pass `deferred` counts capacity deferrals separately from released roster memberships.

## Matching and redundancy

In M3U and portal playlists use one quoted `tvg-country` code per entry, such as `tvg-country="NO"`. UK and GB both identify the United Kingdom. A country narrows the choice of station. A conflicting station identifier still prevents automatic assignment. Multiple, ambiguous, or malformed country declarations need review. Reimport older playlists to supply country fields discarded by previous versions.

The authenticated `GET /api/channels` response includes `catalogue_hosts`, the number of distinct provider hosts among eligible mappings. Several streams, accounts, or ports on the same host count once. `GET /api/roster` reports the number of verified hosts in each channel’s `providers`. Neither count guarantees independent upstreams or spare capacity.

## Channel logos

`GET /api/channels` includes `logo_revision` when an image is available and `logo_custom: true` for an uploaded image. Both are read-only. Use the channel’s `profile_id` and `id` with the authenticated `/api/channel-logo` endpoint.

| Method | Behaviour |
| --- | --- |
| GET or HEAD | Returns the current PNG or 404. Optional `v` must match the revision. Use it for browser caching. |
| POST | Send the image bytes directly with the usual write header. Accepts PNG, JPEG, or WebP up to 2 MiB, 8 million pixels, and 4,096 pixels per side. An invalid upload leaves the previous image intact. |
| DELETE | Removes the custom image. Any cached automatic image becomes visible again. |

Both writes return `{"ok":true}`. The private tuner advertises the same absolute PNG URL in M3U `tvg-logo` and XMLTV channel `<icon src="…"/>`. A new image changes the URL without changing `tvg-id` or the playback path. Channels without logos omit both fields. The tuner image path never fetches a remote resource. The administration-only and playback fallback listeners do not serve that path.

Each channel also reports `logo_source` (custom, guide, or stream) when a logo is visible. `logo_shared` counts enabled channels on the same tuner with the same automatic image, including this channel. It is omitted for a single use and for manual uploads.

The read-only `artwork` object describes the last background pass. Its `state` can be `pending`, `missing`, `queued`, `retry`, `ready`, or `disabled`. Optional fields give the number of `choices`, a short `issue` code, and `retry_at` as the earliest retry time in Unix seconds. A queued alternative can follow a failed link. A working image can remain cached during a failed refresh. Scans yield to live viewing, so the actual attempt may be later. Reading these fields never contacts providers.

Automatic discovery uses channel icons from matched XMLTV stations, M3U `tvg-logo` or `logo` attributes, and Xtream `stream_icon` fields. The worker accepts absolute public HTTP(S) URLs without embedded login details and follows redirects only on the same host. It shares catalogue pacing and provider capacity, checks for work once a minute, and attempts one URL per host per pass. It refreshes unchanged artwork after seven days and backs off failed URLs for six hours while running. During that time it can try another mapped stream. An HTTP 429 with a valid `Retry-After` pauses image requests to that host without blocking catalogue discovery. A waiting viewer takes priority even before an upstream stream connects. [Setup and troubleshooting](MULTI-TUNER.md#channel-logos)

## 1.2 guide and portal endpoints

`POST /api/settings` accepts `xmltv_disabled` (default false). Setting it to true cancels guide downloads, blocks refreshes, and makes every tuner return HTTP 404 for `/guide.xml`. Playlists remain available. `GET /api/profiles` exposes this global flag alongside each tuner's independent `guides_disabled` preference.

Each private tuner serves `GET /playlist.m3u` and `GET /guide.xml`. Absolute `/stream/{id}` links use persistent broadcast IDs. Jellyfin and HDHomeRun viewers of the same channel share a controller and capacity limits.

Read listings with `GET /api/guide?profile_id=…`, `GET /api/guide/channel?profile_id=…&id=…`, or `GET /api/guide/stations?profile_id=…&q=…`. Use `POST /api/guide/feed` for an XMLTV URL, `POST /api/guide/pin` to set or clear a station, and `POST /api/guide/refresh` to queue a refresh. Admin authentication and the usual request header apply.

**Finding a station.** Antennarr reads XMLTV advertised by an imported M3U playlist. It matches rostered Xtream and portal stations by guide ID or name. A recent successful decode on another checked subscription can identify a station. Provider-local IDs stay with that provider. A named, country-qualified ID can cross providers when two independently checked providers agree. A unique station in the tuner’s account feed can supply listings when identity and market match.

National station IDs must confirm the country, and all display names must identify the same service after quality and country tags are removed. A new US callsign match requires the country-qualified ID and all station labels to agree on the affiliate.

If an Xtream stream lacks coverage, Antennarr uses the subscription’s stream ID to request short or extended schedules. Live tuning has priority, and provider pacing and connection limits apply. Account XMLTV scans can read 256 MiB and retain up to 64 MiB for relevant stations. External XMLTV feeds have a 64 MiB limit.

**Guide windows.** Xtream XMLTV requests ask for eight days ahead and one day back to catch broadcasts crossing midnight. If the panel rejects the window or returns an unreadable or oversized feed, Antennarr retries the standard request under the same access, rate, and parser limits. Each panel determines what it supplies.

Short or full station schedules target the next three days plus 12 hours. Current and next-day gaps come first. After 36 continuous hours are covered, a station is checked for more depth at most once every six hours. A pending full-schedule request may finish sooner. The last subscription to supply listings is tried first, then eligible alternatives. Each refresh allows up to 48 station requests.

**Diagnostics.** The channel response returns `checked` (last check), `last_success` (last fresh listings), and `reason` for a missing source, failed or deferred request, or empty schedule. The inspector retains up to eight source diagnostics, including oversized XMLTV responses. Search covers IDs, names, and previously matched account stations on the selected tuner.

**Guide refreshes.** Automatic passes try bulk feeds for channels missing a current listing first, then feeds for channels with a gap in the next 24 hours. Within each priority, the least recently read feed goes first. A cache hit or a budget deferral leaves its place in the queue unchanged. Both groups reuse parsed listings for up to two hours. Feeds serving only channels with more than 24 hours of continuous listings can reuse them for six hours. Antennarr checks the current subscription and reapplies station and channel rules. A changed feed address or a newly selected station can trigger an earlier download. Failed bulk feeds wait 15 minutes between attempts. Busy feeds retry after a minute if their estimated download fits.

Each running instance allows 500 MB (500,000,000 bytes) of guide response bodies per rolling hour. Bulk XMLTV reads stop when the remaining allowance reaches 20 MB, leaving room for individual station lookups. While bulk reads are capped, channels with gaps in the next 24 hours become eligible for a station retry after three minutes instead of 15. Automatic retries, fallback requests, and **Refresh listings** share the allowance. Manual refresh bypasses cached results. Charges expire one hour after the minute in which the lookup finished.

Antennarr allows 5% for growth on top of the last measured bulk response size. A feed with no size history needs at least 32 MiB of available bulk capacity for a first attempt. If the server advertises a larger response than will fit, Antennarr closes it before reading the body. An unexpectedly large transfer that reaches the limit still counts towards the allowance and its partial listings are discarded.

During a partial bulk refresh, a timing correction can overlap the next programme without providing a replacement. In that case, Antennarr keeps the affected listings as cached and flags the conflict. Other corrections, new listings, and pinned stations still apply.

Smaller feeds and station lookups can continue. When the only work left is waiting for capacity, Antennarr schedules the next pass for the first minute with enough space for a deferred feed. A station lookup can bring that pass forward. Restarting clears the rolling totals, size estimates, rotation order, and parsed feed cache. Saved schedules remain available.

At debug level, `guide transfer` records give the response bytes consumed (`received_bytes`), an opaque `feed_id`, the lookup `kind` (`bulk` or `station`), `success`, and `limited`. Group these records by feed ID and kind. A bulk ID represents the account and URL, and a station ID groups individual lookups by account. Fallback bytes are included in the same lookup. The `guide refresh` totals already include these bytes. Response-body counts can differ from network usage due to compression and protocol overhead.

A gap can draw on up to three mapped alternatives per channel. Each must have decoded within seven days and use an active subscription checked within seven days on an account already serving an enabled roster. Renewal notices and missing-guide messages are filtered from fresh and cached schedules. Only source-reported programmes are published.

Queued requests recheck the subscription, credentials, and capacity before contacting the provider. If the account changed during playback or a pacing delay, the old request is discarded and a fresh check queued.

Title comparison and cached output strip trailing `ᴺᵉʷ` and `ᴸᶦᵛᵉ` airing labels.

`POST /api/input/portal` configures a subscriber portal source. `POST /api/input/portal/refresh` refreshes a configured account by its numeric account ID.

### Import MAC-based accounts

In **Sources → Import list** or setup, paste a list URL in plain text or Base64. One list can mix stream URLs, Xtream accounts, and MAC-based records. You can also paste an operator-issued HTTPS `get.php` or `.m3u` URL with a `mac` query parameter, including as a Base64-encoded URL.

Example of a record in a list. Substitute the values from your operator.

```text
Portal: https://operator.example/portal/c/
MAC: 02:00:00:00:00:42
Playlist URL: https://operator.example/subscriptions/example.m3u
Guide URL: https://operator.example/guides/example.xml
```

Other forms include JSON with `portal_url`, `mac`, `playlist_url`, and `guide_url`, or a text row such as `portal URL | MAC | playlist URL`. For subscriber-scoped Ministra REST, supply the HTTPS portal URL, registered MAC, `username`, and `password`. A subscriber playlist URL that grants access needs no extra password. The XMLTV URL is optional. The account can use the guide advertised in its playlist.

A portal URL and MAC alone create an account marked **Needs subscriber playlist**. Import it again with the device’s subscriber playlist or REST credentials to load channels. Reimporting only its MAC preserves a working setup. MAC-only records never attempt a device login. Channel URLs stay with the device account and its connection limit.

In 1.2, guide summaries include `coverage_seconds` from the current time to the first gap, `first_gap` as a Unix timestamp, and `busy_source` when a station refill was deferred because its source was busy. Per-source feed errors are listed separately in `source_issues`. Playback status reports `first_output_ms`, `measured_switches`, and `switch_gap_ms` at the server's shared media output. Client buffering can change the interruption a viewer experiences.

Playback status includes `last_handoff` after the first measured switch. The `channel output after switch` log carries the same fields under `phases`.

| Field | Measurement in milliseconds |
| --- | --- |
| `last_packet_age_ms`, `last_video_age_ms`, `last_audio_age_ms` | Time since the departing source last delivered transport bytes or changed its video or audio timestamp, measured when the controller decided to replace it. |
| `last_output_age_ms` | Time since the last write to the shared output when the controller made that decision. |
| `decision_to_promote_ms` | Time from that decision until the controller selected the replacement. |
| `promote_to_submit_ms` | Time from selection until the accepted submission of the replacement's first video data began. This can include the wait for a decodable picture. |
| `submit_to_next_write_ms` | Time from the start of that submission to the next write from the same output process. A reused process can still have earlier bytes buffered. |
| `output_gap_ms` | Interval between that write and the preceding write to the shared output. |

`trigger` distinguishes selection of an available replacement (`replacement_selected`) from release of the former primary while waiting for a replacement (`primary_unavailable`). The separate source failure or policy event records why the former primary left. An age of `-1` means the corresponding input had not been observed. Superseded selections and rejected submissions do not increment `measured_switches`.

Stable 1.2 uses schema 11. Back up before upgrading and restore the earlier version’s backup when returning to an older schema. [Upgrade and rollback](INSTALL.md#upgrade)

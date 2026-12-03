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
| GET `/healthz` | Process liveness |

A disabled tuner or a full viewer limit returns 503. An unused listener or unknown channel returns 404. Every device advertises the same shared viewer limit. Playback returns 502/504 on startup failure and 200 once media arrives. HEAD requests consume no viewer slot. Check the player to confirm decoding after a source change.

## Administration

| Method / path | Purpose |
|---|---|
| GET `/`, `/admin` | Web interface |
| GET `/api/status` | Viewer and channel-controller counts |
| GET `/api/monitor` | Playback, primary/backup feeds, work, coverage, queue stages, and saved check-pass progress |
| GET `/api/connection` | Addresses Plex can use |
| GET `/api/system` | Host, resource, and background/streaming load information |
| GET, POST `/api/login` | Current username/change login; current password required |
| GET, POST `/api/setup` | Read first-run progress and whether an enabled tuner and source account exist. Save wizard progress with `state` (`active`, `dismissed`, or `complete`). |
| GET, POST `/api/settings` | Settings; immediate changes and restart requirements are reported by the save response |
| GET, POST `/api/removal-policy` | `{account_failures,stream_failures}`, 0–100; zero disables that automatic retirement threshold |
| POST `/api/import` | `{text,authorised:true}`; list URLs, optionally Base64 encoded; starts asynchronous import |
| GET `/api/input/import` | Latest import state and result |
| GET `/api/input/accounts?q=...&offset=0` | Paginated, redacted accounts; search provider/status or account/stream IDs; `{items,total,offset,limit,has_next}` |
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

POST `/api/restore` takes **multipart/form-data** with the ZIP in a file field named `backup`. Use the request header and Basic authentication. No JSON or `confirmed` field is required. Playback must be idle. Limits are 1 GiB compressed and 2 GiB unpacked. Success returns `restoring`, `restart_required`, and the saved `tuner_url` before restarting.

POST `/api/backup` needs authentication and the request header, with no JSON body. It returns `backup` (archive name) and `download` (authenticated relative URL). The archive excludes earlier backups and Docker configuration.

Conflicting operations or active playback when idle is required return 409. A confirmation field still requires authentication. Backups are manual and contain credentials. Restoring the same tuner ID, channels, and reachable URL preserves Antennarr’s Plex registration details. Plex manages its own database.

## Matching and checking

Aliases and exclusions ignore case. An alias starting with `-` and optional whitespace excludes a whole word or contiguous phrase, even when a name or learned TV ID matches. Region matters. Joined names like `ESPNUHD` count as UHD.

Saved check passes retain stream order and per-account validation. Pacing leaves work pending. A failed account releases its roster places and returns to the random queue. The configured failure threshold retires it. A successful usable-account check resets the streak. HTTP 429 and cancellation add no strikes. Deletion waits until reservations end. `check_pass.released` counts memberships removed for replacement separately from completed media checks.


## Search navigation

Use `account:42` or `stream:42` for one exact ID. `account #42` and `stream #42` also work. A plain number can match either ID or, in Output, a channel number. ASCII name search ignores case and treats `%` and `_` literally. Queries allow 120 bytes. Searches return redacted metadata without opening a source.

Filters stay in the URL, for example `#input?q=account%3A42`, `#input?q=provider&offset=50`, and `#output?q=stream%3A42`. A missing explicit ID shows as removed or unavailable. Output searches saved candidates outside rosters and can expand channels. The cap applies to stream details. All matching channel IDs are returned.

A valid but full account releases roster places and returns to the queue with its failure count intact. Saved configs may contain the retired `count_full_connections_as_failures` setting. Antennarr ignores it and excludes its own live connections from external occupancy. Lowering a roster target preserves existing eligible members.

Imports validate endpoints before the first write and commit in small batches so playback can write health updates. A database error rolls back the current batch. Earlier batches stay committed, and a retry deduplicates their entries.

## v1.0.0 additions

- `GET /api/lineup`: download version-1 channel JSON; no accounts or rosters.
- `POST /api/lineup`: `{ "confirmed": true, "lineup": { "version": 1, "channels": [...] } }`; 2 MiB maximum, strict portable fields, idle playback required. Replacement is atomic; sources/settings/device identity remain.
- Settings: `replenish_while_playing` (boolean, default false); `logging_level` (`none`, `normal`, `debug`, default debug). Logging applies immediately and persists.
- Monitor `database_error` describes a delayed summary without hiding live state. Check-pass `deferred` counts capacity deferrals separately from released roster memberships.

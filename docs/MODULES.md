# Module boundaries

`cmd/antennarr` connects the services in one Go executable. Packages work through interfaces and callbacks. Keep Docker, Portainer, and host operations outside the app.

| Package | Responsibility |
| --- | --- |
| `autofeed` | Read eligible Redlisten posts, check the shared account queue, and submit one URL per job through the shared importer. Owns Autofeed settings, polling, and status. [Autofeed API](API.md#autofeed) |
| `ingest` | Parse lists and pages and read Xtream metadata into normalised `Entry` records. `Resolver.ResolveLists` handles manual imports. Future inputs such as RSS should return the same entries and provenance. Ingestion opens no viewing sessions. |
| `catalog` | Own SQLite, schema migration, channel matching, rosters, leases, health, and stored credentials. Credentials leave only for an explicitly authenticated operation. |
| `roster` | Schedule background work in `service.go`. The catalogue saves passes in `check_pass.go`. `checks.go` runs account and media checks, `recruit.go` fills thin rosters, and `health.go` reports status. Playback has priority over checks. |
| `engine` | Choose and switch one primary and backup per channel through `Catalogue`, `CopyFunc`, `InspectFunc`, and `Output`. All viewers share the pair. |
| `media` | Validate media URLs, run FFmpeg and FFprobe, analyse transport streams, and package video without transcoding. |
| `stream` | Share subscriptions, enforce viewer limits, and cancel sessions without disturbing another channel’s counts. |
| `tuner` | Expose each device over HTTP. Output adapters request sessions from `stream` and share the engine. |
| `guide` | Fetch guide data and serve the listings used by the 1.2 web interface and Jellyfin. |
| `logos` | Validate and resize channel artwork, fetch selected images in the background, and serve cached PNGs. The catalogue keeps uploads separate from provider artwork. |
| `monitor` | Cache a consistent, read-only SQLite snapshot for five seconds. Sample live playback and work state per request without triggering checks. |
| `systeminfo` | Sample host load in memory and report it for the actual playback or check activity. Requests cannot supply subprocess arguments. |
| `admin` | Authenticate the web UI and API, validate settings, and send operations to the owning service. |
| `netguard`, `moderation`, `budget`, `access` | Apply network, pacing, connection, and access rules across inputs and outputs. |
| `recovery` | Validate manual backups and restores, and stage factory resets before SQLite opens. A reset keeps manual archives. |

## Future-compatible data

Use the UI and environment variables for normal setup. `/data/config/config.json` contains the installation’s device identity. [config.example.json](../config.example.json) shows the structure. Copying it over a live configuration would replace that identity.

Config saves retain `format_version`, the `primary` profile ID, and the `extensions` object. Unsupported newer versions stop with an error. Since schema 9, `channels.profile_id` owns each channel. Channel numbers need only be unique within one tuner. The schema-8 migration removes the old assignment mirror and triggers while keeping channel IDs.

Accounts are shared. Profiles store their market, country, time zone, guide location, enabled state, device identity, and port slot. `tuner.Fleet` gives each private listener its own device view and shares the stream manager. Adding a preset copies its definitions. Future preset changes preserve saved edits.

The primary DeviceID lives in config. Additional device IDs live in profile records. Separate listeners distinguish overlapping channel numbers. Check guide mapping and recording on a real Plex client.

Roster checks resume saved passes. Legacy hours/due fields remain readable for compatibility. Background discovery and manual refresh use the same deletion policy for repeated account failures.

## Background traffic

During the wait between idle probes, the checker gives priority to new or invalidated channel lists, failed checks, and accounts due for a capacity retry. If every channel below target still has two provider groups, routine refreshes of older lists can wait for recruitment to try saved candidates. The usual queue gets another turn when those candidates run out, a channel below target lacks a second provider, or the wait persists for a minute. Provider limits and the configured channel-list cache still apply.

The background gateway asks the operating system for a smaller loopback send buffer and tells FFmpeg to skip the duration estimate that can fetch the end of a seekable MPEG-TS input. A sustained clock fault ends an unsuccessful probe early. A successful check still needs the configured sample interval, progressing timestamps, and decodable video and audio. Live playback uses a separate gateway.

The generated-fixture test `TestProbeSkipsDurationSeek` compares the two gateway configurations. It records HTTP requests and bytes read from response bodies. Read-ahead varies by system and source. A live stream that sends only at playback speed may show little difference.

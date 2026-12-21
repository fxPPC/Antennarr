# Architecture and limits

One Go service runs the web interface, HDHomeRun tuners, catalogue, feed checks, and playback. The catalogue uses SQLite in WAL mode. The browser uses plain JavaScript. FFmpeg and FFprobe handle media. [Packages and responsibilities](MODULES.md)

## Catalogue and checks

Imports match new or changed stream metadata. Only selected channels get media checks. Editing a rule rechecks affected streams, name ambiguities, and learned guide IDs. Explicit assignments survive unless a rule forbids them. Startup refreshes matching when the matching version changes. Small transactions yield to live health updates and keep metadata, assignments, deletion counts, and removal events consistent.

A channel’s roster is its list of verified feeds. The target tells the scheduler when to refill it. Existing entries above target keep their checks. Recruitment starts with the thinnest eligible roster and rotates ties. Within provider and quality preferences, it favours feeds without a failure streak, then accounts serving fewer rosters. A widely used account can still fill a gap.

A roster backed by one provider prioritises a mapped stream from another provider when filling vacancies. The idle checker also auditions an independent account for a full single-provider roster. A fresh successful media check replaces the oldest verified member in one transaction. Failed auditions leave the roster intact. The channel history identifies the replacement.

Checks resume saved passes, oldest verification first, with random tie-breaking. Imports and retries enter the queue at random positions. A new pass starts when the last one finishes. Playback takes priority. Optional replenishment checks vacancies only for channels currently playing and admits successful feeds to those active outputs. The scheduler shares provider pacing and connection limits between discovery and media checks. It finishes copying the sample before FFprobe and FFmpeg inspect it, with one decoder thread each for audio and video.

A valid but full account releases its roster places and re-enters the queue with its ordinary failure count intact. The provider's confirmed external occupancy adds a capacity strike at most every six hours until a free slot resets the streak. The capacity rule uses its own retirement limit. The catalogue stays saved while the account waits, and readmission requires a fresh media check even with a cached UHD assignment. Checks exclude Antennarr's own connections from external occupancy. Catalogue size limits defer discovery without adding a strike. Other failures follow the configured ordinary thresholds.

Diagnostics expose categories and status codes. An account retains its last failure until success or deletion. Failover events retain the channel, switch time, and former stream ID after catalogue pruning. Removal events keep IDs, provider hostnames, explanations, and counts for up to 10,000 ID positions or seven days. Validation history spans 50,000 ID positions. The UI identifies totals whose detailed events have expired.

## Live output

People watching the same channel share a controller. At startup, the controller races eligible feeds within account, provider, and global limits. The first working feed becomes primary. A second receiving feed becomes its hot backup. If the primary fails, the controller promotes a ready backup and looks for another. A failing backup can be replaced independently. Each viewer has a bounded queue so a slow viewer can disconnect without interrupting others. After the last viewer leaves, a short grace period allows a reconnect before closing upstreams.

A brief successful recheck can return a failed feed to the roster. Within each quality tier, the controller gives alternatives the first chance to play. A failed feed takes lower priority for one minute. Further failures within ten minutes double that period up to eight minutes. During recovery the controller favours a standby on a different provider hostname when the failure histories are equal. The setting for normal startup and the connection limits still apply.

If better candidates are busy or exhausted, the controller can retry an eligible feed on the next pass. If the primary is missing, retries can also join a slow race at the next recruitment check. The controller keeps failure counts for up to 256 streams, forgets each stream after ten minutes without another failure, and clears this history when the channel closes. These priorities do not change the stored roster or the account retirement rules.

Playback events label each attempt by its purpose when it began. A startup candidate races to establish the channel. A standby candidate competes for the backup slot while a primary is active. A primary replacement candidate tries to restore the channel after its primary has gone. Once a source takes the primary or standby slot, events identify it by that role.

External media goes through DNS/IP validation and a loopback-only FFmpeg gateway. Antennarr copies the video and encodes stereo AAC at 48 kHz and 128 kbit/s, with one audio encoder thread per channel. It limits RAM, subprocesses, and connections. The host controls Plex scheduling priority.

Transport-stream packaging repairs continuity counters. When a compatible backup takes over, the controller aligns its decode and presentation clocks at the replacement keyframe. It applies the same offset to audio and video so they retain their relative timing. Each outgoing AAC frame has room for all 1,024 samples. When the input codec changes, Antennarr gives the old mux up to two seconds to finish encoding. It joins the new mux after the last outgoing picture or AAC frame and delivers only complete AAC packets. Switching sources can change resolution, codecs, or programme parameters. Check picture and sound in Plex to measure recovery from a codec change. Long viewing sessions also need client tests.

Source checks compare each track’s media clock with elapsed time and, for ADTS AAC, compare timestamps with the duration of the encoded audio frames. A sustained timing fault disqualifies a candidate or triggers replacement of an active source. The outgoing tuner stream also paces both tracks against a monotonic clock, with a single bounded allowance for the first frames of a tune. A codec change inherits that playback clock. These checks apply to every channel and to both tuner endpoints.

H.264 pictures can carry backwards presentation timestamps even when the decode clock advances. Three packet timestamps that step backwards by at least 20 ms can trigger a decoder check. The source stays available unless three decoded pictures also step backwards by at least 20 ms after a key picture, with enough surrounding pictures to rule out a truncated sample. Ordinary B-picture reordering remains valid.

A live check uses up to 4 MiB of the existing buffer, reads up to 128 video packets, and has a two-second deadline and one decoder thread. The process reserves one inspection slot for live playback and another for source qualification. Regular whole-frame packet reordering can trigger a check once a minute per feed. Irregular steps can trigger a check once every ten seconds. A confirmed fault uses the usual standby promotion and is recorded as clock drift. A short sample can be inconclusive, and pictures already sent before confirmation remain in the recording.

A working H.264 primary with a ready standby also receives occasional checks for damaged pictures. Antennarr examines up to 4 MiB already in the replay buffer, using the same single live decoder slot. The first observation is due after 5–8 seconds. Subsequent checks are spaced 18–30 seconds apart, with a different interval each time to avoid repeatedly inspecting the same part of a broadcast. Optional checks share a process-wide budget of one single-threaded inspection followed by at least nine times its elapsed duration in cooldown. The output path continues to copy video.

Only a decoder error about H.264 slice or macroblock data attached to an interior picture after a verified closed refresh counts. The sample must contain the programme tables and complete pictures. Antennarr follows one affected sample with checks every 6–10 seconds for up to five minutes. A second affected sample from a separate byte range can promote a healthy standby. Operators see a video decoding failure distinct from a clock fault or stall. With the default three-second buffer and an average 24 seconds between routine observations, the sampled bytes cover at most about one eighth of playback before these checks narrow the usable window. Sparse faults, including those in open GOPs lacking a closed refresh, can be missed. Playback continues on a sole viable source.

An H.264 standby with an instantaneous decoder refresh (IDR) picture can take over immediately. If none is buffered, the controller waits up to two seconds for one before falling back to a random-access picture. It keeps the tuner connection open and records the fallback in diagnostics. If every available feed uses only open groups of pictures (open GOPs), a running decoder can briefly display pictures out of order. A new viewer can join at a verified recovery picture.

Background media checks honour the global probe schedule during playback as well as idle scanning. If a redirected media host is cooling down, its affected stream stays pending until the recorded retry time. Other streams on the same account remain eligible. Deferred task diagnostics include the phase, reason, and known retry time.

## State and recovery

Persistent data lives under `/data`. Moving from 1.0 to 1.1 upgrades SQLite schema 8 to 9 and keeps primary tuner and channel IDs. The 1.2 migration adds guide and source data in schema 10 and replaces stream lookup hashes with keys derived from an installation secret in schema 11. Stream IDs and channel mappings survive the migration. Tuners own their channels and rosters. Their private listeners share one stream manager, keyed by channel ID, and one set of account and stream limits. Startup stops on a database integrity failure. Full backups are manual and cover Antennarr. Back up Plex separately. [Upgrade and recovery](INSTALL.md#upgrade)

## Bounded candidate reserves

For an enabled channel below target, discovery caps spare feeds in each quality class at 60 or three times the roster target, whichever is larger. It also retains one match per queued account. Idle cleanup keeps a mix of providers ranked by score and recent success. It preserves current roster members, manual assignments, and reserved or leased feeds even above the limit. The same cleanup applies to explicit imports unless manually assigned.

SQLite reuses freed pages. Shrinking the file on disk requires offline compaction.

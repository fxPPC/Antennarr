# Testing Antennarr

Run `go vet ./...`. Generate test media with `sh scripts/fixtures.sh /tmp/antennarr-fixtures`, then run `ANTENNARR_TEST_FIXTURES=/tmp/antennarr-fixtures go test -race -p 1 -timeout 15m ./...`. Running packages one at a time keeps the media tests from competing for resources. Use synthetic sources throughout. The Docker permission tests use isolated volumes with networking disabled. [Container tests](../packaging/README.md)

Run `go test ./internal/stream -run "TestH264SeekBetweenKeyframes|TestSeekHeaders|TestH264BufferingPeriod" -v` with the fixture directory exported. Continuous decoding must match every original frame and timestamp without an error. A seek seven pictures in must yield the same pictures from the next recovery point onwards. B-pictures can refer to missing pre-seek pictures. Missing parameter sets, slice failures, and "no frame" messages fail the test even when the decoder exits successfully.

## Playback and matching regressions

- Run `go test -race -shuffle=on -count=10 -run 'TestReconnect|TestDeliveryCounters|TestViewerHistory|TestRecentViewers' ./internal/stream ./internal/tuner ./internal/monitor`. The overlap tests permit one same-channel waiter. They cover cancellation, disabled grace, stop, and a genuinely full tuner.
- Run `go test -race -count=10 -run TestRecoveryAfterSolePrimaryLoss ./internal/engine` to check immediate and delayed alternatives, occupied slots, slow catalogue reads, and sustained outages using virtual time.
- With `ANTENNARR_TEST_FIXTURES` exported, run `go test -race -v -run 'TestHTTPWhenOnlySourceDisappears|TestSharedTransportRetunesDecode' ./internal/tuner`. Check wall-clock gaps as well as decoding. Timestamps alone can conceal an interruption in delivery.
- Run `go test -race -v -run 'TestPlaylistCountr|TestPresetArtworkStaysWithStation|TestChannelSpecificArtwork|TestChannelHosts' ./internal/catalog ./internal/tuner` to check all preset markets at once. These tests use generated playlists and artwork. They require no provider accounts or external video service.

## GitHub checks

For code changes, GitHub runs source and media tests, upgrade tests, and container checks in parallel on AMD64 and ARM64. Each job runs its media tests serially. The required **checks / Source and media tests** result verifies that every applicable job passed. Documentation and repository template changes alone use a shorter check. A manual **Source checks** run always tests both architectures.

PRs that affect desktop packaging or entry points run seven smoke tests. Both universal installers are tested against v1.3.3 on AMD64 and ARM64, with an extra upgrade from v1.3.1 on Apple Silicon. Windows has separate clean installs, and each Mac test also launches a fresh data directory. Releases add tests on macOS 26 and Windows 2022, plus one upgrade from v1.2.4 on each desktop platform. Update the installer checksums in `packaging/test-native.py` and the matrix in `.github/workflows/native-downloads.yml` together when a new stable baseline is published.

## Upgrade and restore checks

Run `bash scripts/test-release-upgrades.sh` in a 1.4 checkout with release tags, Go, Python 3, FFmpeg, and FFprobe. It builds the candidate once and uses disposable data for each comparison.

- **Every stable 1.3 and 1.4 patch** tests reading and writing with both versions, downgrading, restoring a backup, and upgrading again.
- **The latest stable 1.2 patch** tests migration to 1.4 and restores the original backup on both versions. It checks tuner identity, settings, accounts, and guide data.

To compare two binaries with the same database schema, build each with `go build -o /tmp/antennarr-baseline ./cmd/antennarr` or `go build -o /tmp/antennarr-candidate ./cmd/antennarr` in its respective checkout. Then run the following command on the same host.

```sh
python3 scripts/test-patch-compatibility.py /tmp/antennarr-baseline /tmp/antennarr-candidate
```

### Historical tests

Versions 1.0, 1.1, and old previews are outside the CI and release matrices. For a specific migration investigation, [the 1.0 fixture generator](../scripts/make-upgrade-fixture.py) and [the 1.1 and early 1.2 migration tests](../scripts/alpha12/upgrade.py) remain available. Always use disposable data.

## Matching regression and performance

Catalogue tests cover incremental imports, unchanged starts, channel edits, ambiguous matches, manual assignments, exclusions, learned guide IDs, and preset labels. Run `go test ./internal/catalog -run '^$' -bench BenchmarkIncrementalImport -benchtime=1x` to time one new stream against 10,000 existing streams and 143 selected channels. The timer excludes setup.

## Tuner connections and failover

Run the connection and source selection tests repeatedly under the race detector.

```sh
ANTENNARR_TEST_FIXTURES=/tmp/antennarr-fixtures go test -race -count=10 -shuffle=on ./internal/tuner ./internal/stream \
  -run 'LiveHTTP|SharedTransportRetunes|CancellationReleases|Viewer|LongTune|ImmediateRetune|StaleGrace|StalledTransportJoin|OverflowAndPipeline'
go test -race ./internal/engine ./internal/roster \
  -run 'VideoContinuity|VideoCodecChange|CodecReserves'
```

The socket test keeps one viewer on the M3U URL while a second viewer repeatedly disconnects and reconnects through the HDHomeRun URL. Numbered packets must reach the first viewer in order, and the channel must use a single controller. The real-time transport test opens 15 HTTP connections, including a grace-period reconnect and 12 short-lived viewers. It strictly decodes audio and video for the two longer connections, checks for a single upstream, and waits for every viewer slot to be released. The simulated clock tests cover cancellation during a blocked write, startup and recovery delays, and a five-minute session followed by a fresh tune. Check the [viewer log fields](API.md#tuner-connections-and-diagnostics) to distinguish an HTTP disconnect from a controller failure.

The stalled transport test pauses the 720p fixture with video in the cache. Both a second viewer and a reconnect during the grace period must time out with 504 if no new frame arrives. The original viewer must continue when the source resumes. The write deadline tests send a 4 MiB replay over a pipe. A client reading 64 KiB every 100 ms must receive all bytes in 6.4 seconds. A blocked write times out after five seconds, and occasional progress cannot extend a single send past ten seconds.

With the generated fixtures available, run `go test -race ./internal/engine -run TestLiveGhostPromotionAndReplenishment -count=1`. Repeat with `ANTENNARR_TEST_FAULT=stall` and `ANTENNARR_TEST_FAULT=ghost` to interrupt the primary and the standby separately. The controller must skip incompatible MPEG-2 and HEVC sources during H.264 playback. The recording checks decode picture and sound across the handoff in both MPEG-TS and fragmented MP4. If the only working replacement uses a different video codec, the controller must end the tune cleanly and let the player reconnect.

Check sustained playback and failover on a real Plex client. An open HTTP connection alone can’t tell you what the viewer saw.

### H.264 source changes

With the generated fixtures available, run `go test -race ./internal/engine -run 'TestH264Boundary|TestRepeatedSourceSplicesRemainPackageable|TestHotH264Wait'`. The packaging test interrupts 32 synthetic spans at different offsets inside video pictures, changes resolution and frame rate, and checks the decoded sequence, presentation timestamps, and FFprobe's error output.

Run `go test -race ./internal/media -run 'TestSpliceAudio|TestRemuxSwitchesWithReorderedPictures'` to check overlapping AAC at a source change. An audio clock jump can make FFmpeg move both tracks while video pictures are still being reordered. The splice clock uses the sample duration of complete ADTS frames to correct short overlaps before remuxing. The tests check packet decode order, decoded presentation order, and AAC frame spacing. The source health checks still see the original timestamps.

Antennarr holds the current H.264 picture and interleaved packets until the next video picture starts. This typically adds one frame of delay. A handoff discards the unfinished tail and requires a replacement with in-band parameter sets and an IDR or supported recovery picture. If a picture exceeds the 4 MiB buffer, the tuner waits for another suitable entry point. After five seconds without one it tries another source. This protects the join but cannot repair damage already present in the upstream video.

### Final-image media checks

Set `ANTENNARR_TEST_IMAGE` and the absolute path `ANTENNARR_TEST_FIXTURES`, then run `packaging/test-runtime-media.sh`. It tests FFmpeg, failover, multiple viewers, and scanning in the finished read-only image with no external network. The combined check requires both native amd64 and ARM64 jobs to pass.

Run `python3 scripts/check-image-vulnerabilities.py --require-clean < REPORT.json`. It checks all findings, including low-severity findings and those without a fix. A maintainer can approve an exact finding for one release in `scripts/release-security-reviews.json` with `--release-version VERSION`. Review again if a package, severity, or finding changes, or a fix becomes available. Keep the full report, including failed scans.

### Jellyfin scheduled recording

With the generated media fixtures available, run `go test ./internal/media ./internal/engine -run 'Presentation'`. The controls include ordinary H.264 B-picture reordering at 29.97 Hz and 59.94 Hz. The tests change selected picture timestamps while preserving the encoded pictures, decode clock, and AAC. The full gateway test introduces the fault after the primary and standby are playing. It checks for one promotion, continuous replacement picture and sound, and zero tuner output restarts.

With the same generated fixtures, run `go test -race ./internal/media ./internal/engine -run 'VideoDamage|VideoIntegrity|VideoLoop|SustainedVideoReplay'` for decoder health. The live case uses ordinary dropped transport packets that a relay has repackaged into a continuous H.264 stream. Check that an isolated fault keeps the primary in service, then that repeated damage promotes one healthy standby, leaves the tuner output running, and preserves decodable picture and sound.

The replay test uses advancing H.264 and AAC timestamps, a static card, a one-off moving replay, and a sustained three-second loop. Only the sustained loop should switch feeds. Decode the replacement with strict error handling. The other tests cover concealed slices, substituted references, detailed frozen pictures, wraparound, a single 101-picture replay at a distance of 244 frames, and two looping providers with and without a third source. Regenerate the fixtures before running these tests.

For Plex investigations, distinguish the tuner response, Live TV playlist, and library file requests. Record session start and stop times and compare them with tuner disconnect reasons and the time since the last successful flush. Test independent reads both with and without a concurrent player stopping. Use an isolated account or an idle server. A completed download only verifies the file path. It does not establish that an ordinary player session stayed connected.

Run `python3 scripts/alpha12/jellyfin.py --image antennarr:candidate --report jellyfin-acceptance.json` with a locally built candidate and Docker. The test configures a Jellyfin M3U tuner and XMLTV guide, schedules a recording, and drops the primary source during capture. The replacement initially plays at normal speed, then develops a timing fault. The tuner must switch back to a healthy source and keep the recording open through its scheduled end. The two feeds have different frame rates and frame reordering delays. The test decodes the saved recording and the direct tuner output. It checks that each contains picture and sound from both sources, and compares both decoded timelines with elapsed wall time. It also rejects backwards presentation timestamps on either track. Use `--recording-seconds 3600` for a full-hour recording. The release workflow runs this on native AMD64 and ARM64 and attaches each report to the release.

Build the exact patch candidate and run the full scheduled programme on isolated data.

```sh
docker build --tag antennarr:local-candidate .
python3 scripts/alpha12/jellyfin.py --image antennarr:local-candidate \
  --recording-seconds 3600 --report jellyfin-candidate-hour.json
```

Check the report for two source changes and zero output restarts. The final file write must be within two seconds of the guide’s end time. Compare each decoded track with the measured writing interval. The reported startup delay covers the time between the scheduled start and the first bytes written. The Linux media suite also runs a Plex-compatible recording and MP4 copy pipeline through four AAC/Dolby source changes and checks its saved duration.

## Plex one-off DVR recordings

Use a signed-in Plex server with DVR access and a dedicated test library. Book one episode on a mapped channel. Check that Plex saved the rule, chose a tuner, and wrote a playable file.

1. Use `GET /livetv/dvrs` to find the device, channel, and guide provider. In that provider’s directory, check the episode GUID, channel, and airtime.
2. Get the episode template from `GET /media/subscriptions/template?guid=…`. Keep its parameter encoding when calling `POST /media/subscriptions`. Include the test library and its location. With `includeGrabs=1`, check each operation’s episode, device, channel, and time. At airtime read `GET /media/subscriptions/scheduled`. The active-grabs list can still be empty. [Plex API](https://developer.plex.tv/pms/)
3. Check the viewer in Antennarr and the temporary capture in Plex. Play or decode the completed file to verify picture and sound. Remove this run’s rule and library, then check for leftover grabs and files.

On Plex Media Server 1.43.5 with two guide providers, decoding the programme GUID before booking gave the scheduler an HTTP 404. An authenticated request to the correctly encoded guide path returned the episode.

Four bookings of the same future episode showed why the station matters. The template’s rating key scheduled nothing with either **Any** or the selected station. The selected guide’s numeric episode key booked the right episode on the selected station. With **Any**, it also booked an unrelated programme on the other DVR. All four rules were removed before airtime. A separate in-progress booking recorded over three minutes of H.264 video and AAC audio. The complete file passed strict FFmpeg decoding with diagnostics.

To check that case manually, read the exact GUID’s `metadata_items.id` from a read-only copy of the selected Plex EPG database. Verify the GUID and airing at `GET /<epgIdentifier>/metadata/<id>`. The section and episode endpoints tested here returned only the encoded GUID as a rating key. Numeric IDs can identify a different programme on another DVR, even with a provider specified. Keep them out of automatic bookings. Plex owns the guide and recording schedule. Antennarr supplies the stream.

## Guide download regression

Verify that repeated automatic passes and unrelated catalogue edits reuse a healthy bulk feed while retrying a busy one. Cover credential renewal, newly matched stations, failure backoff, cache bounds, and the automatic transfer budget. Verify a real listing gap remains a gap, and reused listings leave the source success time intact.

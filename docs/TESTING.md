# Testing Antennarr

Run `go vet ./...`. Generate test media with `sh scripts/fixtures.sh /tmp/antennarr-fixtures`, then run `ANTENNARR_TEST_FIXTURES=/tmp/antennarr-fixtures go test -race -p 1 -timeout 15m ./...`. Running packages one at a time keeps the media tests from competing for resources. Use synthetic sources throughout. The Docker permission tests use isolated volumes with networking disabled. [Container tests](../packaging/README.md)

## GitHub checks

For code changes, GitHub runs source and media tests, upgrade tests, and container checks in parallel on AMD64 and ARM64. Each job runs its media tests serially. The required **checks / Source and media tests** result verifies that every applicable job passed. Documentation and repository template changes alone use a shorter check. A manual **Source checks** run always tests both architectures.

PRs that affect desktop packaging or entry points build both universal installers and run six smoke tests. These cover upgrades from v1.3.0 on Mac and Windows on both architectures, plus clean Windows installs. The Mac tests launch a fresh data directory as well. Releases add older installer migrations, a separate clean Mac installation, and additional operating system versions. A 1.2 beta upgrade on each desktop OS covers database schema 10. When preparing a new stable baseline, update the installer checksums in `packaging/test-native.py` and the matrix in `.github/workflows/native-downloads.yml` together.

## Published-version upgrade and manual restore

Create disposable data with the published v1.0.0 release.

```
python3 scripts/make-upgrade-fixture.py /tmp/antennarr-upgrade-fixture
ANTENNARR_UPGRADE_FIXTURE=/tmp/antennarr-upgrade-fixture go test ./internal/recovery -run TestPublishedV1UpgradeAndManualRestore -count=1 -v
```

The generator builds the original Dockerfile at its pinned commit. Pass `--image` to reuse an image from that commit. It requires a new output directory, disables networking, and seeds reserved `.invalid` addresses.

The test upgrades a copy from schema 8, lowers the roster target, and makes and restores a backup. It compares the discovery, lineup, and device XML with the published version, then checks settings, accounts, rosters, login, queue positions, and saved checks. The original lineup and the new, disabled London preset must each keep their device ID.

CI also tests 1.0.4 and 1.0.9 with saved channel edits. Ordinary checks cache only the synthetic 1.0 installations by architecture and fixture generator hash. Each migration and restore uses a fresh copy. Release runs regenerate all three installations from their pinned sources. To run the final US-only release locally, use the v1.0.9 fixture.

```sh
python3 scripts/make-upgrade-fixture.py --baseline v1.0.9 /tmp/antennarr-v109-upgrade-fixture
ANTENNARR_V109_UPGRADE_FIXTURE=/tmp/antennarr-v109-upgrade-fixture go test ./internal/recovery -run TestPublishedV109UpgradeAndManualRestore -count=1 -v
```

The fixture edits an existing channel and adds a disabled custom channel through the old API. After upgrade and restore, it compares IDs, numbers, station rules, aliases, policies, and enabled states.

## Same-minor patch compatibility

In the older checkout, run `go build -o /tmp/antennarr-baseline ./cmd/antennarr`. In the candidate, use `go build -o /tmp/antennarr-candidate ./cmd/antennarr`. Run both on the same host with Python 3.8 or later, FFmpeg, and FFprobe.

```sh
python3 scripts/test-patch-compatibility.py /tmp/antennarr-baseline /tmp/antennarr-candidate
```

Use this test for patches with the same database schema. For 1.2, `scripts/alpha12/upgrade.py` tests each stable 1.1 release and earlier 1.2 preview formats. It checks tuner IDs, channels, settings, rejection of upgraded data by 1.1, and restoration of the original backup.

To run the CI upgrade checks for versions 1.1 through 1.3, use a checkout with all release tags and run `bash scripts/test-release-upgrades.sh`. It builds the candidate once and exercises every stable 1.1 and 1.2 release, selected 1.2 previews, and each stable 1.3 patch. A missing series fails the run.

## Matching regression and performance

Catalogue tests cover incremental imports, unchanged starts, channel edits, ambiguous matches, manual assignments, exclusions, learned guide IDs, and preset labels. Run `go test ./internal/catalog -run '^$' -bench BenchmarkIncrementalImport -benchtime=1x` to time one new stream against 10,000 existing streams and 143 selected channels. The timer excludes setup.

Check sustained playback and failover on a real Plex client. An open HTTP connection alone can’t tell you what the viewer saw.

### Final-image media checks

Set `ANTENNARR_TEST_IMAGE` and the absolute path `ANTENNARR_TEST_FIXTURES`, then run `packaging/test-runtime-media.sh`. It tests FFmpeg, failover, multiple viewers, and scanning in the finished read-only image with no external network. The combined check requires both native amd64 and ARM64 jobs to pass.

Run `python3 scripts/check-image-vulnerabilities.py --require-clean < REPORT.json`. It checks all findings, including low-severity findings and those without a fix. A maintainer can approve an exact finding for one release in `scripts/release-security-reviews.json` with `--release-version VERSION`. Review again if a package, severity, or finding changes, or a fix becomes available. Keep the full report, including failed scans.

### Jellyfin scheduled recording

With the generated media fixtures available, run `go test ./internal/media ./internal/engine -run 'Presentation'`. The controls include ordinary H.264 B-picture reordering at 29.97 Hz and 59.94 Hz. The tests change selected picture timestamps while preserving the encoded pictures, decode clock, and AAC. The full gateway test introduces the fault after the primary and standby are playing. It checks for one promotion, continuous replacement picture and sound, and zero tuner output restarts.

With the same generated fixtures, run `go test -race ./internal/media ./internal/engine -run 'VideoDamage|VideoIntegrity'` for decoder health. The live case uses ordinary dropped transport packets that a relay has repackaged into a continuous H.264 stream. Check that an isolated fault keeps the primary in service, then that repeated damage promotes one healthy standby, leaves the tuner output running, and preserves decodable picture and sound.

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

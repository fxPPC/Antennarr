# Validation

Run `go vet ./...` and `go test -race -p 1 -timeout 15m ./...`. Generate controlled media with `sh scripts/fixtures.sh /tmp/antennarr-fixtures`, then set `ANTENNARR_TEST_FIXTURES=/tmp/antennarr-fixtures` when running the suite. The `-p 1` option runs packages serially to reduce contention in timing-sensitive media tests; race detection stays enabled. Tests must not contact real providers. Docker permission smoke tests use isolated volumes and network-disabled containers; see packaging/README.md.

## Published-version upgrade and manual restore

Create a disposable fixture from the original v1.0.0 release commit:

```
python3 scripts/make-upgrade-fixture.py /tmp/antennarr-upgrade-fixture
ANTENNARR_UPGRADE_FIXTURE=/tmp/antennarr-upgrade-fixture go test ./internal/recovery -run TestPublishedV1UpgradeAndManualRestore -count=1 -v
```

Docker builds the historical Dockerfile at its pinned Git commit. To reuse an image built from that commit, pass its name with `--image`. The generator refuses an existing output directory, runs with networking disabled, and seeds only reserved `.invalid` provider addresses. The test copies the synthetic data, opens it with current code, verifies settings and the schema-8 → schema-9 migration, lowers the roster threshold without dropping entries, and performs a manual backup/restore. It compares the exact HDHomeRun discovery, lineup, and device XML with the published version, along with accounts, rosters, login, random queue positions, and saved check-pass state. The existing primary lineup is compared separately from the new disabled London preset; backup/restore must preserve both device identities.

CI also exercises 1.0.4 and 1.0.9, including saved channel edits. To test an upgrade from the final US-only 1.0 release, run:

```sh
python3 scripts/make-upgrade-fixture.py --baseline v1.0.9 /tmp/antennarr-v109-upgrade-fixture
ANTENNARR_V109_UPGRADE_FIXTURE=/tmp/antennarr-v109-upgrade-fixture go test ./internal/recovery -run TestPublishedV109UpgradeAndManualRestore -count=1 -v
```

This fixture edits an existing channel and adds a disabled custom channel through the old version's API. The test additionally compares the complete portable channel definitions, including permanent IDs, numbers, station constraints, aliases, policies, and enabled states, after upgrade and backup/restore.

## Same-minor patch compatibility

Build the server executable from each release checkout with `go build -o /tmp/antennarr-baseline ./cmd/antennarr` or `go build -o /tmp/antennarr-candidate ./cmd/antennarr`. Run the two binaries on the same host with Python 3.8+ and FFmpeg/FFprobe available.

```sh
python3 scripts/test-patch-compatibility.py /tmp/antennarr-baseline /tmp/antennarr-candidate
```

The amd64 source check builds each tagged stable 1.1 patch and runs it against the candidate. For the original 1.1.0 baseline, it ran the candidate in both positions. The harness creates temporary appdata, binds to loopback, and adds a synthetic tuner, channel rules, and login. It checks both writers, Plex discovery and lineup, settings, an idle housekeeping pass, and a manual backup/restore before re-upgrade.

## Matching regression and performance

Catalogue tests cover scoped imports, unchanged starts, channel-rule edits, ambiguity resolution, manual assignments, exclusions, learned TVG identities, and current preset labels. `go test ./internal/catalog -run '^$' -bench BenchmarkIncrementalImport -benchtime=1x` measures a one-stream import after seeding 10,000 streams and 143 selected channels. Setup is excluded from the timed result.

Long-duration playback and real Plex client recovery are separate acceptance checks. Automated fixtures or an HTTP connection remaining open do not establish uninterrupted household-client playback.

### Final-image media checks

Source tests alone do not verify the FFmpeg packaged in a release. After creating
synthetic fixtures, run `packaging/test-runtime-media.sh` with
`ANTENNARR_TEST_IMAGE` and an absolute `ANTENNARR_TEST_FIXTURES` directory. This
runs media, failover, multi-viewer, and scanner tests inside the finished
image, with a read-only filesystem and no external network. Native amd64 and
ARM64 jobs are both required; the existing combined required check reports
failure if either architecture fails.

Release publication checks every finding in the complete scan:
`python3 scripts/check-image-vulnerabilities.py --require-clean < REPORT.json`.
This includes low-severity and unfixed findings. An explicit maintainer review in
`scripts/release-security-reviews.json` can approve exact findings for one release
using `--release-version VERSION`. Changed packages, severities, new findings, or
newly available fixes require another review. Reports are retained when a
candidate fails; an upstream advisory is a release blocker, not an excuse to
remove package metadata or suppress a result.

## Plex one-off DVR recordings

Use a signed-in Plex Media Server with DVR access. In a dedicated test library, book a single episode on an enabled mapped channel. Check the booking, tuner request, and completed file independently. The subscription response confirms that Plex saved the rule. A scheduled recording operation confirms that Plex selected a device.

1. Read `GET /livetv/dvrs` to identify the enabled device, channel mapping, and EPG provider. Use that provider’s directory to find the episode. Check that the programme GUID, channel identifier, and airing times match the intended broadcast.
2. Obtain the single-episode template from `GET /media/subscriptions/template?guid=…`. Preserve the encoding of its parameters when submitting `POST /media/subscriptions`. Include the test library and its location. With `includeGrabs=1`, check every returned operation’s episode, channel, time, and device against the selection. Read `GET /media/subscriptions/scheduled` as the programme starts. The immediate active-grabs list can be empty while the schedule already shows a recording in progress. [Plex Media Server API](https://developer.plex.tv/pms/)
3. Confirm that Antennarr reports a viewer, Plex writes its temporary capture, the operation completes, and the finished file decodes with picture and sound. Remove the test rule and library after checking that they belong to this run. Confirm their recording directory and any remaining test grabs are gone.

On Plex Media Server 1.43.5 with two guide providers, the guide returned an encoded programme GUID as its rating key. Decoding it before sending the booking caused the scheduler’s metadata request to return HTTP 404. An authenticated lookup of the guide’s correctly encoded metadata path returned the intended programme.

Four bookings of the same future episode isolated the failure. The stock template’s rating key produced zero scheduled operations with either “Any” or the explicit station. The selected guide’s numeric episode key, with that same station selected, produced one operation with the correct device, episode, channel, and start time. The numeric key with “Any” also booked an unrelated programme on the other DVR. Each test rule was removed before airtime. A separate in-progress one-off using the numeric key recorded over three minutes of H.264 video and AAC audio. The complete file passed strict FFmpeg decoding, with diagnostics.

For an isolated diagnostic, the operator can read the numeric `metadata_items.id` for the exact episode GUID from a read-only copy of the selected Plex EPG database. Confirm `GET /<epgIdentifier>/metadata/<id>` returns that same GUID and airing. The section listing and episode metadata endpoints tested here returned only the encoded GUID as the rating key. A numeric ID can refer to a different programme on another DVR, even when the booking specifies a provider. Keep this technique out of automatic booking logic. Antennarr provides the tuner stream. Plex owns these guide identifiers and its recording schedule.

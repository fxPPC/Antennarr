# Testing Antennarr

Run `go vet ./...`. Generate test media with `sh scripts/fixtures.sh /tmp/antennarr-fixtures`, then run `ANTENNARR_TEST_FIXTURES=/tmp/antennarr-fixtures go test -race -p 1 -timeout 15m ./...`. Running packages one at a time keeps the media tests from competing for resources. Use synthetic sources throughout. The Docker permission tests use isolated volumes with networking disabled. [Container tests](../packaging/README.md)

## Published-version upgrade and manual restore

Create disposable data with the published v1.0.0 release.

```
python3 scripts/make-upgrade-fixture.py /tmp/antennarr-upgrade-fixture
ANTENNARR_UPGRADE_FIXTURE=/tmp/antennarr-upgrade-fixture go test ./internal/recovery -run TestPublishedV1UpgradeAndManualRestore -count=1 -v
```

The generator builds the original Dockerfile at its pinned commit. Pass `--image` to reuse an image from that commit. It requires a new output directory, disables networking, and seeds reserved `.invalid` addresses.

The test upgrades a copy from schema 8, lowers the roster target, and makes and restores a backup. It compares the discovery, lineup, and device XML with the published version, then checks settings, accounts, rosters, login, queue positions, and saved checks. The original lineup and the new, disabled London preset must each keep their device ID.

CI also tests 1.0.4 and 1.0.9 with saved channel edits. To run the final US-only release locally, use the v1.0.9 fixture.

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

The amd64 job runs every tagged stable 1.1 patch against the candidate. For the original 1.1.0 it used the candidate in both positions. It creates temporary data on loopback and adds a tuner, channel rules, and login. It checks both writers, Plex discovery and lineup, settings, idle cleanup, backup and restore, and a second upgrade.

## Matching regression and performance

Catalogue tests cover incremental imports, unchanged starts, channel edits, ambiguous matches, manual assignments, exclusions, learned guide IDs, and preset labels. Run `go test ./internal/catalog -run '^$' -bench BenchmarkIncrementalImport -benchtime=1x` to time one new stream against 10,000 existing streams and 143 selected channels. The timer excludes setup.

Check sustained playback and failover on a real Plex client. An open HTTP connection alone can’t tell you what the viewer saw.

### Final-image media checks

Set `ANTENNARR_TEST_IMAGE` and the absolute path `ANTENNARR_TEST_FIXTURES`, then run `packaging/test-runtime-media.sh`. It tests FFmpeg, failover, multiple viewers, and scanning in the finished read-only image with no external network. The combined check requires both native amd64 and ARM64 jobs to pass.

Run `python3 scripts/check-image-vulnerabilities.py --require-clean < REPORT.json`. It checks all findings, including low-severity findings and those without a fix. A maintainer can approve an exact finding for one release in `scripts/release-security-reviews.json` with `--release-version VERSION`. Review again if a package, severity, or finding changes, or a fix becomes available. Keep the full report, including failed scans.

# Releases

Release tags use `vMAJOR.MINOR.PATCH`. Previews add `-alpha.N`, `-beta.N`, or `-rc.N`. Since 1.1, stable releases and betas have shipped tested desktop installers, Docker images, SHA-256 checksums, and locked Docker runtime inputs. [Build commands](BUILD.md) · [Versioning and rollback](VERSIONING.md)

## GitHub-only source previews

Future alpha milestones are planned for GitHub only. For a source preview, merge the reviewed PR after Source checks pass and create a draft prerelease against that commit. Attach the clean source archive and SHA-256 checksum. Publish as a prerelease with Latest off. **Approved release** also publishes Docker images, so use the GitHub prerelease flow for source previews. Record which tests passed and any outstanding Plex-client checks.

## Checks and candidates

1. Update the version in `cmd/antennarr/main.go`, `internal/admin/index.html`, the Dockerfile defaults, and the release notes. Set `RELEASE_LINE` to the intended major/minor series.
2. Use `main` for previews and `stable` for current stable releases. Before running **Actions → Approved release**, check that the selected branch’s [release policy](../scripts/release-policy.py) accepts the tag and branch. Enter the version explicitly. Preflight checks the source, branch, version, published history, and a single non-empty release notes entry headed `# vMAJOR.MINOR.PATCH` with any preview suffix included.
3. After preflight, source checks, upgrade tests, desktop builds (where required), and both Linux candidate builds run in parallel. The AMD64 and ARM64 runners test permissions, deployment, media playback, Jellyfin recording, and vulnerabilities on the exact candidate images. Each records its SPDX inventory and image digest. Publication requires every applicable job to pass and the release environment to approve it. They use generated media and disposable data. Fork checks receive no release secrets. Candidates remain short-lived workflow artefacts until approval.

The highest stable version automatically becomes GitHub Latest and Docker `latest`. A stable release also moves its minor tag (for example `1.3`). Set `promote_latest` only if the run should fail when the version cannot become Latest.

## 1.4 beta

Use the exact beta version on `main` and leave `promote_latest` off. Confirm the plan enables native apps, sets no minor tag, and leaves Latest off. Check the macOS and Windows installers, both standalone Linux archives, and both Linux container images before approving publication. Keep the default Compose and Unraid installations on stable 1.3 through the beta.

## Final 1.2 backport

The final 1.2 backport, [v1.2.4](https://github.com/fxPPC/Antennarr/releases/tag/v1.2.4), shipped from the protected `release/1.2` branch. Docker `1.2` points to that release. GitHub Latest and Docker `latest` continue to track 1.3.

## Required approval

Use the protected `release` environment. Require `fxPPC` as reviewer, allow self-approval, and restrict deployments to the designated release branches. Allow `stable` for stable releases and `main` for previews and Docker Hub documentation updates.

Store `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN` in that environment. The token needs read/write access without deletion. The personal Docker account grants access across the repositories it manages. Replace the token there when its 90-day lifetime ends. Never use a personal password.

Review the checks and both platform digests before approving. The job publishes those exact images, records GitHub build provenance, and attaches source, checksums, SPDX files, scan reports, installers where applicable, and the image digest to the draft. Publish after the assets are attached. Keep GitHub releases immutable and protect `v*` tags against edits and deletion while allowing new release tags.

## Recovery and verification

- Before publication, check that the exact tag is unused and the source was reviewed. If a run fails partway through, check GitHub and the registry before retrying. Keep a partial release in draft and preserve any published version.
- For every tag moved, verify both platform digests. Pull by digest and test a fresh start. Check the revision labels, embedded source, defaults, and zero accounts. Record which Plex clients and viewing durations were actually tested. For 1.4, check that [upgrade and restore tests](TESTING.md#upgrade-and-restore-checks) covered all existing stable 1.4 and 1.3 patches and the latest stable 1.2 release.
- Publishing does not deploy to a running installation. Backups are manual. Keep appdata, host operations, credentials, test executables, and private development history out of the public repo and runtime image.

After promoting `latest`, check the public Docker Hub overview. The workflow copies it from the release checkout. For a later documentation correction, merge it into `main` and run **Sync Docker Hub** there. If the update fails, use the repository owner account to save `docs/DOCKER-HUB.md` and the short description in `scripts/update-hub-description.py`, then read back both public fields.

The sync updates the overview by default. To repair Docker `latest`, select `sync_latest`. It compares GitHub Latest with published stable releases, verifies the versioned image against the release digest, and moves `latest` to that digest.

After publishing a new stable patch, verify the exact tag, series alias, and `latest` as applicable. Keep every stable 1.3 patch on Docker Hub. For earlier series, keep the newest stable patch and its series alias. Retire superseded patches from those earlier series and obsolete preview tags. Keep GitHub release tags and assets for historical releases.

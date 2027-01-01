# Versioning and data compatibility

I maintain the current stable series while developing the next one. Antennarr uses `MAJOR.MINOR.PATCH`. A patch fixes bugs. A minor release adds compatible features and upgrades existing data automatically. I plan to keep the public interfaces compatible across 1.x. I’d only start a new major series if there were no automatic upgrade path, and I don’t expect one. [Semantic Versioning](https://semver.org/spec/v2.0.0.html) · [Release roadmap](https://github.com/fxPPC/Antennarr/discussions/137)

## Public compatibility contract

Keep the documented HTTP API, tuner endpoints and identities, environment variables, data locations, lineup exports, and backups compatible. Callers should accept additive fields where documented. SQLite tables are private to the app.

On startup, recognise older supported data and migrate it before serving requests or starting workers. Keep the existing `/data` and preserve accounts, settings, channels, and tuners. Users should be able to upgrade directly without exporting data or installing intermediate versions.

Validate before committing. Use transactions where possible and stage changes that span multiple files so an interrupted upgrade can resume or roll back. Report an unreadable or unknown newer format and leave the data intact. Test direct upgrades to 1.4 from the latest stable 1.2 release and every stable 1.3 patch.

## Beta data

The first stable release of each minor series fixes its schema for that series. During beta testing, the schema may change between builds. Test forward upgrades on a separate copy. Downgrades between betas are unsupported. To return to an earlier build, restore a full backup made with that build.

## Data compatibility within a stable series

Stable patches within a minor series share a data format. A 1.3 patch must be able to read and write data from earlier stable 1.3 patches. Stop Antennarr before changing versions. Only one instance can open a data directory at a time.

**Before upgrading between minor versions, make a full backup in the older version.** For example, 1.3 upgrades 1.2 data automatically. To go back to 1.2, restore the 1.2 backup. It includes changes up to the time you made it. Test alphas and betas on a separate copy. Release candidates should pass the stable checks before promotion. [Upgrade and backup guide](INSTALL.md#upgrade)

For each stable patch, test every earlier patch as both reader and writer using synthetic data. Change settings and channels, let background cleanup run, make and restore a backup, and upgrade again. Keep user settings, credentials, channel rules, identities, and unknown optional metadata. Health and roster checks can run again without discarding user choices. If an older patch would ignore a new security or identity rule and make rollback unsafe, change the release plan.

## Branches and support

| Series | Status |
| --- | --- |
| 1.4 | In beta on `main`. Test on separate data. |
| 1.3 | Current stable series and default for new installations. |
| 1.2 | Unmaintained. [v1.2.4](https://github.com/fxPPC/Antennarr/releases/tag/v1.2.4) is its final release. |
| 1.1 | Unmaintained. v1.1.4 is its final release. |
| 1.0 | Unmaintained. v1.0.9 is its final release. |

- `main` is the default development branch, including the current download and installation guidance.
- `stable` is the release branch for the current stable series. Backport fixes here by PR. The `RELEASE_LINE` file identifies the series in each checkout.
- The protected `release/1.0`, `release/1.1`, and `release/1.2` branches preserve the final releases of those series. Historical releases are preserved as Git tags.

## Release tags

| Series | Published version | Docker alias |
| --- | --- | --- |
| 1.3 | `v1.3.4` | `1.3`, `latest` |
| 1.2 | `v1.2.4` | `1.2` |
| 1.1 | `v1.1.4` | `1.1` |
| 1.0 | `v1.0.9` | `1.0` |

Docker Hub retains every stable 1.3 release and the newest stable release from each earlier series. The highest published stable version is both Docker `latest` and GitHub Latest. GitHub keeps older tagged source and release downloads. [Save your current Docker image for rollback](INSTALL.md#upgrade).

## 1.2 data format

Stable 1.2 and 1.2 beta 3 use schema 11. Stable 1.1 uses schema 9. The migration preserves channel and stream IDs while replacing the stored stream lookup hashes. An installation can have zero, one, or several tuners. Removing the last tuner leaves it empty. Disabling a tuner keeps its lineup and roster. Adding a market to the registry must preserve saved tuner selections, IDs, ports, channels, and assignments.

Channel numbers are local to a tuner. Editing a channel keeps its internal ID. All enabled markets share account and provider limits. To estimate a full roster check, add the targets for enabled channels. At 500 channels with 15 entries each, a full pass needs 7,500 successful checks. Pacing, response times, playback, and retries affect how long that takes.

Before promoting a beta, test empty, single-market, and multi-market installs, direct 1.0 upgrade, full backup and restore, and reopening saved data after adding a preset. Any beta format change needs a migration, a preservation test, and a release note.

## 1.3 data format

Version 1.3 upgrades the catalogue to schema 12. To go back to 1.2, use the 1.2 image or installer and restore a backup made in 1.2. Keep the original ports and tuner addresses. [Upgrade and rollback](INSTALL.md#upgrade)

## 1.4 data format

The first three 1.4 betas use schema 12 with additional tables for channel artwork. Full backups include the cached images, uploads, and private source information. Lineup exports omit artwork. Keep a full backup made with your stable version before trying a beta.

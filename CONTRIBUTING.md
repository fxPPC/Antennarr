# Contributing to Antennarr

I welcome bug fixes, documentation, UI improvements, and tests. Contributions use **GPL-3.0-or-later**. You don’t need a CLA or DCO sign-off. Keep third-party notices and credit the source and licence of any code you reuse.

## Find the right place

Use [Issues](https://github.com/fxPPC/Antennarr/issues) for bugs and agreed work, [Discussions](https://github.com/fxPPC/Antennarr/discussions) for questions and ideas, and [private security reports](https://github.com/fxPPC/Antennarr/security/advisories/new) for vulnerabilities.

Use generated media and reserved test addresses in tests. Keep provider credentials, account lists, backups, live databases, private addresses, Plex tokens, recordings, and unredacted logs out of reports and commits.

## Build and test

Use the Go version in the Dockerfile, Node.js 24 or later, and FFmpeg/FFprobe. For container permissions and upgrades from published images, you’ll also need Docker and Compose. Use a separate appdata directory for tests. Backups are manual.

```sh
go build ./cmd/antennarr
go vet ./...
node --test scripts/ui.test.mjs
sh scripts/fixtures.sh /tmp/antennarr-fixtures
ANTENNARR_TEST_FIXTURES=/tmp/antennarr-fixtures go test -race -p 1 -timeout 15m ./...
ANTENNARR_IMAGE=antennarr:local docker compose -f compose.portable.yaml up -d --build
```

## Work on the UI separately

The Go server embeds the HTML, CSS, and JavaScript in `internal/admin`. Edit the files, rebuild, and restart your test instance. Run `node --test scripts/ui.test.mjs` for display helpers. Check keyboard access, desktop and narrow layouts, and loading and error states. Remove private data from screenshots.

## Design and style

Keep admin handlers small and put work in the service that owns it. Explain ownership, cancellation, and other non-obvious rules in comments. [Modules](docs/MODULES.md) · [Architecture](docs/ARCHITECTURE.md) · [API](docs/API.md)

Playback reliability comes first. Keep video in its original codec, share upstream connections, keep live backups available, and respect provider limits and playback priority. Store persistent state under `/data`. The app must work without host-specific paths or Docker or Portainer control APIs.

Use `gofmt` and British English. Keep bug fixes focused. Test failure and cancellation paths for scheduling and streaming changes. Document codec and protocol limits. Test Plex playback before making claims about what viewers see. [Test guide](docs/TESTING.md)

## Submit a pull request

Open development PRs against `main` and stable fixes against `stable`. Describe the problem, the change, and what you tested. Update the docs and include screenshots for UI changes. Discuss changes to architecture or data formats first. [Versioning](docs/VERSIONING.md) · [Testing and compatibility](docs/TESTING.md)

Changes limited to documentation, documentation images, and issue or PR templates use the lightweight documentation and repository settings check. Code, deployment configuration, and workflow changes run source, upgrade, and container checks in parallel. Revisions of a PR cancel outdated source and desktop runs. Releases test the exact candidate images and run the full applicable [platform checks](docs/TESTING.md#github-checks).

GitHub deletes merged PR branches automatically. If a combined PR replaces several others, check which changes landed, link the combined PR from each one it supersedes, then close those PRs and delete their branches.

PRs use squash merges. Dependabot opens weekday updates against `main`, including major versions, and rebases stale branches on its own schedule. A weekday workflow enables auto-merge for Dependabot PRs. GitHub waits for an up-to-date branch, source and media checks, and CodeQL. The workflow reads PR metadata and never runs dependency code with write access. Merged updates go into builds from `main`. Publishing a release requires separate approval.

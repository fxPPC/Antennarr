# Licences

Antennarr uses [GPL-3.0-or-later](../../LICENSE). The Go binary bundles the following notices.

| Component | Notices |
| --- | --- |
| Go standard library and toolchain | [Go licence](GOLANG.txt) and [patents](GOLANG-PATENTS.txt) |
| Go image libraries | [golang.org/x/image](GOLANG-X-TEXT.txt) shares the Go text libraries’ licence and copyright notice. |
| Go text libraries and Unicode data | [golang.org/x/text](GOLANG-X-TEXT.txt) and [Unicode CLDR](UNICODE-CLDR.txt) |
| SQLite Go driver | [modernc.org/sqlite BSD licence](modernc-sqlite-LICENSE) |
| SQLite dependencies, including golang.org/x/sys | [Upstream third-party notices](modernc-THIRD-PARTY.md). Paths in that inventory refer to the dependency. |

The Docker image uses Wolfi packages, including FFmpeg. APK metadata and the release’s software bill of materials record the versions, licences, and source references. Keep the matching recipes and sources with each release, and check the licence terms when a dependency changes. [Wolfi recipes and patches](https://github.com/wolfi-dev/os)

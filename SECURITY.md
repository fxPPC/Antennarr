# Security policy

## Report privately

Use [GitHub private vulnerability reporting](https://github.com/fxPPC/Antennarr/security/advisories/new). Do not disclose vulnerability details in public issues or discussions. Include the affected version, reproduction steps using synthetic data, impact, and any suggested fix. Never attach real credentials or backups.

Security fixes target the supported 1.2 series. The deprecated 1.1 series has one final fixes-only backport planned. The 1.0 series is unsupported. This volunteer project has no guaranteed response time. An automated scan or passing test suite is not an independent security audit. [Supported downloads](https://github.com/fxPPC/Antennarr/releases/latest)

## Run safely

Fresh login is **admin/admin**; change it before remote exposure. Keep tuner endpoints private. Use HTTPS for remote administration and configure only your actual reverse proxies as trusted. Use only accounts and streams you are authorised to access.

Imported pages are untrusted data: they must not execute code or bypass URL validation. Credentials are stored in restricted files/SQLite under `/data` without an encryption layer. Manual backups include secrets. Keep appdata on local storage with restricted permissions.

Do not post provider credentials, source URLs, Plex tokens, SSH keys, full backups, private server details, or unredacted diagnostic archives. Antennarr does not need a Docker socket or privileged mode.

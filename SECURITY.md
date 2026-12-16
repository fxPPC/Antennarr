# Security policy

## Report privately

Send the affected version, impact, steps to reproduce with test data, and any suggested fix through [GitHub’s private vulnerability reporting](https://github.com/fxPPC/Antennarr/security/advisories/new). Keep credentials, source URLs, Plex tokens, SSH keys, private server details, backups, and unredacted logs out of reports and public posts.

Maintenance focuses on the current stable 1.3 series. The 1.2 series may receive one or two bug-fix backports. The 1.0 and 1.1 series are no longer maintained. This is a volunteer project, so I can’t promise a response time. [What the automated tests cover](docs/TESTING.md)

## Run safely

- Change the initial `admin/admin` login before allowing remote access. Keep tuner ports private. Use HTTPS for remote administration and trust only the reverse proxies you run.
- Use accounts and streams you have permission to access. Treat imported pages as untrusted data. They must pass URL validation and must never execute code.
- Restrict access to local `/data` storage. Antennarr keeps credentials in files and SQLite without encryption. Full backups contain those credentials.
- Run the container without privileged mode or access to the Docker socket.

# macOS and Windows

Install the current stable 1.2 series. Choose the installer for your operating system from [the latest stable release](https://github.com/fxPPC/Antennarr/releases/latest). The Mac app runs on Apple silicon and Intel, and Windows Setup selects x64 or ARM64 automatically. Both include FFmpeg and FFprobe.

[Universal Mac disk image](https://github.com/fxPPC/Antennarr/releases/download/v1.2.3/antennarr-v1.2.3-macos-universal.dmg) · [Windows x64 and ARM64 installer](https://github.com/fxPPC/Antennarr/releases/download/v1.2.3/antennarr-v1.2.3-windows-universal-setup.exe)

To try 1.3, choose the Mac or Windows download from the [beta release](https://github.com/fxPPC/Antennarr/releases/tag/v1.3.0-beta.1). The installer opens the same data folder, so back up your stable installation before switching. The beta saves network changes under **Settings → Network** for the next restart. Use the firewall instructions on that page if your player cannot reach the tuner.

## Install and set up

- **Mac.** Open the disk image, drag **Antennarr** to **Applications**, eject the image, and open the app from Applications. Look for its menu bar icon.
- **Windows.** Run the installer and open **Antennarr** from Start. Its icon appears in the notification area, sometimes under hidden icons.

The Mac app is signed locally and hasn’t been notarised by Apple. The Windows installers are unsigned. Check your download against the SHA-256 checksum for that release. [1.2.3 checksums](https://github.com/fxPPC/Antennarr/releases/download/v1.2.3/SHA256SUMS)

Sign in to the web interface with `admin/admin` and change the password under **Admin**. Open **Status**, choose a tuner in the setup wizard, import your list, and copy the address into Plex. **Connect to Jellyfin** gives you the M3U playlist and XMLTV guide URLs.

The desktop menu shows active viewers and how many enabled channels have a working feed. **Settings** opens the web interface. **Start at Login** opens the app when you sign in. **Quit** stops the app and any active streams.

## Tuner ports and the firewall

The web interface opens at `http://127.0.0.1:39192`. The next six ports (39193–39198) serve tuners on your private network. Find their addresses under **Tuners**. To change all seven ports, set `ANTENNARR_PORT_RANGE` before launch or save a range such as `41000-41006` in `config/port-range` inside the data folder and restart. Existing installations keep their ports until you choose a range.

- **Windows.** Select the range in Setup. If your player runs on another computer, choose the private-network firewall option and approve the Windows prompt. It opens the six tuner ports to the local subnet on Private networks. Run Setup again if you change the range.
- **Mac.** Allow incoming connections for **Antennarr**. If you enable the firewall later, open **System Settings → Network → Firewall → Options**, add `/Applications/Antennarr.app`, and allow incoming connections. [Apple’s firewall settings](https://support.apple.com/guide/mac-help/change-firewall-settings-on-mac-mh34041/mac)

## Older systems and upgrades

The apps target macOS 13 or later and 64-bit Windows 10 or later. Use an OS release still receiving security updates. Native tests cover macOS 15 and 26 on Intel and Apple silicon, Windows 11 on ARM64, and Windows Server on x64. [Apple security releases](https://support.apple.com/en-us/100100) · [Microsoft’s supported Windows versions](https://learn.microsoft.com/en-us/windows/release-health/supported-versions-windows-client)

The data folders still have their beta names so updates find your tuners and settings.

- Mac — `~/Library/Application Support/Antennarr Beta`
- Windows — `%LOCALAPPDATA%\Antennarr Beta`

Make a full backup and quit Antennarr. Replace the Mac app in Applications or run the new Windows installer, then reopen the app. The app opens your existing data folder and upgrades older catalogues. Keep your pre-upgrade backup if you need to return to an earlier schema. [Upgrade and rollback](INSTALL.md#upgrade)

The app rotates `desktop.log` during use and keeps the previous file as `desktop.log.old`. At about 2 MiB it starts a new file. If the file is locked or the disk is full, it writes to stderr and retries while playback continues.

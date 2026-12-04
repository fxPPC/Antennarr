Antennarr @VERSION@ for desktop

This download includes FFmpeg and FFprobe.

Start
  @START@

  When the browser opens at http://127.0.0.1:39192, sign in with admin / admin
  and change the password under Admin. Choose a city and add your sources.

  Open the Antennarr menu to see viewers and channel coverage. Settings opens
  Admin. Start at Login runs the app when you sign in. Quit stops it.

Connect your tuner
  Copy the tuner address from the web interface into Plex Live TV & DVR.
  For Jellyfin, choose Connect to Jellyfin and add both the M3U tuner and
  XMLTV guide under Dashboard → Live TV.
  On a fresh install, port 39192 opens the local web interface. The next six
  ports (39193–39198) serve tuners on your private network.
  @FIREWALL@

  To change the range, set ANTENNARR_PORT_RANGE or save a range such as
  41000-41006 in config/port-range in the data folder, then restart. Upgrades
  keep the original addresses unless you change them.

Data and updates
  The launcher saves settings, accounts, rosters, and desktop.log in this folder.
  @DATA@

  To use another writable folder, set ANTENNARR_DATA before launch. Upgrades
  keep the beta folder name. Give each installation its own data folder.

  Download a full backup from Admin before upgrading and keep it private.
  Quit Antennarr, replace the old app, and reopen it. If you move the app,
  turn off Start at Login first and turn it on again from the new copy.

Troubleshooting
  The launcher rotates desktop.log at about 2 MiB and keeps desktop.log.old.
  If it can’t write the log, it uses stderr and retries.

  If the app won’t start, check desktop.log and whether another instance is
  using the ports. If FFmpeg or FFprobe is missing, reinstall the app. To use
  your own compatible tools, set ANTENNARR_FFMPEG to the full path to ffmpeg
  (ffmpeg.exe on Windows), and keep ffprobe in the same directory.
  For foreground automation, set ANTENNARR_HEADLESS=1.
  @CLI@

Source, licences, and build instructions
  https://github.com/fxPPC/Antennarr/tree/@VERSION@
  See LICENSE, licenses/, and the bundled media licences and corresponding source.

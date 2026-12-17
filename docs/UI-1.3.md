# Antennarr 1.3 interface map

| Earlier control | Destination |
| --- | --- |
| First-run tuner, Autofeed or manual URL import, and Plex or Jellyfin setup | Overview setup wizard. Settings → Login & backups opens it again. |
| Outgoing feed controls, viewers, backup state, switch timing | Overview on-air cards and Playback and background diagnostics. |
| Roster coverage, queue stages, pacing, next work, operational warnings | Overview channel health and Playback and background diagnostics. |
| Provider data totals and [hourly guide bandwidth](images/guide-bandwidth.png) | Sources → Accounts → Upstream data received. |
| Manual account import and MAC playlist refresh | Sources → Import list or the selected source account. |
| Account and stream search, unknown/unchecked accounts, queue removal | Sources → Accounts and Queue and maintenance. Channel match search is in Tuners. |
| Tuner presets, enable/disable, removal, quality preference, player addresses | Tuners, inside each tuner or the tuner list. |
| Programme matching, guide location/stations, guide source preferences and refresh | Tuners → Guide, or a channel’s guide detail. |
| Channel editing, aliases/exclusions, roster policy/mappings and lineup files | Tuners → Lineup, with bulk actions scoped to the selected tuner. |
| Recent work, account checks and replacements | Activity. Live background tasks remain visible under Overview diagnostics. |
| Thresholds, background checking, global playback settings and ports | Settings → Strike rules, Scanning, Playback and Network. |
| Login, logs, system information, full backup/restore and reset | Settings → Login & backups. |

The setup wizard, tuner URLs, account IDs and channel IDs continue to use the same underlying application state. The new appearance selection is local to the browser.

On the wizard’s **Add a source** step, choose **Use Autofeed** to configure Redlisten or **Skip Autofeed and enter URLs manually** to paste list URLs. The wizard can continue once either method saves an account. While Autofeed checks for lists, you can switch to manual import.

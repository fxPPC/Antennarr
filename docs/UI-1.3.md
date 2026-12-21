# Antennarr 1.3 interface map

| Earlier control | Destination |
| --- | --- |
| First-run tuner, Autofeed or manual URL import, and Plex or Jellyfin setup | Overview setup wizard. Settings → Login & backups opens it again. |
| Viewers and playback controls | [Overview](images/live-overview.png) → select a tuner. Each on-air card shows the viewer count and **Stop playback**. |
| Primary and backup accounts | Overview → Account activity. Tuners → Lineup shows the backup status for each channel. |
| Time to first output and last switch gap | The [monitor API](API.md#administration) reports `first_output_ms` and `switch_gap_ms` for each live channel. |
| Roster coverage and warnings | Overview → Channel health and Needs attention. |
| Live tasks, queue progress, and upcoming checks | Overview → Background work and Up next. |
| [Playback totals and verification age](images/monitor-overview.png) | Overview → Account activity shows counts since restart. Open Background work → Queue and check progress for the oldest verification and the count at least 24 hours old. [Monitor fields](API.md#roster-verification-and-playback-totals) |
| Provider data totals and [hourly guide bandwidth](images/guide-bandwidth.png) | Sources → Accounts → Upstream data received. |
| Manual account import and MAC playlist refresh | Sources → Import list or the selected source account. |
| Account and stream search, unknown/unchecked accounts, queue removal | Sources → Accounts and Queue and maintenance. Channel match search is in Tuners. |
| Tuner presets, enable/disable, removal, quality preference, player addresses | Tuners, inside each tuner or the tuner list. |
| Maintain XMLTV guides for all tuners | Overview → setup wizard → Choose a tuner, or Settings → Guides. |
| Maintain programme guides for one tuner | Tuners → select a tuner → Tuner settings. |
| Programme matching, guide location/stations, guide source preferences and refresh | Tuners → Guide, or a channel’s guide detail. |
| Channel editing, aliases/exclusions, roster policy/mappings and lineup files | Tuners → Lineup, with bulk actions scoped to the selected tuner. |
| Playback changes, checks, capacity strikes, retirements, and imports | [Activity](images/activity.png) → filter by tuner, event type, or time, or search the event history. |
| Thresholds, background checking, global playback settings and ports | Settings → Strike rules, Scanning, Playback and Network. |
| Login, logs, system information, full backup/restore and reset | Settings → Login & backups. |

The setup wizard, tuner URLs, account IDs and channel IDs continue to use the same underlying application state. The new appearance selection is local to the browser.

Under **Sources → Accounts → Upstream data received**, the hourly meter, feed details, and **Programme guides** row appear only when at least one enabled tuner maintains guides. [With guides off](images/guides-off.png), the provider total still includes any guide downloads since the last restart.

On the first screen, [choose a tuner and decide whether to maintain XMLTV guides](images/setup-xmltv.png). Choose **No, save data** if you rely on Plex’s own guide. Choose **Yes, keep listings up to date** if any player needs Antennarr’s listings. Regular guide downloads can use a lot of data.

**Next** saves the choice for all tuners before you add sources. **Back** shows the saved choice. **Skip for now** leaves the current guide setting unchanged. You can change it later under **Settings → Guides**.

On the wizard’s **Add a source** step, choose **Use Autofeed** to configure Redlisten or **Skip Autofeed and enter URLs manually** to paste list URLs. The wizard can continue once either method saves an account. While Autofeed checks for lists, you can switch to manual import.

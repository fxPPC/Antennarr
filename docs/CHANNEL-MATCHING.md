# Channel matching

Plex keeps the channel number, name, and ID you set for each tuner. Those stay the same when a feed changes. Antennarr matches the **whole service name** after accounting for case, punctuation, Unicode, country labels, quality suffixes, and known name changes. For example, CNN and CNN International are separate services.

## Names, aliases, and exclusions

Enter other provider names as aliases. Prefix a word or phrase with `-` to exclude it. A space after the minus is optional. Exclusions ignore case and apply to names and TVG (guide) IDs. For example, `-pacific` excludes `CinemaxPacific.us`, while `-west` leaves `STARZEncoreWesterns.us` eligible. Add `-west` yourself if you want to exclude western feeds.

A dotted guide-ID suffix such as `.in` identifies a country. Words such as “in” and “and” in a display name stay part of the name. The matcher ignores decorations such as `VIP` and `[BK]`, skips category headings like `##### TENNIS #####`, and applies UHD eligibility separately.

A recognised guide ID can rule out a misleading name even if the other service is absent from your lineup. For example, a feed named NBC with the ID `cnbc.us` stays unassigned. Opaque numeric or unfamiliar IDs don’t establish a conflict. A learned ID can add an alias, but an ID shared by several channels can’t decide a match.

## What gets rematched

Ambiguous feeds stay unassigned. Imports recheck new or changed metadata. Editing a channel rule rechecks the affected feeds against all selected channels. Changing a channel number leaves matching alone. A matching-engine update rechecks saved feeds once and keeps the channel definitions and verification history.

Manual enabled and disabled assignments survive rematching unless an exclusion, required station, or recognised identity conflict rules out an enabled feed. Removing an incompatible feed adds no failure strikes and keeps the account. Primary and backup feeds must meet the same rules.

## City presets

A fresh 1.1 installation starts empty. Choose a city under **Tuners**. The older 1.0 series included an editable US lineup. Updating the app keeps your saved channels. Add missing channels individually, or use **Reset this tuner to its preset** to replace its lineup, discard custom rules and channels, and rebuild its rosters. The runtime preset defines the channels. [Cities and Plex guides](MULTI-TUNER.md)

- **New York.** CBS (002/WCBS), NBC (004/WNBC), FOX (005/WNYW), ABC (007/WABC), MyNetworkTV (009/WWOR), The CW (011/WPIX), and PBS (013/WNET) require the local station identity. `US NBC HD` with `nbcwnbc.us` qualifies. A generic NBC or New York label alone, `cnbc.us`, or conflicting KNBC metadata fails. Rules exclude related news, sports, children’s services, and explicitly western feeds.
- **City and country rules.** Presets added from 1.1 beta 2 use the optional `@guide` alias rule. The name, country field, or guide ID must identify the country. A supplied guide ID must also match the service or an alias. Without a guide ID, a matching service and country label suffice. Lineup exports retain this rule.
- **Buenos Aires and Bogotá.** `AR` can also mean Arabic. An Argentine feed needs `ARG` or `Argentina` in the name, Argentina in the country field, or an ID ending in `.ar`. On upgrade, the Argentine `@guide` rule removes incompatible assignments, including manual ones. Bogotá distinguishes Caracol Televisión, Canal Uno, Canal RCN, and RCN Novelas.
- **Brussels and Zürich.** Brussels accepts French- and Dutch-language Belgian services. Zürich includes Swiss services in German, French, and Italian. The ambiguous `SW` label needs a matching `.ch` guide ID for Zürich.

Use **Required station ID** on any channel to require a station in the feed name or guide ID. Names use whole tokens. IDs can combine network and station names. Country rules and exclusions still apply. Exports and full backups preserve the field.

Check the picture and local guide before relying on a channel for recordings. A provider can mislabel a feed or show a holding screen. A station with no qualifying feed can have an empty roster.

## Multiple markets

Each tuner has its own rules and rosters. A bare Discovery label can’t distinguish US from UK when both markets are saved, even if one tuner is disabled. Reference identities can reject contradictory IDs for a sister service you’ve removed. Manual mappings follow the same country, station, and exclusion rules. [London matching examples](UK-LONDON.md)

New tuners inherit the installation’s roster target, source preference, and startup race settings. For presets added after 1.1 beta 1, each channel appeared in at least eight distinct provider catalogues during testing. Repeat listings and resolutions in one catalogue counted once. A feed joins the roster only after a stream check.

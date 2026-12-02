package catalog

import (
	"context"
	"encoding/json"
	"net/url"
	"path"
	"strconv"
	"strings"

	"antennarr/internal/ingest"
)

// GuideRoster contains only verified roster associations. Account secrets are
// opened separately for the account actually selected for an XMLTV request.
type GuideRoster struct {
	ChannelID, Station, Provider, Kind, Name, StreamNumber, PlaylistGuide string
	StreamID                                                              int64
	Account                                                               int64
	Limit                                                                 int
}

func (s *Store) GuideRosters(ctx context.Context) ([]GuideRoster, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT r.channel_id,s.tvg_id,a.provider,a.kind,a.id,max(0,a.connection_limit-a.external_connections),s.name,s.id,CASE WHEN a.kind='xtream' AND json_valid(CAST(s.secret AS TEXT)) THEN coalesce(json_extract(CAST(s.secret AS TEXT),'$.URL'),'') ELSE '' END,
 CASE WHEN json_valid(CAST(s.secret AS TEXT)) THEN coalesce(json_extract(CAST(s.secret AS TEXT),'$.GuideURL'),'') ELSE '' END
 FROM roster r JOIN streams s ON s.id=r.stream_id JOIN accounts a ON a.id=r.account_id
 JOIN active_channels c ON c.id=r.channel_id AND s.account_id=r.account_id
 WHERE c.enabled=1 AND s.enabled=1 AND a.state NOT IN ('inactive','retired','manually_blocked')
 ORDER BY max(0,a.connection_limit-a.external_connections) DESC,a.id,r.channel_id,s.tvg_id`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var list []GuideRoster
	for rows.Next() {
		var g GuideRoster
		var raw string
		if e = rows.Scan(&g.ChannelID, &g.Station, &g.Provider, &g.Kind, &g.Account, &g.Limit, &g.Name, &g.StreamID, &raw, &g.PlaylistGuide); e != nil {
			return nil, e
		}
		// Request station listings only for a numeric stream actually present in
		// the subscribed catalogue. Never use the media URL as an API destination.
		if u, err := url.Parse(raw); err == nil && strings.Contains(u.Path, "/live/") {
			file := path.Base(u.Path)
			number := strings.TrimSuffix(file, path.Ext(file))
			if n, err := strconv.ParseUint(number, 10, 63); err == nil && n > 0 {
				g.StreamNumber = number
			}
		}
		list = append(list, g)
	}
	return list, rows.Err()
}

// GuideSubscription rechecks the membership immediately before a per-stream
// guide request. A refresh may have been pre-empted while an operator removed
// an account, revoked a source, or reassigned a channel.
func (s *Store) GuideSubscription(ctx context.Context, roster GuideRoster) (ingest.Entry, error) {
	var entry ingest.Entry
	var secret []byte
	err := s.DB.QueryRowContext(ctx, `SELECT a.secret FROM roster r
        JOIN accounts a ON a.id=r.account_id JOIN streams s ON s.id=r.stream_id AND s.account_id=a.id
        JOIN active_channels c ON c.id=r.channel_id WHERE r.channel_id=? AND r.stream_id=? AND r.account_id=?
        AND c.enabled=1 AND s.enabled=1 AND a.kind='xtream' AND a.state NOT IN ('inactive','retired','manually_blocked')`, roster.ChannelID, roster.StreamID, roster.Account).Scan(&secret)
	if err == nil {
		err = json.Unmarshal(secret, &entry)
	}
	return entry, err
}

// GuideAllowed applies the same explicit market, station and timeshift
// exclusions used when choosing streams. An opaque upstream ID alone adds no
// regional evidence; the verified roster association supplies the nomination.
func GuideAllowed(ch Channel, id, name string) bool {
	m := compileChannel(ch)
	label := sourceLabelWithID(name, "", id)
	country := regionCountry(ch.Region)
	if country != "" && ((label.guide.country != "" && country != label.guide.country) || (label.country != "" && country != label.country)) {
		return false
	}
	stationMatches := m.stationMatches(label) || (ch.Station != "" && strings.EqualFold(ch.Station, id) && m.nameMatches(label))
	if !stationMatches || m.excludes(label) || guideConflict([]channelMatcher{m}, m, label) {
		return false
	}
	// Some XMLTV guides identify a delay only in the display name.
	display := sourceLabelWithID(name, "", name)
	return !guideConflict([]channelMatcher{m}, m, display)
}

// CrossRosterGuide requires positive identity and market evidence before
// assigning a station found through another channel's subscribed account.
func CrossRosterGuide(ch Channel, id, name string) bool {
	if !GuideAllowed(ch, id, name) {
		return false
	}
	m := compileChannel(ch)
	label := sourceLabelWithID(name, "", id)
	if !m.nameMatches(label) && !m.identifiesGuide(label.guide) && !(ch.Station != "" && m.stationEvidence(label.key)) {
		return false
	}
	return regionCountry(ch.Region) == "" || ch.Station != "" || label.country != "" || label.guide.country != ""
}

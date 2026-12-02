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

// GuideRoster identifies a rostered source or a recently verified, mapped
// alternative. Credentials are only opened for the subscription being used.
type GuideRoster struct {
	MappedOnly                                                            bool
	ChannelID, Station, Provider, Kind, Name, StreamNumber, PlaylistGuide string
	StreamID                                                              int64
	Account                                                               int64
	Limit                                                                 int
}

// In addition to rostered streams, a guide can consult an enabled mapping
// recently decoded on a current, checked subscription that is already in use.
const recentGuideMapping = `m.enabled=1 AND s.enabled=1 AND s.state='healthy'
 AND s.last_success>=unixepoch()-7*86400 AND a.kind='xtream' AND a.state='healthy'
 AND a.catalogue_checked>0 AND a.last_check>=unixepoch()-7*86400
 AND (a.expires=0 OR a.expires>unixepoch())`

const confirmedGuideMapping = recentGuideMapping + `
 AND a.id IN (SELECT live.account_id FROM roster live JOIN active_channels enabled ON enabled.id=live.channel_id WHERE enabled.enabled=1)`

type GuideStationHint struct {
	ChannelID, Provider, Station, Name string
}

// These are identity hints only. No URL, credentials, or stream IDs from an
// off-roster subscription are returned or used to contact it.
func (s *Store) GuideStationHints(ctx context.Context) ([]GuideStationHint, error) {
	rows, err := s.DB.QueryContext(ctx, `WITH recent AS (
	  SELECT m.channel_id,a.provider,s.tvg_id,s.name,max(s.last_success) AS last_seen
	  FROM mappings m JOIN streams s ON s.id=m.stream_id JOIN accounts a ON a.id=s.account_id
	  JOIN active_channels c ON c.id=m.channel_id
	  WHERE c.enabled=1 AND length(trim(s.tvg_id)) BETWEEN 1 AND 256 AND `+recentGuideMapping+`
	  GROUP BY m.channel_id,a.provider,s.tvg_id,s.name
	), ranked AS (
	  SELECT *,row_number() OVER (PARTITION BY channel_id,provider ORDER BY last_seen DESC,tvg_id,name) AS position FROM recent
	) SELECT channel_id,provider,tvg_id,name FROM ranked WHERE position<=8`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hints []GuideStationHint
	for rows.Next() {
		var h GuideStationHint
		if err := rows.Scan(&h.ChannelID, &h.Provider, &h.Station, &h.Name); err != nil {
			return nil, err
		}
		hints = append(hints, h)
	}
	return hints, rows.Err()
}

func (s *Store) GuideRosters(ctx context.Context) ([]GuideRoster, error) {
	rows, e := s.DB.QueryContext(ctx, `WITH per_account AS (
    SELECT m.channel_id,s.id AS stream_id,a.id AS account_id,s.last_success,
           row_number() OVER (PARTITION BY m.channel_id,a.id ORDER BY s.last_success DESC,s.id) AS preference
    FROM mappings m JOIN streams s ON s.id=m.stream_id JOIN accounts a ON a.id=s.account_id
    JOIN active_channels c ON c.id=m.channel_id WHERE c.enabled=1 AND `+confirmedGuideMapping+`
    AND NOT EXISTS (SELECT 1 FROM roster current WHERE current.channel_id=m.channel_id AND current.account_id=a.id)
 ), per_channel AS (
    SELECT channel_id,stream_id,account_id,row_number() OVER (PARTITION BY channel_id ORDER BY last_success DESC,account_id) AS position
    FROM per_account WHERE preference=1
 ), sources AS (
    SELECT channel_id,stream_id,account_id,0 AS mapped_only FROM roster UNION ALL
    SELECT channel_id,stream_id,account_id,1 FROM per_channel WHERE position<=3
 ) SELECT r.mapped_only,r.channel_id,s.tvg_id,a.provider,a.kind,a.id,max(0,a.connection_limit-a.external_connections),s.name,s.id,CASE WHEN a.kind='xtream' AND json_valid(CAST(s.secret AS TEXT)) THEN coalesce(json_extract(CAST(s.secret AS TEXT),'$.URL'),'') ELSE '' END,
 CASE WHEN json_valid(CAST(s.secret AS TEXT)) THEN coalesce(json_extract(CAST(s.secret AS TEXT),'$.GuideURL'),'') ELSE '' END
 FROM sources r JOIN streams s ON s.id=r.stream_id JOIN accounts a ON a.id=r.account_id
 JOIN active_channels c ON c.id=r.channel_id AND s.account_id=r.account_id
 WHERE c.enabled=1 AND s.enabled=1 AND s.state NOT IN ('retired','manually_blocked','portal_unsubscribed') AND a.state NOT IN ('inactive','retired','manually_blocked')
 AND (a.expires=0 OR a.expires>unixepoch()) ORDER BY r.mapped_only,max(0,a.connection_limit-a.external_connections) DESC,a.id,r.channel_id,s.tvg_id`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var list []GuideRoster
	for rows.Next() {
		var g GuideRoster
		var raw string
		if e = rows.Scan(&g.MappedOnly, &g.ChannelID, &g.Station, &g.Provider, &g.Kind, &g.Account, &g.Limit, &g.Name, &g.StreamID, &raw, &g.PlaylistGuide); e != nil {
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

// GuideSubscription rechecks the exact source, credentials, and capacity before
// a queued guide request. Playback may have interrupted refresh while the
// subscription changed or the operator withdrew its channel.
type GuideSubscription struct {
	Account    ingest.Entry
	Advertised string
	Limit      int
}

func (s *Store) GuideSubscription(ctx context.Context, roster GuideRoster) (GuideSubscription, error) {
	var access GuideSubscription
	var kind string
	var secret []byte
	const fields = `SELECT a.kind, a.secret, max(0,a.connection_limit-a.external_connections),
       CASE WHEN json_valid(CAST(s.secret AS TEXT)) THEN coalesce(json_extract(CAST(s.secret AS TEXT),'$.GuideURL'),'') ELSE '' END `
	query := fields + `FROM roster r JOIN accounts a ON a.id=r.account_id JOIN streams s ON s.id=r.stream_id AND s.account_id=a.id
        JOIN active_channels c ON c.id=r.channel_id WHERE r.channel_id=? AND r.stream_id=? AND r.account_id=?
        AND c.enabled=1 AND s.enabled=1 AND s.state NOT IN ('retired','manually_blocked','portal_unsubscribed')
        AND a.state NOT IN ('inactive','retired','manually_blocked') AND (a.expires=0 OR a.expires>unixepoch())`
	if roster.MappedOnly {
		query = fields + `FROM mappings m JOIN streams s ON s.id=m.stream_id JOIN accounts a ON a.id=s.account_id
        JOIN active_channels c ON c.id=m.channel_id WHERE c.enabled=1 AND m.channel_id=? AND m.stream_id=? AND a.id=? AND ` + confirmedGuideMapping
	}
	err := s.DB.QueryRowContext(ctx, query, roster.ChannelID, roster.StreamID, roster.Account).Scan(&kind, &secret, &access.Limit, &access.Advertised)
	if err != nil {
		return access, err
	}
	switch kind {
	case "xtream":
		err = json.Unmarshal(secret, &access.Account)
	case "portal":
		var portal ingest.PortalAccount
		err = json.Unmarshal(secret, &portal)
		access.Advertised = portal.XMLTV()
	}
	return access, err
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

// PortableGuideID requires the station ID itself to identify this service
// and its market, independent of any display name supplied with a feed.
func PortableGuideID(ch Channel, id string) bool {
	return sourceLabelWithID(id, "", id).guide.country != "" && CrossRosterGuide(ch, id, id)
}

// ConfiguredCallsignIDs are guide IDs for a US station explicitly assigned to
// the output. Providers use either the callsign or a network alias plus callsign.
func ConfiguredCallsignIDs(ch Channel) []string {
	call := strings.ToLower(ch.Station)
	if regionCountry(ch.Region) != "us" || !broadcastCallsign.MatchString(call) {
		return nil
	}
	ids := []string{call + ".us"}
	for alias := range compileChannel(ch).guideKeys {
		if strings.Contains(alias, call) {
			continue
		}
		ids = append(ids, alias+call+".us", call+alias+".us")
	}
	return ids
}

// GuideDisplayKey removes the same country and transport labels as catalogue
// matching. The key only nominates a station. CrossRosterGuide checks its
// identity, country, and feed variant before it can supply programmes.
func GuideDisplayKey(name string) string {
	key, _ := channelKey(name, "")
	return key
}

// GuideDisplayMatches requires a country-qualified guide ID for a decorated
// display name. Numeric IDs on another subscription are provider-local.
func GuideDisplayMatches(ch Channel, id, name string) bool {
	key, country := guideKey(id)
	return country != "" && country == regionCountry(ch.Region) &&
		strings.Trim(key, "0123456789 ") != "" && CrossRosterGuide(ch, id, name)
}

// A secondary label on a confirmed station can lose a brand's '+' sign.
// A bare spelling cannot nominate a station or override a separate service.
func GuideDisplayAbbreviation(ch Channel, id, name string) bool {
	brand, plus := strings.CutSuffix(ch.Name, "+")
	if !plus || brand == "" {
		return false
	}
	key, country := guideKey(id)
	base := GuideDisplayKey(brand)
	if country == "" || country != regionCountry(ch.Region) || (key != base && key != base+"1") {
		return false
	}
	label := sourceLabelWithID(name, "", id)
	if !GuideAllowed(ch, id, name) {
		return false
	}
	for _, other := range referenceGuideMatchers() {
		if !strings.EqualFold(other.channel.Name, ch.Name) && regionCountry(other.channel.Region) == country && other.nameMatches(label) {
			return false
		}
	}
	return true
}

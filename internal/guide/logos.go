package guide

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"fmt"

	"antennarr/internal/catalog"
	"antennarr/internal/ingest"
)

// XMLTV permits several icons. Retain only the first usable channel image,
// regardless of how many variants the provider includes.
type channelIcon string

func (icon *channelIcon) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	if *icon == "" {
		*icon = channelIcon(ingest.LogoURL(attribute(start, "src")))
	}
	return d.Skip()
}

// This record is private to the guide snapshot. Its URL can contain a signed
// query and must stay out of the guide summaries and candidate search index.
type stationLogo struct {
	URL     string `json:"url"`
	Match   string `json:"match"`
	Station string `json:"station"`
}

// Label and alias edits can change automatic matches while the previous
// schedule is still cached. Renumbering cannot. A pin explicitly selects a
// station independently of the automatic matching rules.
func logoMatch(ch catalog.Channel, pin string) string {
	if pin != "" {
		return pin
	}
	rules, _ := json.Marshal([]any{ch.Name, ch.Region, ch.Station, ch.Aliases})
	return fmt.Sprintf("%x", sha256.Sum256(rules))
}

// Candidates have already passed the guide's station and market checks and
// are sorted by persistent station ID. Skip ambiguous origins unless pinned.
func chooseLogo(candidates []Candidate, c *channelInput) *stationLogo {
	counts := make(map[string]int)
	for _, v := range candidates {
		counts[v.Source]++
	}
	for _, v := range candidates {
		if v.logo == "" || (c.pin != "" && v.ID != c.pin) || (c.pin == "" && counts[v.Source] != 1) {
			continue
		}
		return &stationLogo{URL: v.logo, Match: logoMatch(c.ch, c.pin), Station: v.ID}
	}
	return nil
}

// LogoCandidates reads the latest matched XMLTV artwork for enabled outputs.
// It does not fetch guides or images. Callers must keep these URLs private.
func (s *Service) LogoCandidates(ctx context.Context) (map[string]string, error) {
	out := make(map[string]string)
	if s.isDisabled() {
		return out, nil
	}
	rows, err := s.store.DB.QueryContext(ctx, `SELECT c.id,c.name,c.region,c.aliases,
		coalesce((SELECT value FROM settings WHERE name='channel_station:'||c.id),''),
		g.pin,g.snapshot->>'$.logo.match',g.snapshot->>'$.logo.url'
		FROM guide_channels g JOIN active_channels c ON c.id=g.channel_id
		JOIN output_profiles p ON p.id=c.profile_id
		WHERE c.enabled=1 AND coalesce(json_extract(p.extensions,'$.guides_disabled'),0)=0
		AND json_type(g.snapshot,'$.logo')='object'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ch catalog.Channel
		var aliases, pin, match, raw string
		if err := rows.Scan(&ch.ID, &ch.Name, &ch.Region, &aliases, &ch.Station, &pin, &match, &raw); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(aliases), &ch.Aliases) != nil || match != logoMatch(ch, pin) {
			continue
		}
		if url := ingest.LogoURL(raw); url != "" {
			out[ch.ID] = url
		}
	}
	return out, rows.Err()
}

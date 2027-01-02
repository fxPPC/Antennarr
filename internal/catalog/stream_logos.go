package catalog

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"sort"
	"strings"

	"modernc.org/sqlite"

	"antennarr/internal/ingest"
)

// Only the private catalogue holds the provider URL, which may be signed.
// Keep artwork separate from stream identity, account secrets and playback.
func saveStreamLogo(tx *sql.Tx, stream int64, raw string) error {
	logo := ingest.LogoURL(raw)
	if logo == "" {
		res, err := tx.Exec("DELETE FROM stream_logos WHERE stream_id=?", stream)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		// The cached URL may predate the most recent link. Retire the
		// image only when no eligible mapping still supplies that image.
		_, err = tx.Exec(`DELETE FROM channel_logos AS l WHERE custom=0 AND source LIKE 'stream:%'
			AND channel_id IN (SELECT channel_id FROM mappings WHERE stream_id=?)
			AND NOT `+mappedStreamLogo, stream)
		return err
	}
	_, err := tx.Exec(`INSERT INTO stream_logos(stream_id,url) VALUES(?,?)
		ON CONFLICT(stream_id) DO UPDATE SET url=excluded.url WHERE url<>excluded.url`, stream, logo)
	return err
}

// A provider's numeric stream ID is not a station identifier. Prefer an
// explicit TVG identity, falling back to the label when either feed omits it.
func sameLogoStation(name, tvg, region string, entry ingest.Entry) bool {
	if region != "" && entry.Region != "" && !strings.EqualFold(region, entry.Region) {
		return false
	}
	if tvg != "" && entry.TVGID != "" {
		return strings.EqualFold(tvg, entry.TVGID)
	}
	return name != "" && strings.EqualFold(name, entry.Name)
}

// RefreshStreamLogos covers saved Xtream streams even when their channel's
// roster is full and RelevantEntries skips them. Never admit extra streams
// or change a playback mapping just to refresh the artwork.
func (s *Store) RefreshStreamLogos(ctx context.Context, account int64, entries []ingest.Entry) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT s.identity,s.id,s.name,s.tvg_id,s.region,coalesce(l.url,'') FROM streams s
		LEFT JOIN stream_logos l ON l.stream_id=s.id
		WHERE s.account_id=? AND s.enabled=1 AND s.state NOT IN ('retired','manually_blocked')`, account)
	if err != nil {
		return err
	}
	defer rows.Close()
	type logo struct {
		id                               int64
		name, tvg, region, url, previous string
	}
	saved := make(map[string]logo)
	for rows.Next() {
		var identity string
		var old logo
		if err := rows.Scan(&identity, &old.id, &old.name, &old.tvg, &old.region, &old.url); err != nil {
			return err
		}
		saved[identity] = old
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var changed []logo
	for _, entry := range entries {
		if len(saved) == 0 {
			break
		}
		// A missing Xtream icon must not erase an imported playlist logo.
		if entry.LogoURL == "" {
			continue
		}
		identity := s.streamIdentity(entry)
		if old, ok := saved[identity]; ok {
			delete(saved, identity)
			// Xtream can recycle a numeric stream ID for another station.
			// Never associate its new picture with the previous mapping.
			if raw := ingest.LogoURL(entry.LogoURL); raw != "" && raw != old.url && sameLogoStation(old.name, old.tvg, old.region, entry) {
				old.previous, old.url = old.url, raw
				changed = append(changed, old)
			}
		}
	}
	// As with catalogue imports, give health writes a turn between batches.
	for start := 0; start < len(changed); start += 100 {
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		for _, ch := range changed[start:min(start+100, len(changed))] {
			// Revalidate the station in case a playlist was imported since
			// we took the snapshot. A refresh must not resurrect a removed ID.
			_, err := tx.ExecContext(ctx, `INSERT INTO stream_logos(stream_id,url)
				SELECT id,? FROM streams WHERE id=? AND account_id=? AND name=? AND tvg_id=? AND region=?
				AND enabled=1 AND state NOT IN ('retired','manually_blocked')
				AND coalesce((SELECT url FROM stream_logos WHERE stream_id=streams.id),'')=?
				ON CONFLICT(stream_id) DO UPDATE SET url=excluded.url`,
				ch.url, ch.id, account, ch.name, ch.tvg, ch.region, ch.previous)
			if err != nil {
				tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Keep the selection, dispatch, cache write, and serving paths in agreement.
// Account and mapping changes can occur without touching the image cache.
const streamLogoLinks = ` FROM mappings m
	JOIN stream_logos hint ON hint.stream_id=m.stream_id
	JOIN streams s ON s.id=m.stream_id
	JOIN accounts a ON a.id=s.account_id `

const eligibleMapping = `m.enabled=1 AND s.enabled=1
	AND s.state NOT IN ('manually_blocked','retired','portal_unsubscribed')
	AND a.state NOT IN ('inactive','manually_blocked','retired','needs_playlist')
	AND (a.expires=0 OR a.expires>unixepoch())`

func init() {
	// Match the stored URL fingerprint without copying signed URLs into the
	// image cache. Register only in the application, not in persisted views
	// used by earlier versions during rollback.
	sqlite.MustRegisterDeterministicScalarFunction("stream_logo_source", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		raw, _ := args[0].(string)
		return logoSource(raw, false), nil
	})
}

// StreamLogoOptions prefers channel-specific images over possible placeholders
// shared by several channels in one tuner. Within each group retain roster,
// verified mapping, then stream ID order. Never discard a shared fallback.
func (s *Store) StreamLogoOptions(ctx context.Context) (map[string][]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT m.channel_id,hint.url,c.profile_id`+streamLogoLinks+`
		JOIN active_channels c ON c.id=m.channel_id
		LEFT JOIN roster r ON r.channel_id=m.channel_id AND r.stream_id=m.stream_id
		WHERE c.enabled=1 AND `+eligibleMapping+`
		ORDER BY m.channel_id,r.stream_id IS NOT NULL DESC,s.state='healthy' DESC,s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]string)
	type option struct{ profile, url string }
	uses := make(map[option]int)
	profiles := make(map[string]string)
	seen := make(map[string]bool)
	var previous string
	for rows.Next() {
		var id, logo, profile string
		if err := rows.Scan(&id, &logo, &profile); err != nil {
			return nil, err
		}
		if id != previous {
			clear(seen)
			profiles[id] = profile
			previous = id
		}
		if !seen[logo] {
			uses[option{profile, logo}]++
			out[id] = append(out[id], logo)
			seen[logo] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id, choices := range out {
		if len(choices) < 2 {
			continue
		}
		profile := profiles[id]
		sort.SliceStable(choices, func(i, j int) bool {
			return uses[option{profile, choices[i]}] == 1 && uses[option{profile, choices[j]}] > 1
		})
	}
	return out, nil
}

func (s *Store) StreamLogoCandidates(ctx context.Context) (map[string]string, error) {
	options, err := s.StreamLogoOptions(ctx)
	if err != nil {
		return nil, err
	}
	best := make(map[string]string, len(options))
	for id, urls := range options {
		best[id] = urls[0]
	}
	return best, nil
}

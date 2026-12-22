package catalog

import (
	"context"
	"database/sql"

	"antennarr/internal/ingest"
)

// Only the private catalogue holds the provider URL, which may be signed.
// Keep artwork separate from stream identity, account secrets and playback.
func saveStreamLogo(tx *sql.Tx, stream int64, raw string) error {
	logo := ingest.LogoURL(raw)
	if logo == "" {
		var previous string
		err := tx.QueryRow("DELETE FROM stream_logos WHERE stream_id=? RETURNING url", stream).Scan(&previous)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		// Retire only images from the removed URL. Another mapped feed
		// can still supply the same logo, and custom uploads always win.
		_, err = tx.Exec(`DELETE FROM channel_logos WHERE custom=0 AND source=?
			AND channel_id IN (SELECT channel_id FROM mappings WHERE stream_id=?)
			AND NOT EXISTS (SELECT 1 FROM mappings m JOIN stream_logos l ON l.stream_id=m.stream_id
				WHERE m.channel_id=channel_logos.channel_id AND m.enabled=1 AND l.url=?)`,
			logoSource(previous, false), stream, previous)
		return err
	}
	_, err := tx.Exec(`INSERT INTO stream_logos(stream_id,url) VALUES(?,?)
		ON CONFLICT(stream_id) DO UPDATE SET url=excluded.url WHERE url<>excluded.url`, stream, logo)
	return err
}

// RefreshStreamLogos covers saved Xtream streams even when their channel's
// roster is full and RelevantEntries skips them. Never admit extra streams
// or change a playback mapping just to refresh the artwork.
func (s *Store) RefreshStreamLogos(ctx context.Context, account int64, entries []ingest.Entry) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT s.identity,s.id,coalesce(l.url,'') FROM streams s
		LEFT JOIN stream_logos l ON l.stream_id=s.id
		WHERE s.account_id=? AND s.enabled=1 AND s.state NOT IN ('retired','manually_blocked')`, account)
	if err != nil {
		return err
	}
	defer rows.Close()
	type logo struct {
		id  int64
		url string
	}
	saved := make(map[string]logo)
	for rows.Next() {
		var identity string
		var old logo
		if err := rows.Scan(&identity, &old.id, &old.url); err != nil {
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
			if entry.LogoURL != old.url {
				changed = append(changed, logo{old.id, entry.LogoURL})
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
			if err := saveStreamLogo(tx, ch.id, ch.url); err != nil {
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

// StreamLogoCandidates picks one logo per enabled output. Prefer a roster
// member, then a verified mapping. Break ties by stable stream ID so that
// routine score changes and playback handoffs don't rotate the artwork.
func (s *Store) StreamLogoCandidates(ctx context.Context) (map[string]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT c.id,l.url FROM active_channels c
	JOIN stream_logos l ON l.stream_id=(
		SELECT m.stream_id FROM mappings m
		JOIN stream_logos hint ON hint.stream_id=m.stream_id
		JOIN streams s ON s.id=m.stream_id
		JOIN accounts a ON a.id=s.account_id
		LEFT JOIN roster r ON r.channel_id=m.channel_id AND r.stream_id=m.stream_id
		WHERE m.channel_id=c.id AND m.enabled=1 AND s.enabled=1
		  AND s.state NOT IN ('manually_blocked','retired','portal_unsubscribed')
		  AND a.state NOT IN ('inactive','manually_blocked','retired','needs_playlist')
		  AND (a.expires=0 OR a.expires>unixepoch())
		ORDER BY r.stream_id IS NOT NULL DESC,s.state='healthy' DESC,s.id LIMIT 1
	)
	WHERE c.enabled=1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var id, logo string
		if err := rows.Scan(&id, &logo); err != nil {
			return nil, err
		}
		out[id] = logo
	}
	return out, rows.Err()
}

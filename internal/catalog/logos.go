package catalog

import (
	"context"
	"database/sql"
	"time"
)

// These optional tables leave existing catalogue rows and the 1.3 schema
// contract intact. Full backups include both the overrides and the cache.
func (s *Store) ensureLogos() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS stream_logos (
		stream_id INTEGER PRIMARY KEY REFERENCES streams(id) ON DELETE CASCADE,
		url TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS channel_logos (
		channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
		custom INTEGER NOT NULL CHECK(custom IN (0,1)),
		revision TEXT NOT NULL,
		png BLOB NOT NULL,
		source TEXT NOT NULL,
		refresh_after INTEGER NOT NULL,
		PRIMARY KEY(channel_id,custom)
	);
	CREATE INDEX IF NOT EXISTS logo_revision ON channel_logos(revision);
	CREATE VIEW IF NOT EXISTS current_logos AS
		SELECT l.* FROM channel_logos l WHERE custom=1 OR NOT EXISTS
		(SELECT 1 FROM channel_logos other WHERE other.channel_id=l.channel_id AND other.custom=1)`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

type LogoInfo struct {
	Revision     string
	Custom       bool
	Source       string
	RefreshAfter int64
}

// Hiding a stream image as soon as its last eligible mapping goes away
// covers removals, account blocks and URL changes, even under an upload.
// Never expose it through a previously published tuner URL either.
const mappedStreamLogo = `EXISTS (
	SELECT 1` + streamLogoLinks + ` WHERE m.channel_id=l.channel_id AND ` + streamLogoAllowed + `
	AND stream_logo_source(hint.url)=l.source)`

// An older writer can replace a guide snapshot without updating these
// optional tables. Require a current icon, but allow signed URLs to rotate.
const visibleLogo = `(l.custom=1 OR (l.source LIKE 'guide:%' AND EXISTS (
    SELECT 1 FROM guide_channels g WHERE g.channel_id=l.channel_id AND json_type(g.snapshot,'$.logo')='object'
)) OR (l.source LIKE 'stream:%' AND ` + mappedStreamLogo + `))`

// Read metadata in one pass without loading image bodies into the lineup.
func (s *Store) ChannelLogos(ctx context.Context, profile string) (map[string]LogoInfo, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT l.channel_id,l.revision,l.custom,l.source,l.refresh_after
		FROM current_logos l JOIN channels c ON c.id=l.channel_id
		WHERE (?='' OR c.profile_id=?) AND `+visibleLogo, profile, profile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]LogoInfo)
	for rows.Next() {
		var id string
		var info LogoInfo
		if err := rows.Scan(&id, &info.Revision, &info.Custom, &info.Source, &info.RefreshAfter); err != nil {
			return nil, err
		}
		result[id] = info
	}
	return result, rows.Err()
}

func (s *Store) AdminLogo(ctx context.Context, profile, id string) (string, []byte, error) {
	var rev string
	var png []byte
	err := s.DB.QueryRowContext(ctx, `SELECT l.revision,l.png FROM current_logos l
		JOIN channels c ON c.id=l.channel_id WHERE c.profile_id=? AND c.id=? AND `+visibleLogo, profile, id).Scan(&rev, &png)
	return rev, png, err
}

// The tuner serves only current artwork from its own enabled lineup. A known
// image hash alone must never grant access to another tuner's private data.
func (s *Store) TunerLogo(ctx context.Context, profile, revision string) ([]byte, error) {
	var png []byte
	err := s.DB.QueryRowContext(ctx, `SELECT l.png FROM current_logos l JOIN active_channels c ON c.id=l.channel_id
		WHERE l.revision=? AND c.profile_id=? AND c.enabled=1 AND `+visibleLogo+` LIMIT 1`, revision, profile).Scan(&png)
	return png, err
}

func (s *Store) SetCustomLogo(ctx context.Context, profile, id string, png []byte) error {
	if png == nil {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM channel_logos WHERE custom=1 AND channel_id=?
			AND EXISTS (SELECT 1 FROM channels WHERE id=? AND profile_id=?)`, id, id, profile)
		return err
	}
	result, err := s.DB.ExecContext(ctx, `INSERT INTO channel_logos(channel_id,custom,revision,png,source,refresh_after)
		SELECT id,1,?,?,'',0 FROM channels WHERE id=? AND profile_id=?
		ON CONFLICT(channel_id,custom) DO UPDATE SET revision=excluded.revision,png=excluded.png`,
		fingerprint(string(png)), png, id, profile)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func logoMatchSQL(guide bool) string {
	if guide {
		return `EXISTS (SELECT 1 FROM guide_channels g JOIN output_profiles p ON p.id=c.profile_id
			WHERE g.channel_id=c.id AND coalesce(json_extract(p.extensions,'$.guides_disabled'),0)=0
			AND (g.snapshot->>'$.logo.url')=?)`
	}
	return `EXISTS (SELECT 1` + streamLogoLinks + ` WHERE m.channel_id=c.id AND ` + streamLogoAllowed + ` AND hint.url=?)`
}

// Any eligible alternative may be downloaded while a preferred icon is in backoff.
func logoEligible(ctx context.Context, tx *sql.Tx, id, raw string, guide bool) (bool, error) {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_channels c WHERE c.id=? AND c.enabled=1
		AND NOT EXISTS(SELECT 1 FROM channel_logos l WHERE l.channel_id=c.id AND l.custom=1)
		AND `+logoMatchSQL(guide)+`)`, id, raw).Scan(&ok)
	return ok, err
}

// Store automatic art separately so an upload wins even during a download.
// Recheck the mapping in the same statement as the write. A pin change or
// a removed source must not reintroduce obsolete art after a slow download.
func (s *Store) CacheLogo(ctx context.Context, id, raw string, guide bool, png []byte, refresh time.Time) error {
	source := logoSource(raw, guide)
	_, err := s.DB.ExecContext(ctx, `INSERT INTO channel_logos(channel_id,custom,revision,png,source,refresh_after)
		SELECT id,0,?,?,?,? FROM active_channels c WHERE c.id=? AND c.enabled=1 AND `+logoMatchSQL(guide)+`
		ON CONFLICT(channel_id,custom) DO UPDATE SET revision=excluded.revision,png=excluded.png,
		source=excluded.source,refresh_after=excluded.refresh_after`, fingerprint(string(png)), png, source, refresh.Unix(), id, raw)
	return err
}

func logoSource(raw string, guide bool) string {
	kind := "stream:"
	if guide {
		kind = "guide:"
	}
	return kind + fingerprint(raw)
}

func (info LogoInfo) Fresh(raw string, guide bool, now time.Time) bool {
	return info.Custom || (info.RefreshAfter > now.Unix() && info.Source == logoSource(raw, guide))
}

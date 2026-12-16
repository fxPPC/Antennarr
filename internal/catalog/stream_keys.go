package catalog

import (
	"antennarr/internal/ingest"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// Re-key saved stream lookups without replacing any stream IDs or memberships.
// A failed upgrade rolls back both the key and every rewritten identity.
func (s *Store) loadStreamKey() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	var encoded string
	err = tx.QueryRow("SELECT value FROM settings WHERE name='stream_identity_key'").Scan(&encoded)
	if version >= 11 {
		if err != nil {
			return err
		}
		s.streamKey, err = hex.DecodeString(encoded)
		if err != nil || len(s.streamKey) != 32 {
			return errors.New("invalid stream identity key")
		}
		return tx.Commit()
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	s.streamKey = make([]byte, 32)
	if _, err = rand.Read(s.streamKey); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT OR REPLACE INTO settings(name,value) VALUES('stream_identity_key',?)", hex.EncodeToString(s.streamKey)); err != nil {
		return err
	}
	var after int64
	for {
		rows, err := tx.Query("SELECT s.id,s.secret FROM streams s JOIN accounts a ON a.id=s.account_id WHERE s.id>? AND a.kind!='portal' ORDER BY s.id LIMIT 256", after)
		if err != nil {
			return err
		}
		type change struct {
			id       int64
			identity string
		}
		var batch []change
		for rows.Next() {
			var entry ingest.Entry
			var raw []byte
			if err = rows.Scan(&after, &raw); err == nil {
				err = json.Unmarshal(raw, &entry)
			}
			if err != nil {
				rows.Close()
				return err
			}
			if entry.URL != "" {
				batch = append(batch, change{after, s.streamIdentity(entry)})
			} else {
				batch = append(batch, change{id: after})
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		for _, c := range batch {
			if c.identity != "" {
				if _, err = tx.Exec("UPDATE streams SET identity=? WHERE id=?", c.identity, c.id); err != nil {
					return err
				}
			}
		}
	}
	if _, err = tx.Exec("PRAGMA user_version=11"); err != nil {
		return err
	}
	return tx.Commit()
}

package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"antennarr/internal/ingest"
)

func portalIdentity(a ingest.PortalAccount) string {
	return fingerprint("portal\x00" + a.PortalURL + "\x00" + a.MAC)
}

func (s *Store) PortalAccountID(a ingest.PortalAccount) (int64, error) {
	var id int64
	err := s.DB.QueryRow("SELECT id FROM accounts WHERE identity=? AND kind='portal'", portalIdentity(a)).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

// A bare registered device stays pending until its subscriber export arrives.
// Re-importing it cannot replace an existing account's working configuration.
func (s *Store) RememberPortal(a ingest.PortalAccount) error {
	return s.RememberPortalFrom(a, "")
}

func (s *Store) RememberPortalFrom(a ingest.PortalAccount, provenance string) error {
	if err := a.NormaliseListRecord(); err != nil {
		return err
	}
	if !a.NeedsPlaylist() {
		return errors.New("expected a pending portal record")
	}
	u, _ := url.Parse(a.PortalURL)
	secret, err := json.Marshal(a)
	if err != nil {
		return err
	}
	s.catalogueWrites.Lock()
	defer s.catalogueWrites.Unlock()
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	identity := portalIdentity(a)
	_, err = tx.Exec(`INSERT INTO accounts(id,identity,provider,kind,secret,state,created,rate_key,connection_limit)
		VALUES((SELECT max(coalesce((SELECT max(id) FROM accounts),0),coalesce((SELECT CAST(value AS INTEGER) FROM settings WHERE name='deleted_accounts_highwater'),0))+1),?,?,'portal',?,'needs_playlist',unixepoch(),?,1)
		ON CONFLICT(identity) DO NOTHING`, identity, u.Host, secret, ProviderKey(u.Host))
	if err != nil {
		return err
	}
	var id int64
	if err = tx.QueryRow("SELECT id FROM accounts WHERE identity=?", identity).Scan(&id); err != nil {
		return err
	}
	if _, err = reviveCapacityRetirement(tx, id, time.Now()); err != nil {
		return err
	}
	if err = recordAutofeedProvenance(tx, id, provenance); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) PortalAccount(id int64) (ingest.PortalAccount, error) {
	var account ingest.PortalAccount
	var secret []byte
	err := s.DB.QueryRow("SELECT secret FROM accounts WHERE id=? AND kind='portal' AND state NOT IN ('manually_blocked','retired')", id).Scan(&secret)
	if errors.Is(err, sql.ErrNoRows) {
		return account, sql.ErrNoRows
	}
	if err != nil {
		return account, errors.New("portal account unavailable")
	}
	if err = json.Unmarshal(secret, &account); err != nil {
		return account, errors.New("invalid portal account configuration")
	}
	return account, nil
}

// Older REST imports keyed a station by its provider's numeric ID alone.
// Preserve those persisted references only while the saved station matches.
func samePortalStation(db interface{ QueryRow(string, ...any) *sql.Row }, ref string, c ingest.PortalChannel) (bool, error) {
	var matches bool
	err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM streams WHERE identity=? AND name=? AND tvg_id=?)", fingerprint(ref), c.Name, c.TVGID).Scan(&matches)
	return matches, err
}

func portalStationKey(c ingest.PortalChannel) string {
	return fingerprint(c.Key + "\x00" + c.Name + "\x00" + c.TVGID)
}

// An entire authorised catalogue is replaced in one transaction. Published
// candidate identifiers survive refreshes and rotating signed media links.
func (s *Store) SavePortalCatalogue(a ingest.PortalAccount, channels []ingest.PortalChannel) (int64, error) {
	return s.SavePortalCatalogueFrom(a, channels, "")
}

func (s *Store) SavePortalCatalogueFrom(a ingest.PortalAccount, channels []ingest.PortalChannel, provenance string) (int64, error) {
	if err := a.Normalise(); err != nil {
		return 0, err
	}
	u, _ := url.Parse(a.PortalURL)
	secret, err := json.Marshal(a)
	if err != nil {
		return 0, err
	}
	s.catalogueWrites.Lock()
	defer s.catalogueWrites.Unlock()
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRow(`INSERT INTO accounts(id,identity,provider,kind,secret,created,rate_key,catalogue_checked,connection_limit)
	 VALUES((SELECT max(coalesce((SELECT max(id) FROM accounts),0),coalesce((SELECT CAST(value AS INTEGER) FROM settings WHERE name='deleted_accounts_highwater'),0))+1),?,?,'portal',?,unixepoch(),?,unixepoch(),1)
	 ON CONFLICT(identity) DO UPDATE SET secret=excluded.secret,catalogue_checked=excluded.catalogue_checked,
	 state=CASE WHEN accounts.state='needs_playlist' THEN 'unverified' ELSE accounts.state END RETURNING id`,
		portalIdentity(a), u.Host, secret, ProviderKey(u.Host)).Scan(&id)
	if err != nil {
		return 0, err
	}
	restored, err := reviveCapacityRetirement(tx, id, time.Now())
	if err != nil {
		return 0, err
	}
	if restored {
		if _, err = tx.Exec("UPDATE accounts SET catalogue_checked=unixepoch() WHERE id=?", id); err != nil {
			return 0, err
		}
	}
	_, err = tx.Exec("CREATE TEMP TABLE portal_imported_streams(id INTEGER PRIMARY KEY)")
	if err != nil {
		return 0, err
	}
	changed := make([]int64, 0, len(channels))
	for _, c := range channels {
		prefix := "portal:" + strconv.FormatInt(id, 10) + "/"
		ref := prefix + c.Key
		if a.PlaylistURL == "" {
			match, err := samePortalStation(tx, ref, c)
			if err != nil {
				return 0, err
			}
			if !match {
				ref = prefix + portalStationKey(c)
			}
		}
		record, _ := json.Marshal(ingest.Entry{Kind: "portal", Name: c.Name, TVGID: c.TVGID, URL: ref, Endpoint: a.PortalURL})
		var sid int64
		err = tx.QueryRow(`INSERT INTO streams(id,account_id,identity,name,tvg_id,secret)
		 VALUES((SELECT max(coalesce((SELECT max(id) FROM streams),0),coalesce((SELECT CAST(value AS INTEGER) FROM settings WHERE name='deleted_streams_highwater'),0))+1),?,?,?,?,?)
		 ON CONFLICT(identity) DO UPDATE SET name=excluded.name,tvg_id=excluded.tvg_id,secret=excluded.secret,
		 -- Alpha 1 could leave a withdrawn station disabled with the state of a late validation.
		 enabled=CASE WHEN streams.enabled=0 AND streams.state IN ('portal_unsubscribed','healthy','suspect') THEN 1 ELSE streams.enabled END,
		 state=CASE WHEN streams.enabled=0 AND streams.state IN ('portal_unsubscribed','healthy','suspect') THEN 'unverified' ELSE streams.state END RETURNING id`,
			id, fingerprint(ref), c.Name, c.TVGID, record).Scan(&sid)
		if err != nil {
			return 0, err
		}
		if _, err = tx.Exec("INSERT INTO portal_imported_streams VALUES(?)", sid); err != nil {
			return 0, err
		}
		changed = append(changed, sid)
	}
	if _, err = tx.Exec("UPDATE streams SET enabled=0,state='portal_unsubscribed' WHERE account_id=? AND enabled=1 AND state NOT IN ('retired','manually_blocked') AND id NOT IN (SELECT id FROM portal_imported_streams)", id); err != nil {
		return 0, err
	}
	if _, err = tx.Exec("DELETE FROM roster WHERE account_id=? AND stream_id NOT IN (SELECT id FROM portal_imported_streams)", id); err != nil {
		return 0, err
	}
	if err = autoMapStreams(tx, changed); err != nil {
		return 0, err
	}
	// TEMP tables outlive transactions on pooled SQLite connections.
	if _, err = tx.Exec("DROP TABLE portal_imported_streams"); err != nil {
		return 0, err
	}
	if err = recordAutofeedProvenance(tx, id, provenance); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func recordAutofeedProvenance(tx *sql.Tx, id int64, label string) error {
	if label == "" {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO provenance VALUES(?,?,?,unixepoch(),unixepoch())
		ON CONFLICT(account_id,fingerprint) DO UPDATE SET last_seen=excluded.last_seen`, id, fingerprint(label), label)
	return err
}

// Resolution runs after the caller has reserved the account's connection.
// This ensures a stale, expired, or removed link cannot be used from the DB.
func (s *Store) ResolvePortalStream(ctx context.Context, client *http.Client, ref string) (string, error) {
	if !strings.HasPrefix(ref, "portal:") {
		return ref, nil
	}
	accountID, key, ok := strings.Cut(strings.TrimPrefix(ref, "portal:"), "/")
	id, err := strconv.ParseInt(accountID, 10, 64)
	if err != nil || id < 1 || !ok || len(key) != 64 {
		return "", errors.New("invalid portal stream identity")
	}
	a, err := s.PortalAccount(id)
	if err != nil {
		return "", err
	}
	channels, err := a.Channels(ctx, client)
	if err != nil {
		return "", err
	}
	for _, c := range channels {
		if a.PlaylistURL == "" && portalStationKey(c) == key {
			return c.URL, nil
		}
		if c.Key != key {
			continue
		}
		if a.PlaylistURL == "" {
			match, err := samePortalStation(s.DB, ref, c)
			if err != nil {
				return "", err
			}
			if !match {
				break
			}
		}
		return c.URL, nil
	}
	return "", errors.New("channel is no longer available on this subscription")
}

package catalog

import (
	"database/sql"
	"log/slog"
	"time"
)

// Additive v1 metadata: old images ignore these columns, and manual backups
// preserve them. No credentials or unbounded failure archive is added.
func (s *Store) ensureAccountDiagnostics() error {
	tx, e := s.DB.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = ensureAccountColumns(tx, "accounts", []diagnosticColumn{
		{"last_failure_kind", "TEXT NOT NULL DEFAULT ''"},
		{"last_failure_phase", "TEXT NOT NULL DEFAULT ''"},
		{"last_failure_status", "INTEGER NOT NULL DEFAULT 0"},
		{"capacity_strikes", "INTEGER NOT NULL DEFAULT 0"},
		{"last_capacity_strike", "INTEGER NOT NULL DEFAULT 0"},
		{"capacity_observed_ns", "INTEGER NOT NULL DEFAULT 0"},
	}); e != nil {
		return e
	}
	if e = ensureAccountColumns(tx, "events", []diagnosticColumn{
		{"account_id", "INTEGER NOT NULL DEFAULT 0"},
		{"previous_account_id", "INTEGER NOT NULL DEFAULT 0"},
		{"capacity_strikes", "INTEGER NOT NULL DEFAULT 0"},
	}); e != nil {
		return e
	}
	if _, e = tx.Exec("CREATE INDEX IF NOT EXISTS events_account ON events(account_id,id) WHERE account_id>0"); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	return s.repairCatalogueLimitStrikes()
}

type diagnosticColumn struct{ name, definition string }

func ensureAccountColumns(tx *sql.Tx, table string, columns []diagnosticColumn) error {
	rows, e := tx.Query("PRAGMA table_info(" + table + ")")
	if e != nil {
		return e
	}
	cols := map[string]bool{}
	for rows.Next() {
		var n, pk, required int
		var name, kind string
		var d any
		if e = rows.Scan(&n, &name, &kind, &required, &d, &pk); e != nil {
			rows.Close()
			return e
		}
		cols[name] = true
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, c := range columns {
		if !cols[c.name] {
			if _, e = tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + c.name + " " + c.definition); e != nil {
				return e
			}
		}
	}
	return nil
}

// Beta 4 counted the local catalogue bounds as provider failures. Clear those
// retained false streaks once; never touch credentials, mappings, or rosters.
// Subsequent genuine failures and explicit full-capacity policies are unaffected.
func (s *Store) repairCatalogueLimitStrikes() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRow("SELECT count(*) FROM settings WHERE name='catalogue_limit_strikes_repaired_v1'").Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return tx.Commit()
	}
	r, err := tx.Exec("UPDATE accounts SET failures=0,state='unverified' WHERE last_failure_phase='catalogue' AND last_failure_kind IN ('oversized_catalogue','oversized_response') AND failures>0 AND state IN ('suspect','retired')")
	if err != nil {
		return err
	}
	changed, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if changed > 0 {
		if _, err = tx.Exec("INSERT INTO events(happened,kind,reason) VALUES(?,'account_health_repaired','Cleared retained failure streaks caused by old local catalogue limits; rosters preserved')", time.Now().Unix()); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("INSERT INTO settings(name,value) VALUES('catalogue_limit_strikes_repaired_v1','1')"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if changed > 0 {
		slog.Info("legacy local catalogue strikes cleared", "accounts", changed)
	}
	return nil
}

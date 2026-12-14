package catalog

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

const importPageSize = 20

type ImportResult struct {
	AccountsAdded    int      `json:"accounts_added"`
	AccountsExisting int      `json:"accounts_existing"`
	FailedItems      int      `json:"failed_items"`
	Pages            int      `json:"pages"`
	Duplicates       int      `json:"duplicates"`
	Warnings         []string `json:"warnings"`
}

type ImportJob struct {
	ID        int64  `json:"job_id"`
	Started   int64  `json:"started"`
	Finished  int64  `json:"finished"`
	State     string `json:"state"`
	Processed int    `json:"processed"`
	Summary   string `json:"summary"`
	Origin    string `json:"origin"`
	ImportResult
}

type ImportPage struct {
	Items   []ImportJob `json:"items"`
	Total   int         `json:"total"`
	Offset  int         `json:"offset"`
	Limit   int         `json:"limit"`
	HasNext bool        `json:"has_next"`
}

var ErrImportKeyConflict = errors.New("Import key already used for a different submission")

func (s *Store) migrateImportReceipts() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS import_job_receipts(
		job_id INTEGER PRIMARY KEY REFERENCES import_jobs(id) ON DELETE CASCADE,
		origin TEXT NOT NULL,
		key_hash TEXT,
		request_hash TEXT NOT NULL,
		result TEXT NOT NULL DEFAULT ''
	);
	CREATE UNIQUE INDEX IF NOT EXISTS import_key_hash ON import_job_receipts(key_hash) WHERE key_hash IS NOT NULL;
	PRAGMA user_version=12`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Jobs retain their receipt, but submitted URLs are held only in memory.
// Recovery marks both unfinished states explicitly so a caller can resubmit.
func (s *Store) RecoverImportJobs() (int64, error) {
	r, err := s.DB.Exec("UPDATE import_jobs SET state='interrupted',finished=?,summary=? WHERE state IN ('queued','running')", time.Now().Unix(), "Import interrupted by restart. Saved entries are retained; resubmit the list with a new key to finish.")
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// The catalogue key already travels with backups. Domain separation keeps the
// hashes independent of stream identities and prevents raw URL/key storage.
func (s *Store) importHash(domain, value string) string {
	mac := hmac.New(sha256.New, s.streamKey)
	mac.Write([]byte(domain))
	mac.Write([]byte{0})
	mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil))
}

const importJobSelect = `SELECT j.id,j.started,j.finished,j.state,j.processed,j.summary,
	coalesce(r.origin,'manual'),coalesce(r.result,''),coalesce(r.request_hash,'')
	FROM import_jobs j LEFT JOIN import_job_receipts r ON r.job_id=j.id`

type importScanner interface{ Scan(...any) error }

func readImportJob(row importScanner) (ImportJob, string, error) {
	var j ImportJob
	var receipt, requestHash string
	if err := row.Scan(&j.ID, &j.Started, &j.Finished, &j.State, &j.Processed, &j.Summary, &j.Origin, &receipt, &requestHash); err != nil {
		return ImportJob{}, "", err
	}
	if receipt == "" && j.State == "imported" {
		// Older releases wrote the receipt into the legacy summary field.
		receipt = j.Summary
	}
	if receipt != "" {
		_ = json.Unmarshal([]byte(receipt), &j.ImportResult)
	}
	if j.Warnings == nil {
		j.Warnings = []string{}
	}
	return j, requestHash, nil
}

func (s *Store) FindImportReplay(key, payload string) (ImportJob, bool, error) {
	if key == "" {
		return ImportJob{}, false, nil
	}
	j, requestHash, err := readImportJob(s.DB.QueryRow(importJobSelect+" WHERE r.key_hash=?", s.importHash("import-key", key)))
	if errors.Is(err, sql.ErrNoRows) {
		return ImportJob{}, false, nil
	}
	if err != nil {
		return ImportJob{}, false, err
	}
	if requestHash != s.importHash("import-request", payload) {
		return ImportJob{}, false, ErrImportKeyConflict
	}
	return j, true, nil
}

// ImportJobForKey reconciles an internal scheduler attempt after restart.
func (s *Store) ImportJobForKey(key string) (ImportJob, error) {
	j, _, err := readImportJob(s.DB.QueryRow(importJobSelect+" WHERE r.key_hash=?", s.importHash("import-key", key)))
	return j, err
}

func (s *Store) CreateImportJob(origin, state, key, payload string) (ImportJob, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return ImportJob{}, err
	}
	defer tx.Rollback()
	j := ImportJob{Origin: origin, State: state, Started: time.Now().Unix()}
	j.Warnings = []string{}
	err = tx.QueryRow("INSERT INTO import_jobs(started,state) VALUES(?,?) RETURNING id", j.Started, state).Scan(&j.ID)
	if err != nil {
		return ImportJob{}, err
	}
	var keyHash any
	var requestHash string
	if key != "" {
		keyHash = s.importHash("import-key", key)
		requestHash = s.importHash("import-request", payload)
	}
	if _, err = tx.Exec("INSERT INTO import_job_receipts(job_id,origin,key_hash,request_hash) VALUES(?,?,?,?)", j.ID, origin, keyHash, requestHash); err != nil {
		return ImportJob{}, err
	}
	return j, tx.Commit()
}

func (s *Store) StartImportJob() (int64, error) {
	j, err := s.CreateImportJob("manual", "running", "", "")
	return j.ID, err
}

func (s *Store) RunQueuedImportJob(id int64) error {
	_, err := s.DB.Exec("UPDATE import_jobs SET state='running' WHERE id=? AND state='queued'", id)
	return err
}

func (s *Store) FinishImportJob(id int64, state string, count int, summary string) error {
	_, err := s.DB.Exec("UPDATE import_jobs SET finished=?,state=?,processed=?,summary=? WHERE id=?", time.Now().Unix(), state, count, summary, id)
	return err
}

func (s *Store) SaveImportResult(id int64, state string, processed int, summary string, result ImportResult) error {
	receipt, err := json.Marshal(result)
	if err != nil {
		return err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE import_jobs SET finished=?,state=?,processed=?,summary=? WHERE id=?", time.Now().Unix(), state, processed, summary, id); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE import_job_receipts SET result=? WHERE job_id=?", string(receipt), id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ImportJob(id int64) (ImportJob, error) {
	j, _, err := readImportJob(s.DB.QueryRow(importJobSelect+" WHERE j.id=?", id))
	return j, err
}

func (s *Store) LatestImportJob() (ImportJob, error) {
	j, _, err := readImportJob(s.DB.QueryRow(importJobSelect + " ORDER BY j.id DESC LIMIT 1"))
	return j, err
}

// LatestImportJobForOrigin also returns unfinished jobs for restart reconciliation.
func (s *Store) LatestImportJobForOrigin(origin string) (ImportJob, error) {
	j, _, err := readImportJob(s.DB.QueryRow(importJobSelect+" WHERE coalesce(r.origin,'manual')=? ORDER BY j.id DESC LIMIT 1", origin))
	return j, err
}

func (s *Store) ImportHistory(offset int) (ImportPage, error) {
	out := ImportPage{Items: []ImportJob{}, Offset: offset, Limit: importPageSize}
	if err := s.DB.QueryRow("SELECT count(*) FROM import_jobs").Scan(&out.Total); err != nil {
		return ImportPage{}, err
	}
	rows, err := s.DB.Query(importJobSelect+" ORDER BY j.id DESC LIMIT ? OFFSET ?", out.Limit, offset)
	if err != nil {
		return ImportPage{}, err
	}
	defer rows.Close()
	for rows.Next() {
		j, _, err := readImportJob(rows)
		if err != nil {
			return ImportPage{}, err
		}
		out.Items = append(out.Items, j)
	}
	out.HasNext = offset+len(out.Items) < out.Total
	return out, rows.Err()
}

package catalog

import (
	"antennarr/internal/ingest"
	"antennarr/internal/media"
	"antennarr/internal/stream"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"
)

type Candidate struct {
	Height      int
	UHD         bool
	StreamID    int64
	AccountID   int64
	Provider    string
	Limit       int
	URL         string
	Codec       string
	Score       float64
	LastSuccess int64
}

func (s *Store) Candidates(channel string, onlyHealthy bool) ([]Candidate, error) {
	query := `SELECT s.id,s.account_id,a.provider,(a.connection_limit-a.external_connections),s.secret,s.codec,s.score,s.last_success FROM streams s JOIN accounts a ON a.id=s.account_id JOIN mappings m ON m.stream_id=s.id JOIN channels c ON c.id=m.channel_id WHERE m.channel_id=? AND m.enabled=1 AND c.enabled=1 AND s.enabled=1 AND a.state NOT IN ('manually_blocked','inactive','retired') AND s.state NOT IN ('manually_blocked','retired')`
	if onlyHealthy {
		query += ` AND s.state='healthy'`
	}
	query += ` ORDER BY s.score DESC,s.startup_ms,s.id`
	args := []any{channel}
	rows, e := s.DB.Query(query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Candidate{}
	for rows.Next() {
		var c Candidate
		var b []byte
		if e = rows.Scan(&c.StreamID, &c.AccountID, &c.Provider, &c.Limit, &b, &c.Codec, &c.Score, &c.LastSuccess); e != nil {
			return nil, e
		}
		var entry ingest.Entry
		if json.Unmarshal(b, &entry) != nil {
			return nil, errors.New("invalid source record")
		}
		c.URL = entry.URL
		c.UHD = IsUHD(entry.Name)
		out = append(out, c)
	}
	return out, rows.Err()
}

func HealthState(failures int) string {
	if failures < 1 {
		return "healthy"
	}
	return "suspect"
}

type Result struct {
	Success               bool
	StartupMS, DurationMS int64
	Reason, Codec         string
	Width, Height         int
	PlaybackSeconds       float64
	Stalls                int
}

func (s *Store) Record(id int64, r Result) error { return s.record(id, r, nil) }

// RecordForChannels saves shared stream health but restricts successful admission
// to the named outputs. A genuine failure still invalidates every membership.
func (s *Store) RecordForChannels(id int64, r Result, channels map[string]bool) error {
	return s.record(id, r, channels)
}
func (s *Store) record(id int64, r Result, channels map[string]bool) error {
	s.catalogueWrites.Lock()
	defer s.catalogueWrites.Unlock()
	tx, e := s.DB.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var successes, failures, consecutive int
	var oldStartup float64
	var streamState string
	if e = tx.QueryRow("SELECT successes,failures,consecutive_failures,startup_ms,state FROM streams WHERE id=?", id).Scan(&successes, &failures, &consecutive, &oldStartup, &streamState); e != nil {
		return e
	}
	// A playback or probe result may finish after the provider withdrew this station.
	// Only a new subscriber catalogue can make the stream eligible again.
	if streamState == "portal_unsubscribed" {
		return nil
	}
	weight := 1
	if r.PlaybackSeconds >= 30 {
		weight = 4
	}
	recent := 0.0
	lastSuccess := int64(0)
	if r.Success {
		successes += weight
		consecutive = 0
		recent = 1
		lastSuccess = time.Now().Unix()
	} else {
		failures += weight
		consecutive++
	}
	startup := float64(r.StartupMS)
	if startup == 0 {
		startup = oldStartup
	}
	speed := 1000 / (1000 + startup)
	quality := float64(r.Height) / 1080
	if quality > 1 {
		quality = 1
	}
	score := 0.55*recent + 0.25*float64(successes+1)/float64(successes+failures+2) + 0.15*speed + 0.05*quality
	state := HealthState(consecutive)
	policy := policyIn(tx)
	if !r.Success && policy.StreamFailures > 0 && consecutive >= policy.StreamFailures {
		state = "retired"
	}
	_, e = tx.Exec(`UPDATE streams SET successes=?,failures=?,consecutive_failures=?,state=?,score=?,startup_ms=?,last_check=?,next_check=0,last_success=CASE WHEN ?>0 THEN ? ELSE last_success END,codec=CASE WHEN ?!='' THEN ? ELSE codec END,width=CASE WHEN ?>0 THEN ? ELSE width END,height=CASE WHEN ?>0 THEN ? ELSE height END,playback_seconds=playback_seconds+?,stalls=stalls+? WHERE id=? AND state NOT IN ('manually_blocked','retired')`, successes, failures, consecutive, state, score, startup, time.Now().Unix(), lastSuccess, lastSuccess, r.Codec, r.Codec, r.Width, r.Width, r.Height, r.Height, r.PlaybackSeconds, r.Stalls, id)
	if e != nil {
		return e
	}
	reason := r.Reason
	if len(reason) > 100 {
		reason = "media check completed"
	}
	_, e = tx.Exec("INSERT INTO validations(stream_id,checked,success,reason,startup_ms,duration_ms) VALUES(?,?,?,?,?,?)", id, time.Now().Unix(), r.Success, reason, r.StartupMS, r.DurationMS)
	if e != nil {
		return e
	}
	if !r.Success {
		if s.RosterEnabled() {
			if e = evictFailedStream(tx, id); e != nil {
				return e
			}
		}
		return tx.Commit()
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	return s.rosterObserved(id, r.Success, channels)
}

// Only log roles assigned by the playback engine; reasons may contain source details.
func playbackEventRole(reason string) (role, detail string) {
	role, detail, _ = strings.Cut(reason, ": ")
	switch role {
	case "primary", "standby", "startup candidate", "standby candidate", "primary replacement candidate":
		return role, detail
	default:
		return "unknown", reason
	}
}

func (s *Store) Event(kind, channel string, source int64, reason string) {
	s.PlaybackEvent(kind, channel, source, 0, 0, reason)
}

func (s *Store) PlaybackEvent(kind, channel string, source, account, previous int64, reason string) {
	// Docker logs intentionally omit free-form reasons, URLs, and provider names.
	// Detailed, bounded event history remains available through authenticated UI.
	switch kind {
	case "failover":
		message := "live backup promoted"
		if reason == "replacement source ready" {
			message = "replacement playback source ready"
		}
		slog.Info(message, "channel_id", stream.LogChannelID(channel), "stream_id", source)
	case "output_recovery":
		slog.Warn("channel output recovering", "channel_id", stream.LogChannelID(channel), "stream_id", source)
	case "source_failure":
		role, detail := playbackEventRole(reason)
		code := map[string]string{
			"source stopped":                     "source_stopped",
			"standby stalled":                    "standby_stalled",
			"source startup timeout":             "startup_timeout",
			"video, audio, or transport stalled": "media_stalled",
			"source audio could not be decoded":  "audio_invalid",
			"source media clock drift":           "clock_drift",
			media.ClockVideoPresentation:         "clock_drift",
			media.VideoLoop:                      "video_loop",
			media.VideoDecodeDamage:              "video_invalid",
		}[detail]
		if code == "" {
			code = "media_failure"
		}
		slog.Warn("playback source failed", "channel_id", stream.LogChannelID(channel), "stream_id", source, "failure_kind", code, "role", role)
	case "source_released":
		role, _ := playbackEventRole(reason)
		slog.Debug("playback source released without failure", "channel_id", stream.LogChannelID(channel), "stream_id", source, "role", role)
	}
	if _, err := s.DB.Exec("INSERT INTO events(happened,kind,channel_id,source_id,reason,account_id,previous_account_id) VALUES(?,?,?,?,?,?,?)", time.Now().Unix(), kind, channel, source, reason, account, previous); err != nil {
		slog.Warn("playback event could not be saved", "event", kind)
	}
}
func (s *Store) Housekeep() error {
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{expireQualityCacheSQL, []any{time.Now().Unix() - 3600}},
		{"DELETE FROM settings WHERE name GLOB 'accounts_retired_minute_*' AND CAST(substr(name,length('accounts_retired_minute_')+1) AS INTEGER)<?", []any{time.Now().Unix()/60 - 2880}},
		{"DELETE FROM work_leases WHERE until<=?", []any{time.Now().Unix()}},
		{trimValidationRowsSQL, nil},
		{trimEventRowsSQL, nil},
		{trimOldEventsSQL, nil},
	} {
		if _, err := s.DB.Exec(q.sql, q.args...); err != nil {
			return err
		}
	}
	return nil
}

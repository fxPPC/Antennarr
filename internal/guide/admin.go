package guide

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"antennarr/internal/netguard"
)

func (s *Service) SetFeed(ctx context.Context, profile, raw string) error {
	if profile == "" {
		return errors.New("choose a tuner")
	}
	raw = strings.TrimSpace(raw)
	if raw != "" {
		u, e := url.Parse(raw)
		if e != nil || len(raw) > 4096 || netguard.URL(u) != nil {
			return errors.New("enter a public HTTP or HTTPS guide URL")
		}
	}
	tx, e := s.store.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var previous string
	if e = tx.QueryRowContext(ctx, `SELECT coalesce(f.url,'') FROM output_profiles p LEFT JOIN guide_feeds f ON f.profile_id=p.id WHERE p.id=?`, profile).Scan(&previous); e != nil {
		return e
	}
	if previous != raw {
		if _, e = tx.ExecContext(ctx, "DELETE FROM guide_stations WHERE profile_id=?", profile); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM channel_logos WHERE custom=0 AND source LIKE 'guide:%'
			AND channel_id IN (SELECT id FROM channels WHERE profile_id=?)`, profile); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, `UPDATE guide_channels SET snapshot=json_remove(snapshot,'$.logo')
			WHERE channel_id IN (SELECT id FROM channels WHERE profile_id=?) AND json_type(snapshot,'$.logo') IS NOT NULL`, profile); e != nil {
			return e
		}
	}
	if raw == "" {
		_, e = tx.ExecContext(ctx, "DELETE FROM guide_feeds WHERE profile_id=?", profile)
	} else {
		_, e = tx.ExecContext(ctx, "INSERT INTO guide_feeds(profile_id,url) VALUES(?,?) ON CONFLICT(profile_id) DO UPDATE SET url=excluded.url", profile, raw)
	}
	if e != nil {
		return e
	}
	if e = tx.Commit(); e == nil {
		s.changed()
	}
	return e
}

// The external feed index includes every advertised station. Verified account
// candidates are already stored in channel snapshots, including pre-beta data.
const tunerStations = `WITH stations AS (
 SELECT id,station,name,sample FROM guide_stations WHERE profile_id=?1
 UNION ALL
 SELECT v.value->>'id',v.value->>'station',v.value->>'name',v.value
 FROM channels c JOIN guide_channels g ON g.channel_id=c.id,
 json_each(g.snapshot,'$.candidates') v
 WHERE c.profile_id=?1 AND c.enabled=1 AND v.type='object') `

func (s *Service) SetPin(ctx context.Context, profile, id, candidate string) error {
	tx, e := s.store.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var raw, previous string
	e = tx.QueryRowContext(ctx, `SELECT coalesce(g.snapshot,'{}'),coalesce(g.pin,'') FROM channels c LEFT JOIN guide_channels g ON g.channel_id=c.id WHERE c.profile_id=? AND c.id=?`, profile, id).Scan(&raw, &previous)
	if e != nil {
		return e
	}
	if candidate != previous {
		var snap snapshot
		if e = json.Unmarshal([]byte(raw), &snap); e != nil {
			return e
		}
		found := false
		for _, c := range snap.Candidates {
			if c.ID == candidate {
				found = true
				break
			}
		}
		if candidate != "" && !found {
			var match int
			e = tx.QueryRowContext(ctx, tunerStations+"SELECT 1 FROM stations WHERE id=?2 LIMIT 1", profile, candidate).Scan(&match)
			if e != nil {
				return errors.New("station is unavailable on this tuner")
			}
		}
		// Changing stations or returning to automatic selection invalidates
		// the previous station's listings, including uncovered timeslots.
		if _, e = tx.ExecContext(ctx, `DELETE FROM channel_logos WHERE channel_id=? AND custom=0 AND source LIKE 'guide:%'`, id); e != nil {
			return e
		}
		snap.Schedule = nil
		snap.Logo = nil
		snap.Conflict = false
		snap.Checked = 0
		snap.LastSuccess = 0
		snap.Reason = ""
		snap.SourceIssues = nil
		snap.RefillBusy = false
		snap.ExtendedPending = false
		snap.ShortChecked = 0
		snap.LastStream = 0
		snap.TriedStreams = nil
		data, err := json.Marshal(snap)
		if err != nil {
			return err
		}
		raw = string(data)
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO guide_channels(channel_id,pin,snapshot) VALUES(?,?,?) ON CONFLICT(channel_id) DO UPDATE SET pin=excluded.pin,snapshot=excluded.snapshot", id, candidate, raw)
	if e != nil {
		return e
	}
	if e = tx.Commit(); e == nil {
		s.changed()
	}
	return e
}

type summary struct {
	CoverageSeconds int64       `json:"coverage_seconds"`
	FirstGap        int64       `json:"first_gap"`
	BusySource      bool        `json:"busy_source"`
	SourceIssues    []string    `json:"source_issues,omitempty"`
	State           string      `json:"state"`
	Pin             string      `json:"pin"`
	Now             *Programme  `json:"now,omitempty"`
	Next            *Programme  `json:"next,omitempty"`
	Until           int64       `json:"until"`
	Origins         int         `json:"origins"`
	Candidates      []Candidate `json:"candidates,omitempty"`
	Checked         int64       `json:"checked,omitempty"`
	LastSuccess     int64       `json:"last_success,omitempty"`
	Reason          string      `json:"reason,omitempty"`
}

func (snap snapshot) info(pin string, now int64) summary {
	v := summary{SourceIssues: snap.SourceIssues, Pin: pin, State: "missing", Checked: snap.Checked, LastSuccess: snap.LastSuccess, Reason: snap.Reason}
	v.Now, v.Next = nowNext(snap.Schedule, now)
	if v.Now != nil {
		v.State = v.Now.State
		v.Origins = v.Now.Origins
		v.Until = v.Now.Stop
		for _, p := range snap.Schedule {
			if p.Start > v.Until {
				break
			}
			if p.Stop > v.Until {
				v.Until = p.Stop
			}
		}
	} else if v.Next != nil {
		v.State = "gap"
	}
	if snap.Conflict && pin == "" && v.Now != nil {
		v.State = "conflict"
	}
	if snap.Conflict && len(snap.Schedule) == 0 && snap.Checked >= now-3600 {
		v.State = "conflict"
	}
	v.FirstGap = max(now, v.Until)
	v.CoverageSeconds = v.FirstGap - now
	v.BusySource = snap.RefillBusy && v.CoverageSeconds < refillDepth
	return v
}
func (s *Service) records(ctx context.Context, profile string, read func(string, string, snapshot)) error {
	rows, e := s.store.DB.QueryContext(ctx, `SELECT c.id,coalesce(g.pin,''),coalesce(g.snapshot,'{}') FROM channels c LEFT JOIN guide_channels g ON c.id=g.channel_id WHERE c.profile_id=? AND c.enabled=1`, profile)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var id, pin, data string
		if e = rows.Scan(&id, &pin, &data); e != nil {
			return e
		}
		var snap snapshot
		if e = json.Unmarshal([]byte(data), &snap); e != nil {
			return e
		}
		read(id, pin, snap)
	}
	return rows.Err()
}

var ErrGuidesDisabled = errors.New("programme guides are disabled for this tuner")

func (s *Service) Programmes(ctx context.Context, profile string) (map[string][]Programme, error) {
	p, err := s.store.Profile(profile)
	if err != nil {
		return nil, err
	}
	if s.isDisabled() || p.GuidesDisabled {
		return nil, ErrGuidesDisabled
	}
	out := map[string][]Programme{}
	now := time.Now().Unix()
	err = s.records(ctx, profile, func(id, pin string, snap snapshot) {
		for _, p := range snap.Schedule {
			if p.Stop > now {
				out[id] = append(out[id], p)
			}
		}
	})
	return out, err
}
func currentCandidate(c Candidate, now int64) Candidate {
	c = cleanCandidate(c)
	var rows []Programme
	if c.Now != nil {
		rows = append(rows, *c.Now)
	}
	if c.Next != nil {
		rows = append(rows, *c.Next)
	}
	c.Now, c.Next = nowNext(rows, now)
	return c
}
func (s *Service) get(r *http.Request) (any, error) {
	ctx := r.Context()
	q := r.URL.Query()
	profile := q.Get("profile_id")
	if _, e := s.store.Profile(profile); e != nil {
		return nil, e
	}
	now := time.Now().Unix()
	switch r.URL.Path {
	case "/api/guide":
		channels := map[string]summary{}
		if err := s.records(ctx, profile, func(id, pin string, snap snapshot) { channels[id] = snap.info(pin, now) }); err != nil {
			return nil, err
		}
		var raw string
		host := ""
		e := s.store.DB.QueryRowContext(ctx, "SELECT url FROM guide_feeds WHERE profile_id=?", profile).Scan(&raw)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		if u, e := url.Parse(raw); e == nil {
			host = u.Hostname()
		}
		return map[string]any{"channels": channels, "feed_configured": raw != "", "feed_host": host}, nil
	case "/api/guide/channel":
		var pin, data string
		e := s.store.DB.QueryRowContext(ctx, `SELECT coalesce(g.pin,''),coalesce(g.snapshot,'{}') FROM channels c LEFT JOIN guide_channels g ON g.channel_id=c.id WHERE c.profile_id=? AND c.id=?`, profile, q.Get("id")).Scan(&pin, &data)
		if e != nil {
			return nil, e
		}
		var snap snapshot
		if e = json.Unmarshal([]byte(data), &snap); e != nil {
			return nil, e
		}
		info := snap.info(pin, now)
		for _, c := range snap.Candidates {
			info.Candidates = append(info.Candidates, currentCandidate(c, now))
		}
		return info, nil
	case "/api/guide/stations":
		term := strings.TrimSpace(q.Get("q"))
		if term == "" || len(term) > 120 {
			return nil, errors.New("enter a search term of up to 120 bytes")
		}
		rows, e := s.store.DB.QueryContext(ctx, tunerStations+`SELECT min(sample) FROM stations WHERE id=?2 OR instr(lower(station),lower(?2))>0 OR instr(lower(name),lower(?2))>0 GROUP BY id ORDER BY (id=?2 OR lower(min(station))=lower(?2)) DESC,lower(min(name)),id LIMIT 50`, profile, term)
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		list := []Candidate{}
		for rows.Next() {
			var data string
			if e = rows.Scan(&data); e != nil {
				return nil, e
			}
			var c Candidate
			if e = json.Unmarshal([]byte(data), &c); e != nil {
				return nil, e
			}
			list = append(list, currentCandidate(c, now))
		}
		return map[string]any{"candidates": list}, rows.Err()
	}
	return nil, sql.ErrNoRows
}

func (s *Service) Admin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	var result any = map[string]bool{"ok": true}
	var e error
	if r.Method == http.MethodGet {
		result, e = s.get(r)
	} else if r.Method == http.MethodPost {
		var v struct {
			Profile   string `json:"profile_id"`
			Channel   string `json:"channel_id"`
			Candidate string `json:"candidate_id"`
			URL       string `json:"url"`
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		d.DisallowUnknownFields()
		if e = d.Decode(&v); e == nil {
			var trailing any
			if d.Decode(&trailing) != io.EOF {
				e = errors.New("malformed request")
			}
		}
		if len(v.Profile) > 100 || len(v.Channel) > 100 || len(v.Candidate) > 120 || len(v.URL) > 4096 {
			e = errors.New("oversized guide field")
		}
		if e == nil {
			switch r.URL.Path {
			case "/api/guide/feed":
				e = s.SetFeed(r.Context(), v.Profile, v.URL)
			case "/api/guide/pin":
				e = s.SetPin(r.Context(), v.Profile, v.Channel, v.Candidate)
			case "/api/guide/refresh":
				p, err := s.store.Profile(v.Profile)
				e = err
				if e == nil {
					if s.isDisabled() || p.GuidesDisabled {
						e = ErrGuidesDisabled
					} else {
						s.requestRefresh(true)
					}
				}
			default:
				e = sql.ErrNoRows
			}
		}
	} else {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if e != nil {
		status := http.StatusBadRequest
		if errors.Is(e, sql.ErrNoRows) {
			status = http.StatusNotFound
		}
		w.WriteHeader(status)
		message := "Guide request failed. Check the tuner, station, or feed URL."
		if errors.Is(e, ErrGuidesDisabled) {
			message = ErrGuidesDisabled.Error()
		}
		result = map[string]string{"error": message}
	}
	_ = json.NewEncoder(w).Encode(result)
}

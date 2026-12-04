package admin

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

type timelineEvent struct {
	ID              int64  `json:"id"`
	Happened        int64  `json:"happened"`
	Kind            string `json:"kind"`
	Group           string `json:"group"`
	Reason          string `json:"reason"`
	ChannelID       string `json:"channel_id,omitempty"`
	Channel         string `json:"channel,omitempty"`
	ProfileID       string `json:"profile_id,omitempty"`
	Tuner           string `json:"tuner,omitempty"`
	StreamID        int64  `json:"stream_id,omitempty"`
	AccountID       int64  `json:"account_id,omitempty"`
	PreviousAccount int64  `json:"previous_account_id,omitempty"`
}

func (a *API) timeline(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	hours, offset := 24, 0
	for _, spec := range []struct {
		name string
		dest *int
		min  int
		max  int
	}{{"hours", &hours, 1, 720}, {"offset", &offset, 0, 100000}} {
		if raw := q.Get(spec.name); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v < spec.min || v > spec.max {
				failure(w, 400, "Invalid activity "+spec.name)
				return
			}
			*spec.dest = v
		}
	}
	category, profile := q.Get("type"), q.Get("profile")
	search := strings.TrimSpace(q.Get("q"))
	if len(search) > 120 {
		failure(w, 400, "Activity search is too long")
		return
	}
	switch category {
	case "", "playback", "checks", "capacity", "retirements", "imports":
	default:
		failure(w, 400, "Unknown activity type")
		return
	}
	// Event reasons and import summaries have already been redacted at write
	// time. Only fixed import status fields are projected into the timeline.
	const statement = `WITH activity(id,happened,kind,category,reason,channel_id,channel,profile_id,tuner,source_id,account_id,previous_account_id) AS (
		SELECT e.id,e.happened,e.kind,
			CASE WHEN e.kind IN ('account_retired','account_removed','stream_removed') THEN 'retirements'
			WHEN e.kind IN ('account_capacity_strike','account_capacity_cleared','account_full') THEN 'capacity'
			WHEN e.kind IN ('playback_started','failover','source_failure','source_released','output_recovery','source_pool','source_policy') THEN 'playback'
			ELSE 'checks' END AS category,
			e.reason,e.channel_id,coalesce(c.name,''),coalesce(c.profile_id,''),coalesce(p.name,''),
			e.source_id,coalesce(nullif(e.account_id,0),s.account_id,0),e.previous_account_id
		FROM events e LEFT JOIN channels c ON c.id=e.channel_id
		LEFT JOIN output_profiles p ON p.id=c.profile_id LEFT JOIN streams s ON s.id=e.source_id
		WHERE e.happened>=?
		UNION ALL
		SELECT j.id,j.started,'import_' || j.state,'imports',
			CASE WHEN rec.origin='autofeed' THEN 'Autofeed' ELSE 'Manual import' END ||
			' · ' || j.processed || ' entries processed','','','','',0,0,0
		FROM import_jobs j LEFT JOIN import_job_receipts rec ON rec.job_id=j.id WHERE j.started>=?
		UNION ALL
		SELECT v.id,v.checked,CASE WHEN v.success=1 THEN 'stream_check_passed' ELSE 'stream_check_failed' END,
			'checks',v.reason,'','','','',s.id,s.account_id,0
		FROM validations v JOIN streams s ON s.id=v.stream_id WHERE v.checked>=?
	) SELECT id,happened,kind,category,reason,channel_id,channel,
		profile_id,tuner,source_id,
		account_id,previous_account_id
	FROM activity WHERE (?='' OR category=?)
		AND (?='' OR (?='shared' AND channel_id='') OR profile_id=?)
		AND (?='' OR instr(lower(kind || ' ' || replace(kind,'_',' ') || ' ' || reason || ' ' ||
			channel || ' ' || tuner || ' account #' ||
			account_id || ' account #' || previous_account_id ||
			' stream #' || source_id), lower(?))>0)
	ORDER BY happened DESC,category,id DESC LIMIT 51 OFFSET ?`
	since := time.Now().Add(-time.Duration(hours) * time.Hour).Unix()
	rows, err := a.Store.DB.QueryContext(r.Context(), statement, since, since, since, category, category, profile, profile, profile, search, search, offset)
	if err != nil {
		failure(w, 500, "Activity unavailable")
		return
	}
	defer rows.Close()
	items := make([]timelineEvent, 0, 51)
	for rows.Next() {
		var e timelineEvent
		if err := rows.Scan(&e.ID, &e.Happened, &e.Kind, &e.Group, &e.Reason, &e.ChannelID, &e.Channel, &e.ProfileID, &e.Tuner, &e.StreamID, &e.AccountID, &e.PreviousAccount); err != nil {
			failure(w, 500, "Activity unavailable")
			return
		}
		items = append(items, e)
	}
	if rows.Err() != nil {
		failure(w, 500, "Activity unavailable")
		return
	}
	next := len(items) > 50
	if next {
		items = items[:50]
	}
	response(w, map[string]any{"items": items, "offset": offset, "limit": 50, "has_next": next})
}

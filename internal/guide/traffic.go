package guide

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"sort"
	"time"
)

const (
	hourlyBytes     int64 = 500_000_000
	stationReserve  int64 = 20_000_000
	coveredFreshFor       = 6 * time.Hour
)

// The service serialises refreshes. Charge at completion, rounding expiry up
// to the next minute so no part of a transfer expires early.
type guideTraffic struct {
	minutes [61]struct{ minute, bytes int64 }
}

func (t *guideTraffic) charge(now time.Time, n int64) {
	minute := now.Unix() / 60
	slot := &t.minutes[minute%61]
	if slot.minute != minute {
		slot.minute = minute
		slot.bytes = 0
	}
	slot.bytes += n
}

func (t *guideTraffic) remaining(now time.Time, bulk bool) int64 {
	left := hourlyBytes
	if bulk {
		left -= stationReserve
	}
	for _, slot := range t.minutes {
		if slot.minute >= now.Unix()/60-60 {
			left -= slot.bytes
		}
	}
	return max(0, left)
}

type transferLimit struct {
	remaining int64
	exhausted bool
}
type limitKey struct{}

// All requests for a job, including the unwindowed fallback, share one
// allowance. Never publish a partial document or penalise a capped feed.
func (s *Service) download(ctx context.Context, run *refreshRun, j *job, selectStation stationSelector) (map[string]*station, string, error) {
	bulk := j.short == nil
	left := s.traffic.remaining(time.Now(), bulk)
	if left == 0 {
		return nil, "", errGuideBacklog
	}
	limit := &transferLimit{remaining: left}
	ctx = context.WithValue(ctx, limitKey{}, limit)
	before := run.receivedBytes
	stations, origin, err := s.fetch(withGuideBytes(ctx, &run.receivedBytes), j, run.now, selectStation)
	n := run.receivedBytes - before
	s.traffic.charge(time.Now(), n)
	if limit.exhausted {
		stations, origin, err = nil, "", errGuideBacklog
	}
	if n > 0 || limit.exhausted {
		kind := "bulk"
		if !bulk {
			kind = "station"
		}
		// A station lookup has no XMLTV URL. Group both station actions by
		// subscription, without retaining or logging credentials or query strings.
		id := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s", j.account, j.url)))
		slog.Debug("guide transfer", "feed_id", fmt.Sprintf("%x", id[:12]), "kind", kind, "received_bytes", n, "limited", limit.exhausted, "success", err == nil)
	}
	return stations, origin, err
}

// Reconsider freshness on each pass. A channel losing coverage must not
// wait for the longer interval of a formerly well-covered feed.
func (run *refreshRun) prioritiseBulk() {
	for _, j := range run.in.jobs {
		for id, c := range run.in.channels {
			if j.targets[id] || j.profiles[c.ch.ProfileID] {
				j.priority = max(j.priority, dayPriority(continuousDepth(c.old.Schedule, run.now)))
				if j.priority == 2 {
					break
				}
			}
		}
	}
	sort.SliceStable(run.in.jobs, func(i, k int) bool {
		return run.in.jobs[i].priority > run.in.jobs[k].priority
	})
}

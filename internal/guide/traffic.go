package guide

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const (
	hourlyBytes     int64 = 500_000_000
	stationReserve  int64 = 20_000_000
	coveredFreshFor       = 6 * time.Hour
)

// Refreshes are serial, but the monitor can read the same window concurrently.
type guideTraffic struct {
	mu      sync.Mutex
	minutes [61]trafficMinute
	active  *transferLimit
}

func (t *guideTraffic) chargeFeed(now time.Time, n int64, feed feedKey) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// A monitor read sees either progress or the final charge, never both.
	t.active = nil
	if n <= 0 {
		return
	}
	minute := now.Unix() / 60
	slot := t.bucket(minute)
	if slot.minute != minute {
		*slot = trafficMinute{minute: minute}
	}
	slot.bytes += n
	if slot.feeds == nil {
		slot.feeds = make(map[feedKey]int64)
	}
	if _, known := slot.feeds[feed]; known || len(slot.feeds) < maxMinuteFeeds {
		slot.feeds[feed] += n
	}
}

func (t *guideTraffic) remaining(now time.Time, bulk bool) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return max(0, allowance(bulk)-t.totalLocked(now, nil))
}

type transferLimit struct {
	feed      feedKey
	received  atomic.Int64
	remaining int64
	required  int64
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
	kind := "bulk"
	if !bulk {
		kind = "station"
	}
	// Station requests have no XMLTV URL. Group both actions by
	// subscription, retaining only the opaque ID in the monitor.
	id := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s", j.account, j.url)))
	feed := feedKey{id: fmt.Sprintf("%x", id[:12]), kind: kind}
	limit := &transferLimit{remaining: left, feed: feed}
	s.traffic.mu.Lock()
	s.traffic.active = limit
	s.traffic.mu.Unlock()
	ctx = context.WithValue(ctx, limitKey{}, limit)
	stations, origin, err := s.fetch(withGuideBytes(ctx, &run.receivedBytes), j, run.now, selectStation)
	n := limit.received.Load()
	s.traffic.chargeFeed(time.Now(), n, feed)
	if limit.exhausted {
		stations, origin, err = nil, "", errGuideBacklog
	}
	if bulk {
		key := bulkIdentity(j)
		if limit.exhausted {
			// A fallback may follow a windowed request. Include both bodies.
			required := n + limit.required
			if limit.required == 0 {
				required = max(unknownBulkBytes, 2*n)
			}
			s.bulk.observe(key, required, errGuideBacklog)
			run.waitForBulk(s.bulk.estimate(key))
		} else if n > 0 {
			s.bulk.observe(key, n, err)
		}
	}
	if n > 0 || limit.exhausted {
		slog.Debug("guide transfer", "feed_id", feed.id, "kind", kind, "received_bytes", n, "limited", limit.exhausted, "success", err == nil)
	}
	return stations, origin, err
}

// Reconsider freshness on each pass. A channel losing coverage must not
// wait for the longer interval of a formerly well-covered feed.
func (run *refreshRun) prioritiseBulk(history map[bulkKey]bulkSample) {
	active := make(map[bulkKey]bool, len(run.in.jobs))
	for _, j := range run.in.jobs {
		key := bulkIdentity(j)
		active[key] = true
		j.turn = history[key].turn
		for id, c := range run.in.channels {
			if j.targets[id] || j.profiles[c.ch.ProfileID] {
				j.priority = max(j.priority, dayPriority(continuousDepth(c.old.Schedule, run.now)))
				if j.priority == 2 {
					break
				}
			}
		}
	}
	// Retire departed subscriptions. Alternate accounts can reappear on
	// another pass when the primary source leaves a gap.
	for key := range history {
		if !active[key] && len(run.in.alternates[key.account]) == 0 {
			delete(history, key)
		}
	}
	sort.SliceStable(run.in.jobs, func(i, k int) bool {
		if run.in.jobs[i].priority == run.in.jobs[k].priority {
			return run.in.jobs[i].turn < run.in.jobs[k].turn
		}
		return run.in.jobs[i].priority > run.in.jobs[k].priority
	})
}

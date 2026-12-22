package guide

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"antennarr/internal/ingest"
)

const (
	bulkFreshFor     = 2 * time.Hour
	bulkFailureDelay = 15 * time.Minute
	bulkCacheEntries = 256
	bulkCacheBytes   = 256 << 20
	// Finish the current bounded request, then leave unstarted bulk jobs for
	// the next pass. Cached votes and individual gap refills can still run.
	bulkPassBytes = 512 << 20
)

type bulkKey struct {
	account int64
	url     [32]byte
}

func bulkIdentity(j *job) bulkKey {
	return bulkKey{j.account, sha256.Sum256([]byte(j.url))}
}

type bulkResult struct {
	stations map[string]*station
	origin   string
	due      time.Time
	size     int
	failed   bool
}

type bulkCache struct {
	history map[bulkKey]bulkSample
	turn    uint64
	entries map[bulkKey]bulkResult
	size    int
}

func (c *bulkCache) prune(now time.Time) {
	for k, v := range c.entries {
		if !now.Before(v.due) {
			delete(c.entries, k)
			c.size -= v.size
		}
	}
}

func (c *bulkCache) put(key bulkKey, result bulkResult, now time.Time) {
	c.prune(now)
	previous, exists := c.entries[key]
	if (!exists && len(c.entries) >= bulkCacheEntries) || c.size-previous.size+result.size > bulkCacheBytes {
		delete(c.entries, key)
		c.size -= previous.size
		return
	}
	if c.entries == nil {
		c.entries = make(map[bulkKey]bulkResult)
	}
	c.entries[key] = result
	c.size += result.size - previous.size
}

func bulkResultSize(stations map[string]*station) int {
	// Budget for the map, station structures, and spare slice capacity as well
	// as retained string bytes. Retain parsed listings only.
	size := 256
	for id, st := range stations {
		size += 256 + len(id) + len(st.logo) + cap(st.names)*16 + cap(st.programmes)*128
		for _, name := range st.names {
			size += len(name)
		}
		for _, p := range st.programmes {
			size += len(p.Title) + len(p.Subtitle) + len(p.Description) + len(p.Episode) + len(p.EpisodeSystem) + len(p.State)
		}
	}
	return size
}

func (s *Service) readBulk(ctx context.Context, run *refreshRun, j *job) (map[string]*station, string, bool, error) {
	key := bulkIdentity(j)
	selectStation := run.accountStations(j)
	now := time.Now()
	result, cached := s.bulk.entries[key]
	due := result.due
	if !result.failed && j.priority > 0 {
		due = due.Add(bulkFreshFor - coveredFreshFor)
	}
	if !run.force && cached && now.Before(due) {
		if result.failed {
			return nil, "", false, errGuideBackoff
		}
		// Account-scoped cached data still requires a current verified
		// subscription and the same URL. No connection slot is needed.
		if j.owner != nil {
			sub, err := s.store.GuideSubscription(ctx, *j.owner)
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, "", false, err
			}
			if err != nil || bulkSubscriptionURL(sub, j.owner.Kind) != j.url {
				return nil, "", false, errGuideChanged
			}
		}
		if bulkMatchesSelection(result, selectStation) {
			return result.stations, result.origin, true, nil
		}
	}
	if !run.force && run.receivedBytes >= bulkPassBytes {
		return nil, "", false, errGuideBacklog
	}
	need := s.bulk.estimate(key)
	if s.traffic.remaining(now, true) < need {
		run.waitForBulk(need)
		return nil, "", false, errGuideBacklog
	}
	stations, origin, err := s.download(ctx, run, j, selectStation)
	now = time.Now()
	if err == nil {
		s.bulk.put(key, bulkResult{stations: stations, origin: origin, size: bulkResultSize(stations), due: now.Add(coveredFreshFor)}, now)
	} else if !errors.Is(err, errGuideBacklog) && ctx.Err() == nil && !errors.Is(err, errGuideBusy) && !errors.Is(err, errGuideChanged) && ingest.FailureKind(err) != "provider_pacing" {
		s.bulk.put(key, bulkResult{failed: true, due: now.Add(bulkFailureDelay)}, now)
	}
	return stations, origin, false, err
}

func bulkMatchesSelection(result bulkResult, selectStation stationSelector) bool {
	for _, st := range result.stations {
		// A catalogue edit can now need a station omitted by the parser.
		// Reload that feed only; re-run all matches against the current inputs.
		if st.programmesSkipped && (selectStation == nil || selectStation(result.origin, st)) {
			return false
		}
	}
	return true
}

package engine

import (
	"antennarr/internal/catalog"
	"sort"
	"time"
)

// Only the channel controller reads or updates this history. A short check can
// put an evicted feed straight back at the front of the roster. Keep its recent
// playback failures across those absences, even on a long-running channel.
type retryHistory map[int64]playbackFailure

type playbackFailure struct {
	at    time.Time
	level int
}

const (
	maxRetryEntries = 256 // Covers a full 200-feed roster plus queued reserves.
	maxRetryLevel   = 4
	forgetFailure   = 10 * time.Minute
)

func (h retryHistory) failed(id int64, now time.Time) {
	f, known := h[id]
	if !known && len(h) >= maxRetryEntries {
		var oldest int64
		var at time.Time
		for key, entry := range h {
			if at.IsZero() || entry.at.Before(at) {
				oldest, at = key, entry.at
			}
		}
		delete(h, oldest)
	}
	if now.Sub(f.at) >= forgetFailure {
		f.level = 0
	}
	h[id] = playbackFailure{at: now, level: min(maxRetryLevel, f.level+1)}
}

// Rank within the existing quality tiers. These are preferences, never bans.
// A new failure within ten minutes doubles the time spent behind alternatives,
// from one minute up to eight. Normal roster order breaks ties.
func (h retryHistory) order(pool []catalog.Candidate, primary *feed, diversity bool, now time.Time) map[int64]int {
	if len(h) == 0 && (primary == nil || !diversity) {
		return nil
	}
	levels := make(map[int64]int, len(h))
	for id, f := range h {
		age := now.Sub(f.at)
		if age >= forgetFailure {
			delete(h, id)
		} else if age < time.Minute<<(f.level-1) {
			levels[id] = f.level
		}
	}
	// During recovery, break ties in favour of a standby on another host.
	// Never displace a working pair or delay promotion of a ready standby.
	var sameHost map[int64]bool
	if primary != nil && (diversity || len(levels) > 0) {
		host := catalog.ProviderKey(primary.candidate.Provider)
		sameHost = make(map[int64]bool, len(pool))
		for _, c := range pool {
			sameHost[c.StreamID] = catalog.ProviderKey(c.Provider) == host
		}
	}
	sort.SliceStable(pool, func(i, j int) bool {
		a, b := pool[i].StreamID, pool[j].StreamID
		if levels[a] != levels[b] {
			return levels[a] < levels[b]
		}
		return !sameHost[a] && sameHost[b]
	})
	return levels
}

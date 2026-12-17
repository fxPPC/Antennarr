package guide

import "time"

// Unmeasured feeds may be chunked or automatically decompressed. Don't
// spend the last 32 MiB on a speculative bulk read. Smaller known feeds
// remain eligible, as do the station lookups using their own reserve.
const unknownBulkBytes = 32 << 20

type bulkSample struct {
	bytes int64
	turn  uint64
}

func (b *bulkCache) estimate(key bulkKey) int64 {
	if n := b.history[key].bytes; n > 0 {
		// Leave room for schedule growth and for an EOF read on chunked bodies.
		return min(n+max(1, n/20), allowance(true))
	}
	return unknownBulkBytes
}

// Keep the rotation and size hints independently of the parsed cache.
// A budget deferral doesn't consume a turn, even if we received headers.
func (b *bulkCache) observe(key bulkKey, n int64, err error) {
	if b.history == nil {
		b.history = make(map[bulkKey]bulkSample)
	}
	v := b.history[key]
	if err != errGuideBacklog {
		b.turn++
		v.turn = b.turn
	}
	if err == nil || err == errGuideBacklog {
		v.bytes = n
	}
	b.history[key] = v
}

func (run *refreshRun) waitForBulk(need int64) {
	if run.bulkNeed == 0 || need < run.bulkNeed {
		run.bulkNeed = need
	}
}

func stationInterval(depth int64, limited, extended bool) int64 {
	switch {
	case extended:
		return 60
	case limited && depth <= daySeconds:
		return 3 * 60
	case depth > 36*60*60:
		return 6 * 60 * 60
	case depth > daySeconds:
		return 2 * 60 * 60
	default:
		return 15 * 60
	}
}

// Pick the earliest useful wake after a budget deferral. Recompute at
// completion because later jobs in this pass may have used more bytes.
func (s *Service) budgetRetry(run *refreshRun, now time.Time) time.Time {
	if run.bulkNeed == 0 && run.busyNeed == 0 {
		if s.traffic.remaining(now, false) == 0 {
			return s.traffic.availableAt(now, false, 1)
		}
		return time.Time{}
	}
	bulkAt := s.traffic.availableAt(now, true, run.bulkNeed)
	// A busy small feed may fit even while a larger feed has to wait.
	if run.busyNeed > 0 {
		busyAt := s.traffic.availableAt(now, true, run.busyNeed)
		if busyAt.Before(now.Add(time.Minute)) {
			busyAt = now.Add(time.Minute)
		}
		if run.bulkNeed == 0 || busyAt.Before(bulkAt) {
			bulkAt = busyAt
		}
	}
	// Station refills may still use the reserve while XMLTV is waiting.
	var stationAt time.Time
	if run.stationPending {
		stationAt = now.Add(time.Minute)
	}
	for _, c := range run.in.channels {
		if len(c.short) == 0 {
			continue
		}
		depth := run.coverageDepth(c)
		if depth >= refillDepth {
			continue
		}
		due := time.Unix(c.old.ShortChecked+stationInterval(depth, true, c.old.ExtendedPending), 0)
		if c.old.RefillBusy {
			due = now.Add(time.Minute)
		}
		if due.Unix() > run.now && (stationAt.IsZero() || due.Before(stationAt)) {
			stationAt = due
		}
	}
	if !stationAt.IsZero() {
		if capacity := s.traffic.availableAt(now, false, 1); capacity.After(stationAt) {
			stationAt = capacity
		}
		if stationAt.Before(bulkAt) {
			return stationAt
		}
	}
	return bulkAt
}

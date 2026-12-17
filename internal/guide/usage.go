package guide

import (
	"sort"
	"time"
)

// Well above the global API pacing limit. Even if a custom transport exceeds
// this many distinct feeds, every byte still counts against the allowance.
const maxMinuteFeeds = 256

type feedKey struct {
	id, kind string
}

type trafficMinute struct {
	minute, bytes int64
	feeds         map[feedKey]int64
}

type FeedUsage struct {
	FeedID        string `json:"feed_id"`
	Kind          string `json:"kind"`
	ReceivedBytes int64  `json:"received_bytes"`
}

type Bandwidth struct {
	LimitBytes          int64       `json:"limit_bytes"`
	UsedBytes           int64       `json:"used_bytes"`
	RemainingBytes      int64       `json:"remaining_bytes"`
	StationReserveBytes int64       `json:"station_reserve_bytes"`
	TopFeeds            []FeedUsage `json:"top_feeds"`
}

func allowance(bulk bool) int64 {
	if bulk {
		return hourlyBytes - stationReserve
	}
	return hourlyBytes
}

func (t *guideTraffic) bucket(minute int64) *trafficMinute {
	size := int64(len(t.minutes))
	return &t.minutes[(minute%size+size)%size]
}

// Keep the current minute and the previous 60. Expire charges at the
// start of the 61st following minute so none are released early.
func (t *guideTraffic) totalLocked(now time.Time, feeds map[feedKey]int64) int64 {
	var total int64
	for _, slot := range t.minutes {
		if slot.minute < now.Unix()/60-60 {
			continue
		}
		total += slot.bytes
		if feeds != nil {
			for key, n := range slot.feeds {
				feeds[key] += n
			}
		}
	}
	return total
}

// availableAt walks from newest to oldest. Once adding a minute would
// leave too little room, that minute and all earlier ones must expire.
func (t *guideTraffic) availableAt(now time.Time, bulk bool, need int64) time.Time {
	if need <= 0 {
		return now
	}
	left := allowance(bulk)
	if need > left {
		return time.Time{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	current := now.Unix() / 60
	for minute := current; minute >= current-60; minute-- {
		slot := t.bucket(minute)
		if slot.minute != minute {
			continue
		}
		left -= slot.bytes
		if left < need {
			return time.Unix((minute+61)*60, 0)
		}
	}
	return now
}

// Bandwidth includes the active lookup. Admission charges it once at completion.
func (s *Service) Bandwidth() Bandwidth {
	return s.traffic.snapshot(time.Now())
}

func (t *guideTraffic) snapshot(now time.Time) Bandwidth {
	feeds := make(map[feedKey]int64)
	t.mu.Lock()
	used := t.totalLocked(now, feeds)
	if t.active != nil {
		if n := t.active.received.Load(); n > 0 {
			used += n
			feeds[t.active.feed] += n
		}
	}
	t.mu.Unlock()

	ranked := make([]FeedUsage, 0, len(feeds))
	for key, n := range feeds {
		ranked = append(ranked, FeedUsage{FeedID: key.id, Kind: key.kind, ReceivedBytes: n})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].ReceivedBytes != ranked[j].ReceivedBytes {
			return ranked[i].ReceivedBytes > ranked[j].ReceivedBytes
		}
		return ranked[i].FeedID < ranked[j].FeedID
	})
	return Bandwidth{
		LimitBytes:          hourlyBytes,
		UsedBytes:           used,
		RemainingBytes:      max(0, hourlyBytes-used),
		StationReserveBytes: stationReserve,
		TopFeeds:            ranked[:min(5, len(ranked))],
	}
}

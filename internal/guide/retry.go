package guide

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"antennarr/internal/catalog"
)

// A retry can keep the previous pass's already matched votes. A changed
// mapping, pin, station hint, feed URL, or subscription starts a fresh pass.
// Exclude transient connection counts: acquiring a free slot is why we retry.
func guidePlan(in inputs, roster []catalog.GuideRoster, hints []catalog.GuideStationHint) [32]byte {
	h := sha256.New()
	e := json.NewEncoder(h)
	ids := make([]string, 0, len(in.channels))
	for id := range in.channels {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		c := in.channels[id]
		ch := c.ch
		ch.Sources = 0 // Counts include unverified mappings which cannot supply guides.
		_ = e.Encode(ch)
		_ = e.Encode(c.pin)
	}
	_ = e.Encode(in.feeds)
	// A free slot can select a different bulk owner even with identical memberships.
	owners := make(map[string]int64, len(in.jobs))
	for _, j := range in.jobs {
		owners[j.url] = j.account
	}
	_ = e.Encode(owners)
	// GuideRosters orders by current free slots; canonicalise the membership set.
	rows := slices.Clone(roster)
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].ChannelID != rows[j].ChannelID {
			return rows[i].ChannelID < rows[j].ChannelID
		}
		return rows[i].StreamID < rows[j].StreamID
	})
	for _, row := range rows {
		row.Limit = 0
		_ = e.Encode(row)
	}
	sort.Slice(hints, func(i, j int) bool {
		a, b := hints[i], hints[j]
		if a.ChannelID != b.ChannelID {
			return a.ChannelID < b.ChannelID
		}
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.Station != b.Station {
			return a.Station < b.Station
		}
		return a.Name < b.Name
	})
	_ = e.Encode(hints)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

type bulkKey struct {
	account int64
	url     string
}

func (s *Service) canReuseBulk(ctx context.Context, jobs map[bulkKey]*job) bool {
	for _, j := range jobs {
		if j.owner != nil {
			// The same stream may have renewed credentials or an expired account
			// after the last pass. Recheck authority without opening a connection.
			current, err := s.store.GuideSubscription(ctx, *j.owner)
			if err != nil || j.url != bulkSubscriptionURL(current, j.owner.Kind) {
				return false
			}
		}
	}
	return true
}

func (run *refreshRun) keepResults(prior *refreshRun) {
	run.retryUntil, run.completed = prior.retryUntil, prior.completed
	run.choices, run.origins = prior.choices, prior.origins
	run.perOrigin, run.ambiguous = prior.perOrigin, prior.ambiguous
	// The previous pass published its external station inventory. Only a new
	// successful response should replace that inventory.
	for _, j := range prior.completed {
		for id, c := range run.in.channels {
			if j.profiles[c.ch.ProfileID] || j.targets[id] {
				c.attempted = true
			}
		}
	}
	for id, choices := range run.choices {
		c := run.in.channels[id]
		for _, issue := range prior.in.channels[id].issues {
			if strings.HasSuffix(issue, " · "+noticeReason) {
				c.issues = append(c.issues, issue)
				c.reason = noticeReason
			}
		}
		for key, v := range choices {
			v.Now, v.Next = nowNext(v.programmes, run.now)
			choices[key] = v
			c.attempted = true
			c.matched = c.matched || v.Now != nil || v.Next != nil
		}
	}
}

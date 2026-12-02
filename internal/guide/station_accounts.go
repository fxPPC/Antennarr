package guide

import (
	"slices"
	"sort"

	"antennarr/internal/catalog"
)

// Prefer a subscription whose bulk guide already identified this station and
// supplied listings. An empty station API must still give other accounts a turn.
func (run *refreshRun) stationAccounts(c *channelInput) []catalog.GuideRoster {
	type stationKey struct{ origin, station string }
	witnessed := map[stationKey]bool{}
	observe := func(candidate Candidate) {
		for _, p := range []*Programme{candidate.Now, candidate.Next} {
			if p != nil && p.Stop > run.now {
				witnessed[stationKey{candidate.Source, norm(candidate.Station)}] = true
				return
			}
		}
	}
	for _, candidate := range c.old.Candidates {
		observe(candidate)
	}
	for _, candidate := range run.choices[c.ch.ID] {
		observe(candidate)
	}

	rostered := make(map[int64]bool, len(c.short))
	for _, r := range c.short {
		rostered[r.StreamID] = true
	}
	// Drop departed subscriptions and honour the last lookup from older snapshots.
	if len(c.old.TriedStreams) == 0 && rostered[c.old.LastStream] && c.old.LastStream != 0 {
		c.old.TriedStreams = []int64{c.old.LastStream}
	}
	c.old.TriedStreams = slices.DeleteFunc(c.old.TriedStreams, func(id int64) bool { return !rostered[id] })
	priority := make(map[int64]int, len(c.short))
	for _, r := range c.short {
		if c.old.ExtendedPending && r.StreamID == c.old.LastStream {
			continue // Finish the outstanding short/full pair on the same account.
		}
		priority[r.StreamID] = 1
		origin := catalog.ProviderKey(r.Provider)
		station := norm(shortStation(&r))
		if !witnessed[stationKey{origin, station}] && !witnessed[stationKey{run.origins[origin], station}] {
			priority[r.StreamID]++
		}
		if slices.Contains(c.old.TriedStreams, r.StreamID) {
			priority[r.StreamID] += 2
		}
	}
	rows := slices.Clone(c.short)
	sort.SliceStable(rows, func(i, j int) bool { return priority[rows[i].StreamID] < priority[rows[j].StreamID] })
	return rows
}

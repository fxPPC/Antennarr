package roster

import (
	"context"
	"sort"

	"antennarr/internal/catalog"
	"antennarr/internal/config"
)

// Try the least-covered channels first. Cycle through equally thin channels so
// a failing source cannot consume every recruitment turn for its group.
func (s *Service) recruit(ctx context.Context, channels []catalog.ChannelRoster, v config.Settings) bool {
	sort.Slice(channels, func(i, j int) bool {
		a, b := channels[i], channels[j]
		if a.Count != b.Count {
			return a.Count < b.Count
		}
		afterA, afterB := a.ChannelID > s.lastRecruitChannel, b.ChannelID > s.lastRecruitChannel
		if afterA != afterB {
			return afterA
		}
		return a.ChannelID < b.ChannelID
	})
	for _, ch := range channels {
		if ch.Count >= ch.Policy.Target {
			continue
		}
		pool, err := s.Store.RecruitmentCandidates(ch, false)
		if err != nil {
			s.report("Select recruitment candidate", err)
			return false
		}
		if len(pool) > 0 {
			s.lastRecruitChannel = ch.ChannelID
			s.probe(ctx, pool[0], v)
			return true
		}
	}
	return false
}

// Examine one full, single-provider roster per turn. Rotate even when there is no
// usable independent account, so an empty queue cannot starve another channel.
func (s *Service) checkIndependentReserve(ctx context.Context, channels []catalog.ChannelRoster, v config.Settings) bool {
	var first, next *catalog.ChannelRoster
	for i := range channels {
		ch := &channels[i]
		if ch.Providers != 1 || ch.Count < ch.Policy.Target {
			continue
		}
		if first == nil || ch.ChannelID < first.ChannelID {
			first = ch
		}
		if ch.ChannelID > s.lastIndependentChannel && (next == nil || ch.ChannelID < next.ChannelID) {
			next = ch
		}
	}
	if next == nil {
		next = first
	}
	if next == nil {
		return false
	}
	s.lastIndependentChannel = next.ChannelID
	pool, err := s.Store.RecruitmentCandidates(*next, true)
	if err != nil {
		s.report("Select independent provider for a full roster", err)
		return false
	}
	if len(pool) == 0 {
		return false
	}
	s.probe(ctx, pool[0], v)
	return true
}

package guide

import (
	"slices"

	"antennarr/internal/catalog"
)

type stationHintKey struct{ provider, profile, station string }

func (in *inputs) addStationHints(hints []catalog.GuideStationHint) {
	in.localIDs = make(map[stationHintKey][]string)
	type mapping struct{ channel, station string }
	firstProvider := make(map[mapping]string)
	for _, h := range hints {
		c := in.channels[h.ChannelID]
		if c == nil || !catalog.GuideAllowed(c.ch, h.Station, h.Name) {
			continue
		}
		host, station := catalog.ProviderKey(h.Provider), norm(h.Station)
		if host == "" || station == "" {
			continue
		}
		k := stationHintKey{host, c.ch.ProfileID, station}
		if !slices.Contains(in.localIDs[k], h.ChannelID) {
			in.localIDs[k] = append(in.localIDs[k], h.ChannelID)
		}
		// Numeric or arbitrary identifiers can mean different stations at
		// different providers. Share a native station ID only if its own
		// identity is clear and independent checked subscriptions agree.
		m := mapping{h.ChannelID, station}
		if firstProvider[m] == "" {
			firstProvider[m] = host
		} else if firstProvider[m] != host && catalog.PortableGuideID(c.ch, h.Station) {
			if in.knownIDs[c.ch.ProfileID] == nil {
				in.knownIDs[c.ch.ProfileID] = map[string][]string{}
			}
			addLabel(in.knownIDs[c.ch.ProfileID], station, h.ChannelID)
		}
	}
}

func (in *inputs) stationTargets(provider, profile, station string) []string {
	shared := in.knownIDs[profile][station]
	local := in.localIDs[stationHintKey{provider, profile, station}]
	if len(local) == 0 {
		return shared
	}
	if len(shared) == 0 || len(shared) == 1 && len(local) == 1 && shared[0] == local[0] {
		return local
	}
	return nil // This provider's catalogue and the tuner disagree about the ID.
}

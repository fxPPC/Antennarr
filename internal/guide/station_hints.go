package guide

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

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

var otherCallsign = regexp.MustCompile(`(?i)^[kw][a-z]{2,3}$`)

func confirmsCallsign(st *station, ch catalog.Channel) bool {
	if st == nil || st.namesTruncated || len(st.names) == 0 {
		return false
	}
	for _, name := range st.names {
		match := false
		for _, word := range strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			if strings.EqualFold(word, ch.Station) {
				match = true
			} else if otherCallsign.MatchString(word) {
				return false
			}
		}
		if !match || !catalog.GuideAllowed(ch, st.id, name) {
			return false
		}
	}
	return true
}

func (in *inputs) stationTargets(provider, profile, station string, st *station) []string {
	shared := in.knownIDs[profile][station]
	// A provider can carry this station's XMLTV on a different subscription
	// from its video. Require both the exact guide ID and a matching callsign
	// in every display name. Some feeds reuse an ID for different affiliates.
	if configured := in.callsignIDs[profile][station]; len(configured) == 1 && len(shared) == 0 {
		if confirmsCallsign(st, in.channels[configured[0]].ch) {
			shared = configured
		}
	}
	local := in.localIDs[stationHintKey{provider, profile, station}]
	if len(local) == 0 {
		return shared
	}
	if len(shared) == 0 || len(shared) == 1 && len(local) == 1 && shared[0] == local[0] {
		return local
	}
	return nil // This provider's catalogue and the tuner disagree about the ID.
}

// Require every display name on an account's XMLTV record to identify the
// same national service in this tuner. A single upstream ID can carry several
// names, including conflicting feeds. Local affiliates use their callsigns.
func (in *inputs) displayTargets(j *job, st *station) []string {
	if j.short != nil || j.owner == nil || st.namesTruncated || len(st.names) == 0 || len(in.displayIndex) == 0 {
		return nil
	}
	// A panel may list an abbreviated name before its full service name.
	nominated := map[string]string{}
	keys := make([]string, len(st.names))
	for i, name := range st.names {
		keys[i] = catalog.GuideDisplayKey(name)
		for profile, ids := range in.displayIndex[keys[i]] {
			if !j.scope[profile] {
				continue
			}
			previous, seen := nominated[profile]
			if len(ids) != 1 || (seen && previous != ids[0]) {
				nominated[profile] = ""
			} else {
				nominated[profile] = ids[0]
			}
		}
	}
	var targets []string
	for profile, id := range nominated {
		if id == "" {
			continue
		}
		c := in.channels[id]
		if !c.available {
			continue
		}
		ch := c.ch
		station := norm(st.id)
		local := in.localIDs[stationHintKey{j.budgetProvider, profile, station}]
		shared := in.knownIDs[profile][station]
		if (len(local) > 0 && (len(local) != 1 || local[0] != ch.ID)) ||
			(len(shared) > 0 && (len(shared) != 1 || shared[0] != ch.ID)) {
			continue
		}
		// Missing punctuation is corroboration only when the full sibling
		// label has the same feed variant, including East, West, and delays.
		var withoutPlus []string
		if strings.HasSuffix(ch.Name, "+") && len(st.names) > 1 {
			for i, name := range st.names {
				ids := in.displayIndex[keys[i]][profile]
				if len(ids) == 1 && ids[0] == ch.ID && strings.Count(name, "+") == 1 && catalog.GuideDisplayMatches(ch, st.id, name) {
					withoutPlus = append(withoutPlus, catalog.GuideDisplayKey(strings.Replace(name, "+", "", 1)))
				}
			}
		}
		match := true
		for i, name := range st.names {
			ids := in.displayIndex[keys[i]][profile]
			if len(ids) == 1 && ids[0] == ch.ID && catalog.GuideDisplayMatches(ch, st.id, name) {
				continue
			}
			if len(ids) == 0 && slices.Contains(withoutPlus, keys[i]) && catalog.GuideDisplayAbbreviation(ch, st.id, name) {
				continue
			}
			match = false
			break
		}
		if match {
			targets = append(targets, ch.ID)
		}
	}
	return targets
}

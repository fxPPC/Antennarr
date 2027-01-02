package ingest

import (
	"strings"

	"antennarr/internal/catalog/data"
)

// AmbiguousCountry preserves the difference between no country field and an
// invalid one without saving untrusted text or requiring a new database column.
const AmbiguousCountry = "Ambiguous country"

var playlistCountries = func() map[string]string {
	codes := make(map[string]string)
	for code, names := range data.Countries {
		switch code {
		case "eu", "qo", "xa", "xb", "zz": // Groups, pseudo-locales, and unknown.
			continue
		}
		for _, name := range names {
			if (len(name) == 2 || len(name) == 3) && strings.ToUpper(name) == name {
				codes[name] = strings.ToUpper(code)
			}
		}
	}
	return codes
}()

// A list of countries cannot disambiguate editions of a shared station.
// Use exact codes, including UK for GB, never a word inside a free-form tag.
func playlistCountry(raw string) string {
	code := strings.TrimSpace(raw)
	if len(code) != 2 && len(code) != 3 {
		return AmbiguousCountry
	}
	for i := range len(code) {
		if (code[i] < 'A' || code[i] > 'Z') && (code[i] < 'a' || code[i] > 'z') {
			return AmbiguousCountry
		}
	}
	if country := playlistCountries[strings.ToUpper(code)]; country != "" {
		return country
	}
	return AmbiguousCountry
}

// The same URL can appear under multiple headings or on separate pages. Never
// let the order of duplicate entries decide between two conflicting markets.
func mergePlaylistCountry(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "" || a == b:
		return a
	default:
		return AmbiguousCountry
	}
}

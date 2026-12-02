package ingest

import (
	"net/url"
	"strings"

	"antennarr/internal/netguard"
)

// The destination comes from the fetched playlist, including its final URL
// after redirects. Never append account credentials to an advertised guide.
func playlistGuide(base *url.URL, header string, httpsOnly bool) string {
	for _, m := range attr.FindAllStringSubmatch(header, -1) {
		switch strings.ToLower(m[1]) {
		case "x-tvg-url", "url-tvg":
		default:
			continue
		}
		for _, value := range strings.Split(m[2], ",") {
			u, err := exportReference(base, strings.TrimSpace(value))
			if err == nil && (!httpsOnly || u.Scheme == "https") && u.User == nil && netguard.URL(u) == nil {
				return u.String()
			}
		}
	}
	return ""
}

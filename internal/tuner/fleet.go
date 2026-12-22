package tuner

import (
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"antennarr/internal/logos"
	"database/sql"
	"errors"
	"net/http"
	"strings"
)

// Fleet routes one private listener to one saved profile. All devices reuse
// the template's stream manager, so limits are global and channel IDs (never
// overlapping guide numbers) are the upstream sharing key.
type Fleet struct {
	Store    *catalog.Store
	Template *Server
	Ports    config.TunerPorts
}

func (f *Fleet) Handler(offset int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		profile, err := f.Store.ProfileAtPort(offset)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "Tuner configuration unavailable", 503)
			return
		}
		if !profile.Enabled {
			http.Error(w, "Tuner disabled", 503)
			return
		}
		// Serve the cached PNG without rebuilding the lineup for every image.
		if strings.HasPrefix(r.URL.Path, "/logos/") {
			rev, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/logos/"), ".png")
			if !ok || len(rev) != 64 || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
				http.NotFound(w, r)
				return
			}
			data, err := f.Store.TunerLogo(r.Context(), profile.ID, rev)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			logos.Serve(w, r, rev, data)
			return
		}
		base, err := f.Ports.URL(f.Template.BaseURL, offset)
		if err != nil {
			http.Error(w, "Tuner address unavailable", 503)
			return
		}
		s := *f.Template
		s.BaseURL = base
		s.profileID = profile.ID
		s.FriendlyName = profile.Name
		if r.URL.Path == "/playlist.m3u" || r.URL.Path == "/guide.xml" {
			// Missing artwork must never prevent tuning or guide delivery.
			art, _ := f.Store.ChannelLogos(r.Context(), profile.ID)
			s.logoURLs = make(map[string]string, len(art))
			for id, logo := range art {
				s.logoURLs[id] = strings.TrimRight(base, "/") + "/logos/" + logo.Revision + ".png"
			}
		}
		s.Config.DeviceID = profile.EffectiveDeviceID(s.Config.DeviceID)
		selected, err := f.Store.TunerLineup(profile.ID)
		if err != nil {
			http.Error(w, "Tuner lineup unavailable", 503)
			return
		}
		channels := make([]config.Channel, 0, len(selected))
		for _, ch := range selected {
			channels = append(channels, config.Channel{ID: ch.ID, Number: ch.Number, Name: ch.Name})
		}
		s.ChannelList = func() []config.Channel { return channels }
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		s.TunerHandler().ServeHTTP(w, r)
	})
}

func tunerPath(path string) bool {
	switch path {
	case "/discover.json", "/lineup.json", "/lineup_status.json", "/lineup.post", "/device.xml", "/playlist.m3u", "/guide.xml":
		return true
	}
	return strings.HasPrefix(path, "/logos/") || strings.HasPrefix(path, "/auto/") || strings.HasPrefix(path, "/stream/")
}

// PrimaryHandler preserves the original device address and legacy protected
// admin routes, even if the primary tuner is disabled or explicitly removed.
func (f *Fleet) PrimaryHandler() http.Handler {
	device, administration := f.Handler(0), f.Template.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tunerPath(r.URL.Path) {
			device.ServeHTTP(w, r)
			return
		}
		administration.ServeHTTP(w, r)
	})
}

// FallbackHandler retains the legacy primary-device-only 5004 endpoint. A
// device without a port cannot disambiguate overlapping market guide numbers.
func (f *Fleet) FallbackHandler() http.Handler {
	device := f.Handler(0)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/auto/") {
			http.NotFound(w, r)
			return
		}
		device.ServeHTTP(w, r)
	})
}

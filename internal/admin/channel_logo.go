package admin

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"antennarr/internal/catalog"
	"antennarr/internal/logos"
)

type channelView struct {
	catalog.Channel
	LogoShared     int              `json:"logo_shared,omitempty"`
	CatalogueHosts int              `json:"catalogue_hosts"`
	Artwork        logos.Diagnostic `json:"artwork"`
	LogoSource     string           `json:"logo_source,omitempty"`
	LogoRevision   string           `json:"logo_revision,omitempty"`
	LogoCustom     bool             `json:"logo_custom,omitempty"`
}

func (a *API) channelLogo(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	profile, id := q.Get("profile_id"), q.Get("id")
	if profile == "" || id == "" || len(id) > 100 {
		failure(w, 400, "Choose a tuner and channel")
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		rev, data, err := a.Store.AdminLogo(r.Context(), profile, id)
		if err != nil || (q.Has("v") && q.Get("v") != rev) {
			http.NotFound(w, r)
			return
		}
		if !q.Has("v") {
			w.Header().Set("Cache-Control", "private, no-cache")
		}
		logos.Serve(w, r, rev, data)
		return
	}
	var data []byte
	switch r.Method {
	case http.MethodDelete:
		// Only an explicit DELETE restores automatic selection.
	case http.MethodPost:
		// Bound concurrent decodes as well as individual upload sizes.
		if !a.logoUpload.CompareAndSwap(false, true) {
			failure(w, 409, "Another logo is being uploaded. Try again shortly.")
			return
		}
		defer a.logoUpload.Store(false)
		var err error
		data, err = logos.Normalise(r.Body)
		if errors.Is(err, logos.ErrTooLarge) {
			failure(w, 413, err.Error())
			return
		}
		if err != nil {
			failure(w, 400, err.Error())
			return
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	err := a.Store.SetCustomLogo(r.Context(), profile, id, data)
	if errors.Is(err, sql.ErrNoRows) {
		failure(w, 404, "Channel not found")
		return
	}
	if err != nil {
		failure(w, 500, "Could not save the channel logo")
		return
	}
	response(w, map[string]bool{"ok": true})
}

// The last worker pass may predate an upload, removal or account change.
// The visible cache, not the last download attempt, determines availability.
func channelArtwork(c catalog.Channel, logo catalog.LogoInfo, snapshot map[string]logos.Diagnostic, profileEnabled bool) (string, logos.Diagnostic) {
	if logo.Custom {
		return "custom", logos.Diagnostic{State: "ready"}
	}
	d, known := snapshot[c.ID]
	if logo.Revision != "" {
		source := "stream"
		if strings.HasPrefix(logo.Source, "guide:") {
			source = "guide"
		}
		if !known {
			d.State = "ready"
		}
		return source, d
	}
	if !c.Enabled || !profileEnabled {
		return "", logos.Diagnostic{State: "disabled"}
	}
	if snapshot == nil || d.State == "ready" {
		return "", logos.Diagnostic{State: "pending"}
	}
	if !known {
		return "", logos.Diagnostic{State: "missing"}
	}
	return "", d
}

// Compare final image revisions within each tuner. Different links can return
// identical placeholders. Keep manual choices out of automatic warnings.
func flagSharedArtwork(channels []channelView) {
	type key struct{ profile, revision string }
	uses := map[key]int{}
	for _, c := range channels {
		if c.Enabled && !c.LogoCustom && c.LogoRevision != "" {
			uses[key{c.ProfileID, c.LogoRevision}]++
		}
	}
	for i, c := range channels {
		if n := uses[key{c.ProfileID, c.LogoRevision}]; n > 1 && c.Enabled && !c.LogoCustom {
			channels[i].LogoShared = n
		}
	}
}

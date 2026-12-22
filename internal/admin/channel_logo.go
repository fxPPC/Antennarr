package admin

import (
	"database/sql"
	"errors"
	"net/http"

	"antennarr/internal/catalog"
	"antennarr/internal/logos"
)

type channelView struct {
	catalog.Channel
	LogoRevision string `json:"logo_revision,omitempty"`
	LogoCustom   bool   `json:"logo_custom,omitempty"`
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

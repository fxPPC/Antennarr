package admin

import (
	"antennarr/internal/catalog"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
)

func (a *API) rosterSummary(w http.ResponseWriter, r *http.Request) {
	var v catalog.RosterSummary
	var e error
	if id := r.URL.Query().Get("profile_id"); id != "" {
		v, e = a.Store.RosterStateForProfile(id)
	} else if r.URL.Query().Get("queue") == "1" {
		v, e = a.Store.RosterSummary()
	} else {
		v, e = a.Store.RosterState()
	}
	if e != nil {
		failure(w, 500, "Roster unavailable")
		return
	}
	response(w, v)
}
func (a *API) rosterEntries(w http.ResponseWriter, r *http.Request) {
	v, e := a.Store.RosterEntries(r.PathValue("id"))
	if e != nil {
		failure(w, 500, "Roster unavailable")
		return
	}
	response(w, v)
}
func (a *API) rosterPolicy(w http.ResponseWriter, r *http.Request) {
	var p catalog.RosterPolicy
	if !decode(w, r, &p) {
		return
	}
	if a.Store.SaveChannelPolicy(r.PathValue("id"), p) != nil {
		failure(w, 400, "Invalid roster policy")
		return
	}
	response(w, map[string]bool{"saved": true})
}
func inputOffset(r *http.Request) (int, error) {
	raw := r.URL.Query().Get("offset")
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseUint(raw, 10, 31)
	return int(value), err
}

func (a *API) inputAccounts(w http.ResponseWriter, r *http.Request) {
	offset, err := inputOffset(r)
	if err != nil {
		failure(w, 400, "Invalid page offset")
		return
	}
	v, e := a.Store.FilteredInputPage(r.Context(), r.URL.Query().Get("q"), r.URL.Query().Get("status"), offset)
	if errors.Is(e, catalog.ErrInvalidSearch) {
		failure(w, 400, "Invalid search; use a positive account/stream ID or up to 120 characters")
		return
	}
	if errors.Is(e, catalog.ErrInvalidAccountStatus) {
		failure(w, 400, "Invalid account status")
		return
	}
	if e != nil {
		failure(w, 500, "Queue unavailable")
		return
	}
	response(w, v)
}

func (a *API) inputAccount(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		failure(w, 400, "Invalid account ID")
		return
	}
	offset, err := inputOffset(r)
	if err != nil {
		failure(w, 400, "Invalid page offset")
		return
	}
	v, err := a.Store.InputAccount(r.Context(), id, offset)
	if errors.Is(err, sql.ErrNoRows) {
		failure(w, 404, "Account unavailable")
		return
	}
	if err != nil {
		failure(w, 500, "Account details unavailable")
		return
	}
	response(w, v)
}

func (a *API) events(w http.ResponseWriter, r *http.Request) {
	v, e := a.Store.RecentRosterEvents()
	if e != nil {
		failure(w, 500, "Events unavailable")
		return
	}
	response(w, v)
}

func (a *API) clearQueue(w http.ResponseWriter, r *http.Request) {
	var v struct {
		Confirmed bool `json:"confirmed"`
	}
	if !decode(w, r, &v) {
		return
	}
	if !v.Confirmed {
		failure(w, 400, "Confirm queue removal first")
		return
	}
	if a.WithChecksPaused == nil || a.WithProtectedAccounts == nil || a.DataRoot == "" {
		failure(w, 503, "Queue clearing unavailable")
		return
	}
	var removed catalog.QueueClear
	e := a.WithChecksPaused(func() error {
		var e error
		return a.WithProtectedAccounts(func(ids []int64) error { removed, e = a.Store.ClearQueue(ids); return e })
	})
	if e != nil {
		failure(w, 500, "Could not clear queue; existing rosters are preserved")
		return
	}
	response(w, map[string]any{"removed": removed})
}

func (a *API) excludedStreams(w http.ResponseWriter, r *http.Request) {
	v, e := a.Store.ExcludedStreams(r.PathValue("id"))
	if e != nil {
		failure(w, 500, "Excluded streams unavailable")
		return
	}
	response(w, v)
}

func (a *API) outputSearch(w http.ResponseWriter, r *http.Request) {
	if len(r.URL.Query().Get("q")) > 120 {
		failure(w, 400, "Search is too long")
		return
	}
	v, e := a.Store.SearchOutput(r.URL.Query().Get("q"))
	if errors.Is(e, catalog.ErrInvalidSearch) {
		failure(w, 400, "Invalid search ID")
		return
	}
	if e != nil {
		failure(w, 500, "Search unavailable")
		return
	}
	response(w, v)
}

package admin

import (
	"antennarr/internal/autofeed"
	"errors"
	"net/http"
)

func (a *API) autofeedStatus(w http.ResponseWriter, r *http.Request) {
	if a.Autofeed == nil {
		failure(w, http.StatusServiceUnavailable, "Autofeed is unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response(w, a.Autofeed.View())
}

func (a *API) saveAutofeed(w http.ResponseWriter, r *http.Request) {
	if a.Autofeed == nil {
		failure(w, http.StatusServiceUnavailable, "Autofeed is unavailable")
		return
	}
	var update autofeed.SettingsUpdate
	if !decode(w, r, &update) {
		return
	}
	if err := a.Autofeed.Save(update); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, autofeed.ErrSave) {
			status = http.StatusInternalServerError
		}
		failure(w, status, err.Error())
		return
	}
	a.autofeedStatus(w, r)
}

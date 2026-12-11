package admin

import (
	"antennarr/internal/config"
	"net/http"
)

type moduleUpdate struct {
	Action  string                 `json:"action"`
	Module  *config.AutofeedModule `json:"module,omitempty"`
	Enabled bool                   `json:"enabled,omitempty"`
}

func (a *API) autofeedStatus(w http.ResponseWriter, r *http.Request) {
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	state, err := config.LoadAutofeedModule(a.DataRoot)
	if err != nil {
		failure(w, http.StatusInternalServerError, "Could not read Autofeed module")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response(w, state)
}

func (a *API) saveAutofeed(w http.ResponseWriter, r *http.Request) {
	var update moduleUpdate
	if !decode(w, r, &update) {
		return
	}
	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	var state config.AutofeedModuleState
	switch update.Action {
	case "install":
		if update.Module == nil || update.Enabled {
			failure(w, http.StatusBadRequest, "Upload a module; new modules start disabled")
			return
		}
		state.Module = update.Module
	case "remove":
		if update.Module != nil || update.Enabled {
			failure(w, http.StatusBadRequest, "Invalid removal request")
			return
		}
	case "enable":
		if update.Module != nil {
			failure(w, http.StatusBadRequest, "Invalid enable request")
			return
		}
		var err error
		state, err = config.LoadAutofeedModule(a.DataRoot)
		if err != nil {
			failure(w, http.StatusInternalServerError, "Could not read Autofeed module")
			return
		}
		state.Enabled = update.Enabled
	default:
		failure(w, http.StatusBadRequest, "Unknown module action")
		return
	}
	if err := state.Validate(); err != nil {
		failure(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := config.SaveAutofeedModule(a.DataRoot, state); err != nil {
		failure(w, http.StatusInternalServerError, "Could not save Autofeed module")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response(w, state)
}

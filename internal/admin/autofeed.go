package admin

import (
	"antennarr/internal/config"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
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
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if err != nil || !utf8.Valid(body) || checkModuleJSON(json.NewDecoder(bytes.NewReader(body)), 0) != nil {
		failure(w, http.StatusBadRequest, "Invalid Autofeed request or duplicate property")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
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

// checkModuleJSON checks property uniqueness before the typed decoder checks
// field names and types. Eight levels is more than the module document needs.
func checkModuleJSON(d *json.Decoder, depth int) error {
	if depth > 8 {
		return errors.New("Autofeed JSON is too deeply nested")
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			name := strings.ToUpper(key.(string))
			if seen[name] {
				return errors.New("Duplicate Autofeed JSON property")
			}
			seen[name] = true
			if err := checkModuleJSON(d, depth+1); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for d.More() {
			if err := checkModuleJSON(d, depth+1); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = d.Token()
	return err
}

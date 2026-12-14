package admin

import (
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

type moduleUpdate struct {
	Action     string                 `json:"action"`
	Module     *config.AutofeedModule `json:"module,omitempty"`
	Enabled    bool                   `json:"enabled,omitempty"`
	Connection *autofeedBinding       `json:"connection,omitempty"`
}

type autofeedBinding struct {
	Name   string `json:"name"`
	Origin string `json:"origin"`
	Token  string `json:"token"`
}

type autofeedView struct {
	Module        *config.AutofeedModule `json:"module"`
	Enabled       bool                   `json:"enabled"`
	Connection    string                 `json:"connection,omitempty"`
	Origin        string                 `json:"origin,omitempty"`
	Approved      bool                   `json:"approved,omitempty"`
	Queue         *int                   `json:"queue,omitempty"`
	Refreshed     *time.Time             `json:"refreshed,omitempty"`
	Next          *time.Time             `json:"next,omitempty"`
	Reason        string                 `json:"reason,omitempty"`
	ListID        string                 `json:"list_id,omitempty"`
	Revision      int                    `json:"revision,omitempty"`
	JobID         int64                  `json:"job_id,omitempty"`
	Job           *catalog.ImportJob     `json:"job,omitempty"`
	RetryRequired bool                   `json:"retry_required,omitempty"`
}

func (a *API) autofeedView(state config.AutofeedModuleState) autofeedView {
	v := autofeedView{Module: state.Module, Enabled: state.Enabled}
	if state.Module != nil && state.Module.Feed != nil {
		v.Origin, _ = autofeedOrigin(state.Module.Feed.URL)
	}
	if c := state.Connection; c != nil {
		v.Connection, v.Origin, v.Approved = c.Name, c.Origin, c.Approved
	}
	if f := state.FeedState; f != nil {
		v.Queue, v.ListID, v.Revision, v.JobID = f.Queue, f.LatestID, f.LatestRevision, f.JobID
		if !f.Refreshed.IsZero() {
			v.Refreshed = &f.Refreshed
		}
		if !f.Next.IsZero() {
			v.Next = &f.Next
		}
		v.Reason, v.RetryRequired = f.Reason, f.AuthPaused
		if f.JobID != 0 && a.Store != nil {
			if job, err := a.Store.ImportJob(f.JobID); err == nil {
				v.Job = &job
			}
		}
	}
	if state.Module != nil && state.Module.Feed != nil && !state.Enabled {
		v.Reason = "Feed disabled"
		if !v.Approved {
			v.Reason = "Approve a provider connection to enable this feed"
		}
	}
	return v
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
	response(w, a.autofeedView(state))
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
	state, loadErr := config.LoadAutofeedModule(a.DataRoot)
	if loadErr != nil && update.Action != "install" && update.Action != "remove" {
		failure(w, http.StatusInternalServerError, "Could not read Autofeed module")
		return
	}
	if update.Action != "bind" && update.Connection != nil {
		failure(w, http.StatusBadRequest, "Provider credentials can only be supplied when binding a feed")
		return
	}
	switch update.Action {
	case "install":
		if update.Module == nil || update.Enabled {
			failure(w, http.StatusBadRequest, "Upload a module; new modules start disabled")
			return
		}
		sameIndex := loadErr == nil && state.Module != nil && state.Module.Feed != nil &&
			update.Module.Feed != nil && state.Module.Feed.URL == update.Module.Feed.URL &&
			state.Module.Feed.Format == update.Module.Feed.Format
		if !sameIndex {
			state = config.AutofeedModuleState{}
		} else if state.Connection != nil {
			state.Connection.Approved = false
		}
		state.Module, state.Enabled = update.Module, false
	case "remove":
		if update.Module != nil || update.Enabled {
			failure(w, http.StatusBadRequest, "Invalid removal request")
			return
		}
		state = config.AutofeedModuleState{}
	case "enable":
		if update.Module != nil {
			failure(w, http.StatusBadRequest, "Invalid enable request")
			return
		}
		state.Enabled = update.Enabled
	case "bind":
		b := update.Connection
		if b == nil || update.Module != nil || update.Enabled || state.Module == nil || state.Module.Feed == nil ||
			strings.TrimSpace(b.Name) == "" || len(b.Name) > 120 || len(b.Token) > 4096 ||
			strings.IndexFunc(b.Token, func(c rune) bool { return c < '!' || c > '~' }) >= 0 {
			failure(w, http.StatusBadRequest, "Supply a provider connection name, approved HTTPS origin and access token")
			return
		}
		origin, err := autofeedOrigin(state.Module.Feed.URL)
		if err != nil || b.Origin != origin {
			failure(w, http.StatusBadRequest, "The approved origin must match the installed feed")
			return
		}
		c := state.Connection
		if c == nil || c.Name != b.Name || c.Origin != origin {
			if b.Token == "" {
				failure(w, http.StatusBadRequest, "A token is required for a new provider connection")
				return
			}
			var id [16]byte
			if _, err := rand.Read(id[:]); err != nil {
				failure(w, http.StatusInternalServerError, "Could not create a provider connection")
				return
			}
			c = &config.AutofeedConnection{ID: hex.EncodeToString(id[:]), Name: b.Name, Origin: origin}
			state.FeedState = nil
		}
		if b.Token != "" {
			c.Token = b.Token
		}
		c.Approved, state.Connection, state.Enabled = true, c, false
		if state.FeedState != nil {
			state.FeedState.AuthPaused, state.FeedState.Failures = false, 0
			state.FeedState.ETag, state.FeedState.Index = "", nil
		}
	case "unbind":
		if update.Module != nil || update.Enabled || state.Connection == nil {
			failure(w, http.StatusBadRequest, "No provider connection to remove")
			return
		}
		state.Connection, state.FeedState, state.Enabled = nil, nil, false
	case "retry":
		if update.Module != nil || update.Enabled || state.FeedState == nil {
			failure(w, http.StatusBadRequest, "No feed attempt to retry")
			return
		}
		state.FeedState.AuthPaused, state.FeedState.Failures = false, 0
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
	a.autofeedGeneration++
	if a.autofeedCancel != nil {
		a.autofeedCancel()
	}
	response(w, a.autofeedView(state))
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

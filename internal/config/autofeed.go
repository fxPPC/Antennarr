package config

import (
	"antennarr/internal/netguard"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// AutofeedModule is declarative provider information. It cannot execute code,
// issue network requests, or submit accounts to the importer.
type AutofeedModule struct {
	SchemaVersion int              `json:"schema_version"`
	Name          string           `json:"name"`
	Provider      string           `json:"provider"`
	Version       string           `json:"version"`
	Notices       []AutofeedNotice `json:"notices,omitempty"`
	Feed          *AutofeedFeed    `json:"feed,omitempty"`
}

// AutofeedFeed describes an index. The module grants no access to it.
type AutofeedFeed struct {
	URL             string `json:"url"`
	Format          string `json:"format"`
	RefillThreshold int    `json:"refill_threshold"`
	PacingSeconds   *int   `json:"pacing_seconds,omitempty"`
	MaxAgeDays      *int   `json:"max_age_days,omitempty"`
}

func (f AutofeedFeed) validate() error {
	u, err := url.Parse(f.URL)
	if len(f.URL) > 2048 || err != nil || u.Scheme != "https" || u.User != nil ||
		strings.Contains(f.URL, "#") || netguard.URL(u) != nil {
		return errors.New("Feed URL must be an absolute public HTTPS URL without user information or a fragment (maximum 2048 bytes)")
	}
	if f.Format != "antennarr-account-list-index-v1" {
		return errors.New("Unsupported Autofeed index format")
	}
	if f.RefillThreshold < 1 || f.RefillThreshold > 1000000 {
		return errors.New("Feed refill_threshold must be between 1 and 1000000")
	}
	if f.PacingSeconds != nil && (*f.PacingSeconds < 1 || *f.PacingSeconds > 86400) {
		return errors.New("Feed pacing_seconds must be between 1 and 86400")
	}
	if f.MaxAgeDays != nil && (*f.MaxAgeDays < 1 || *f.MaxAgeDays > 365) {
		return errors.New("Feed max_age_days must be between 1 and 365")
	}
	return nil
}

type AutofeedNotice struct {
	Title   string `json:"title"`
	Message string `json:"message"`
}

type AutofeedModuleState struct {
	Module  *AutofeedModule `json:"module"`
	Enabled bool            `json:"enabled"`
}

// Use a different filename so legacy settings are never automatically loaded.
const autofeedModuleFile = "autofeed-module.json"

func (m AutofeedModule) Validate() error {
	if m.SchemaVersion != 2 {
		return errors.New("Unsupported Autofeed module schema version")
	}
	for _, field := range []string{m.Name, m.Provider, m.Version} {
		if strings.TrimSpace(field) == "" || len(field) > 120 {
			return errors.New("Name, provider and version are required (maximum 120 bytes each)")
		}
	}
	if len(m.Notices) > 100 {
		return errors.New("A module may contain at most 100 notices")
	}
	for _, notice := range m.Notices {
		if strings.TrimSpace(notice.Title) == "" || len(notice.Title) > 200 ||
			strings.TrimSpace(notice.Message) == "" || len(notice.Message) > 2000 {
			return errors.New("Invalid module notice")
		}
	}
	if m.Feed != nil {
		return m.Feed.validate()
	}
	return nil
}

func (s AutofeedModuleState) Validate() error {
	if s.Module == nil {
		if s.Enabled {
			return errors.New("Install an Autofeed module first")
		}
		return nil
	}
	if s.Enabled && s.Module.Feed != nil {
		return errors.New("Provider feeds cannot be enabled until authenticated provider connections are supported")
	}
	return s.Module.Validate()
}

func LoadAutofeedModule(root string) (AutofeedModuleState, error) {
	var state AutofeedModuleState
	b, err := os.ReadFile(filepath.Join(root, "config", autofeedModuleFile))
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(b, &state); err != nil {
		return AutofeedModuleState{}, err
	}
	// The preview format is retired. Preserve the file until the operator
	// installs a replacement, while exposing an empty slot in the admin UI.
	if state.Module != nil && state.Module.SchemaVersion == 1 {
		return AutofeedModuleState{}, nil
	}
	return state, state.Validate()
}

func SaveAutofeedModule(root string, state AutofeedModuleState) error {
	if err := state.Validate(); err != nil {
		return err
	}
	return saveConfigJSON(root, autofeedModuleFile, state)
}

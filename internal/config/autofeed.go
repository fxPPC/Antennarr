package config

import (
	"encoding/json"
	"errors"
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
	if m.SchemaVersion != 1 {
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
	return nil
}

func (s AutofeedModuleState) Validate() error {
	if s.Module == nil {
		if s.Enabled {
			return errors.New("Install an Autofeed module first")
		}
		return nil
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
	return state, state.Validate()
}

func SaveAutofeedModule(root string, state AutofeedModuleState) error {
	if err := state.Validate(); err != nil {
		return err
	}
	return saveConfigJSON(root, autofeedModuleFile, state)
}

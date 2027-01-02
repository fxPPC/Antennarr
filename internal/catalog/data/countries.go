// Package data shares the bundled country metadata between playlist import and matching.
package data

import (
	_ "embed"
	"encoding/json"
)

//go:embed countries.json
var countryData []byte

// Countries contains the read-only country codes and aliases used by the matcher.
var Countries = func() map[string][]string {
	var records map[string][]string
	if err := json.Unmarshal(countryData, &records); err != nil {
		panic("invalid embedded country metadata")
	}
	return records
}()

package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type AutofeedSettings struct {
	Enabled         bool   `json:"enabled"`
	Authorised      bool   `json:"authorised"`
	Subreddit       string `json:"subreddit"`
	RefillThreshold int    `json:"refill_threshold"`
	PacingSeconds   int    `json:"pacing_seconds"`
	MaxAgeDays      int    `json:"max_age_days"`
}

type Autofeed struct {
	AutofeedSettings
	APIKey string `json:"api_key,omitempty"`
}

const autofeedConfigFile = "autofeed.json"

var subredditName = regexp.MustCompile(`^[A-Za-z0-9_]{1,21}$`)

func LoadAutofeed(root string) (Autofeed, error) {
	c := Autofeed{AutofeedSettings: AutofeedSettings{RefillThreshold: 5000, PacingSeconds: 63, MaxAgeDays: 10}}
	b, err := os.ReadFile(filepath.Join(root, "config", autofeedConfigFile))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err = json.Unmarshal(b, &c); err != nil {
		return c, errors.New("Autofeed settings contain invalid JSON")
	}
	return c, c.Validate()
}

func (c Autofeed) Validate() error {
	if c.RefillThreshold < 1 || c.RefillThreshold > 1000000 {
		return errors.New("Enter a refill threshold between 1 and 1,000,000")
	}
	if c.PacingSeconds < 1 || c.PacingSeconds > 86400 || c.MaxAgeDays < 1 || c.MaxAgeDays > 365 {
		return errors.New("Enter pacing between 1 and 86,400 seconds and a maximum age between 1 and 365 days")
	}
	if c.Subreddit != "" && !subredditName.MatchString(c.Subreddit) {
		return errors.New("Enter a single subreddit name")
	}
	if len(c.APIKey) > 1024 || strings.ContainsFunc(c.APIKey, func(r rune) bool { return r < '!' || r > '~' }) {
		return errors.New("Enter a valid Redlisten API key")
	}
	if c.Enabled && (!c.Authorised || c.Subreddit == "" || c.APIKey == "") {
		return errors.New("Enabling Autofeed requires a subreddit, a Redlisten API key, and authorisation")
	}
	return nil
}

func SaveAutofeed(root string, c Autofeed) error {
	if err := c.Validate(); err != nil {
		return err
	}
	return saveConfigJSON(root, autofeedConfigFile, c)
}

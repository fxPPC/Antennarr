package logos

import (
	"crypto/sha256"
	"errors"
	"maps"
	"time"

	"antennarr/internal/catalog"
)

// Diagnostic is a snapshot of the last background pass. Never expose a provider
// URL, URL fingerprint, transport error or host name to a dashboard reader.
type Diagnostic struct {
	State   string `json:"state"`
	Choices int    `json:"choices,omitempty"`
	Issue   string `json:"issue,omitempty"`
	RetryAt int64  `json:"retry_at,omitempty"`
}

type retryWindow struct {
	until time.Time
	issue string
}

var errNetwork = errors.New("logo request failed")

type httpFailure int

func (httpFailure) Error() string { return "logo request returned an HTTP error" }

func issueFor(err error) string {
	switch {
	case errors.Is(err, errNetwork), errors.Is(err, errImageRead):
		return "network"
	case errors.Is(err, ErrTooLarge), errors.Is(err, errDimensions):
		return "oversize"
	case errors.Is(err, httpFailure(404)), errors.Is(err, httpFailure(410)):
		return "not_found"
	case errors.Is(err, httpFailure(429)):
		return "rate_limit"
	}
	var status httpFailure
	if errors.As(err, &status) {
		return "http"
	}
	return "invalid_image"
}

// Diagnostics is read-only. A nil result means the first pass has not run.
// Only the worker reads retry and hostRetry. The UI gets a small value copy.
func (s *Service) Diagnostics() map[string]Diagnostic {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.diagnostics)
}

// Choose the first eligible link. Report the earliest possible retry across
// alternatives, respecting both the per-link and provider deadlines.
func (s *Service) choose(now time.Time, options []string, guide string, current catalog.LogoInfo) (string, Diagnostic) {
	d := Diagnostic{State: "missing", Choices: len(options)}
	for _, raw := range options {
		if raw == "" {
			continue
		}
		wait := s.retry[sha256.Sum256([]byte(raw))]
		if until := s.hostRetry[catalog.ProviderKey(raw)]; until.After(wait.until) {
			wait = retryWindow{until, "rate_limit"}
		}
		if now.Before(wait.until) {
			if d.RetryAt == 0 || wait.until.Unix() < d.RetryAt {
				d.State, d.Issue, d.RetryAt = "retry", wait.issue, wait.until.Unix()
			}
			continue
		}
		if current.Fresh(raw, raw == guide, now) {
			return "", Diagnostic{State: "ready", Choices: len(options)}
		}
		d.State, d.RetryAt = "queued", 0
		return raw, d
	}
	return "", d
}

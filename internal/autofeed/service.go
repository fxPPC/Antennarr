// Package autofeed supplies Redlisten URLs to Antennarr's shared importer.
package autofeed

import (
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

type Host interface {
	QueuedAccountCount() (int, error)
	SubmitAutofeed(url, key string) (catalog.ImportJob, error)
	AutofeedReplay(url, key string) (bool, error)
	LatestAutofeedJob() (catalog.ImportJob, error)
}

type SettingsUpdate struct {
	config.AutofeedSettings
	APIKey      string `json:"api_key"`
	ClearAPIKey bool   `json:"clear_api_key"`
}

type Result struct {
	ID               int64  `json:"job_id"`
	State            string `json:"state"`
	AccountsAdded    int    `json:"accounts_added"`
	AccountsExisting int    `json:"accounts_existing"`
	FailedItems      int    `json:"failed_items"`
}

type Event struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

type Status struct {
	QueueCount    *int       `json:"queue_count"`
	NextFeedCheck *time.Time `json:"next_feed_check"`
	Message       string     `json:"message"`
	Result        *Result    `json:"result"`
	Log           []Event    `json:"log"`
}

type View struct {
	Settings  config.AutofeedSettings `json:"settings"`
	KeySet    bool                    `json:"key_set"`
	Available bool                    `json:"available"`
	Status    Status                  `json:"status"`
}

type Service struct {
	host Host
	find findCandidate
	root string
	wake chan struct{}

	mu          sync.Mutex
	settings    config.Autofeed
	version     uint64
	status      Status
	loadErr     bool
	blocked     bool
	lastAttempt time.Time
	retryUntil  time.Time
	feedBackoff time.Duration
	pending     candidate
}

const (
	jobPoll          = 2 * time.Second
	firstFeedBackoff = 15 * time.Minute
	maxFeedBackoff   = 6 * time.Hour
)

func Open(root string, host Host) *Service {
	settings, err := config.LoadAutofeed(root)
	service := &Service{
		host: host, find: newRedlisten().find, root: root, wake: make(chan struct{}, 1),
		settings: settings, loadErr: err != nil,
		status: Status{Message: "Checking Autofeed status."},
	}
	if service.loadErr {
		service.message("Stored Autofeed settings could not be read. Review and save the settings.")
	}
	return service
}

func (s *Service) View() View {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := s.status
	status.Log = append([]Event{}, status.Log...)
	if s.settings.Enabled && !s.blocked && time.Now().Before(s.retryUntil) {
		next := s.retryUntil
		status.NextFeedCheck = &next
	}
	return View{s.settings.AutofeedSettings, s.settings.APIKey != "", !s.loadErr, status}
}

var ErrSave = errors.New("Could not save Autofeed settings")

func (s *Service) Save(update SettingsUpdate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := config.Autofeed{AutofeedSettings: update.AutofeedSettings, APIKey: s.settings.APIKey}
	if s.loadErr || update.ClearAPIKey {
		next.APIKey = ""
	}
	if key := strings.TrimSpace(update.APIKey); key != "" {
		next.APIKey = key
	}
	next.Subreddit = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(next.Subreddit)), "r/")
	if err := next.Validate(); err != nil {
		return err
	}
	if err := config.SaveAutofeed(s.root, next); err != nil {
		return ErrSave
	}
	s.settings = next
	s.loadErr = false
	s.version++
	s.blocked = false
	s.resetFeedBackoff()
	s.pending = candidate{}
	s.message("Autofeed settings saved.")
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return nil
}

func (s *Service) Run(ctx context.Context) {
	for ctx.Err() == nil {
		delay := s.step(ctx)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-timer.C:
		}
		timer.Stop()
	}
}

func (s *Service) step(ctx context.Context) time.Duration {
	s.mu.Lock()
	settings := s.settings
	pacing := time.Duration(settings.PacingSeconds) * time.Second
	job, err := s.host.LatestAutofeedJob()
	var wait time.Duration
	switch {
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		s.message("Could not check the Autofeed import history.")
		wait = jobPoll
	case err == nil && s.track(job):
		wait = jobPoll
	case s.loadErr:
		wait = time.Minute
	case !settings.Enabled:
		s.message("Autofeed is disabled.")
		wait = time.Minute
	case s.blocked:
		wait = time.Minute
	default:
		// Persisted receipts have second precision. Use the end of that second
		// after restart to avoid submitting early.
		wakeAt := s.lastAttempt.Add(pacing)
		if job.ID != 0 && s.lastAttempt.Unix() < job.Started {
			wakeAt = time.Unix(job.Started+1, 0).Add(pacing)
		}
		wakeAt = later(wakeAt, s.retryUntil)
		if wait = time.Until(wakeAt); wait <= 0 && !s.belowThreshold() {
			wait = pacing
		}
	}
	if wait > 0 {
		s.mu.Unlock()
		return wait
	}
	version, next := s.version, s.pending
	s.mu.Unlock()

	cutoff := time.Now().Add(-time.Duration(settings.MaxAgeDays) * 24 * time.Hour)
	if next.url == "" || next.created.Before(cutoff) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		next, err = s.find(ctx, settings.Subreddit, settings.APIKey, cutoff, func(url string) (bool, error) {
			exists, err := s.host.AutofeedReplay(url, importKey(url))
			if err != nil {
				return false, errReceiptUnavailable
			}
			return exists, nil
		})
		cancel()
	} else {
		err = nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if version != s.version || ctx.Err() != nil {
		return 0
	}
	switch {
	case err != nil:
		return s.feedFailure(err, pacing)
	case next.url == "" || next.created.Before(time.Now().Add(-time.Duration(settings.MaxAgeDays)*24*time.Hour)):
		s.pending = candidate{}
		s.message("No new URL-only posts within the configured age.")
		return s.deferFeed(pacing)
	}
	s.resetFeedBackoff()
	if !s.belowThreshold() {
		return pacing
	}

	s.lastAttempt = time.Now()
	job, err = s.host.SubmitAutofeed(next.url, importKey(next.url))
	if err != nil {
		if errors.Is(err, catalog.ErrImportKeyConflict) {
			s.blocked = true
			s.message("Autofeed import key conflict. Review the settings and import history.")
			return time.Minute
		}
		s.pending = next
		s.message("Antennarr could not accept the import. Autofeed will retry.")
		return pacing
	}
	s.pending = candidate{}
	s.track(job)
	return jobPoll
}

func importKey(url string) string {
	return fmt.Sprintf("autofeed-%x", sha256.Sum256([]byte(url)))
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func (s *Service) belowThreshold() bool {
	count, err := s.host.QueuedAccountCount()
	if err != nil || count < 0 {
		s.message("Could not check the queued-account count.")
		return false
	}
	s.status.QueueCount = &count
	if count >= s.settings.RefillThreshold {
		s.message("Paused at the refill threshold.")
		return false
	}
	return true
}

func (s *Service) track(job catalog.ImportJob) bool {
	result := Result{job.ID, job.State, job.AccountsAdded, job.AccountsExisting, job.FailedItems}
	if s.status.Result == nil || *s.status.Result != result {
		s.status.Result = &result
		switch job.State {
		case "queued", "running":
			message := "Import queued."
			if job.State == "running" {
				message = "Import running."
			}
			s.message(fmt.Sprintf("Job %d. %s", job.ID, message))
		case "imported", "failed", "interrupted":
			s.message(fmt.Sprintf("Job %d %s. %d added, %d existing, %d failed.", job.ID, job.State, job.AccountsAdded, job.AccountsExisting, job.FailedItems))
		}
	}
	return job.State == "queued" || job.State == "running"
}

func (s *Service) feedFailure(err error, pacing time.Duration) time.Duration {
	var feed *feedError
	message := "Could not read Redlisten."
	if errors.Is(err, errReceiptUnavailable) {
		message = errReceiptUnavailable.Error()
	}
	if errors.As(err, &feed) {
		message = feed.message
		pacing = max(pacing, feed.retry)
		s.blocked = feed.auth
	}
	s.message(message)
	return s.deferFeed(pacing)
}

func (s *Service) deferFeed(minimum time.Duration) time.Duration {
	s.feedBackoff = min(maxFeedBackoff, max(firstFeedBackoff, s.feedBackoff*2))
	delay := max(minimum, s.feedBackoff)
	s.retryUntil = time.Now().Add(delay)
	return delay
}

func (s *Service) resetFeedBackoff() {
	s.feedBackoff = 0
	s.retryUntil = time.Time{}
}

func (s *Service) message(message string) {
	if s.status.Message == message {
		return
	}
	s.status.Message = message
	s.status.Log = append(s.status.Log, Event{time.Now().UTC(), message})
	if len(s.status.Log) > 40 {
		s.status.Log = s.status.Log[len(s.status.Log)-40:]
	}
}

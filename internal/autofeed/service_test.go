package autofeed

import (
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

type fixtureHost struct {
	count    int
	countErr error
	job      catalog.ImportJob
	submit   func(string, string) (catalog.ImportJob, error)
}

func (h *fixtureHost) QueuedAccountCount() (int, error) { return h.count, h.countErr }
func (h *fixtureHost) SubmitAutofeed(url, key string) (catalog.ImportJob, error) {
	return h.submit(url, key)
}
func (h *fixtureHost) AutofeedReplay(string, string) (bool, error) { return false, nil }
func (h *fixtureHost) LatestAutofeedJob() (catalog.ImportJob, error) {
	if h.job.ID == 0 {
		return h.job, sql.ErrNoRows
	}
	return h.job, nil
}

func enableFixture(t *testing.T, host Host) (*Service, SettingsUpdate) {
	t.Helper()
	root := t.TempDir()
	if _, err := config.Load(root); err != nil {
		t.Fatal(err)
	}
	service := Open(root, host)
	view := service.View()
	settings := view.Settings
	if view.KeySet || settings.Subreddit != "" || settings.Authorised || settings.Enabled || settings.RefillThreshold != 5000 || settings.PacingSeconds != 63 || settings.MaxAgeDays != 10 {
		t.Fatalf("unexpected defaults: %+v", settings)
	}
	settings.Enabled, settings.Authorised, settings.RefillThreshold = true, true, 3
	settings.Subreddit = "r/Fixture"
	update := SettingsUpdate{AutofeedSettings: settings, APIKey: "fixture-secret"}
	if err := service.Save(update); err != nil {
		t.Fatal(err)
	}
	return service, update
}

func TestServiceQueuePacingAndRestart(t *testing.T) {
	host := &fixtureHost{}
	service, update := enableFixture(t, host)
	ctx := context.Background()
	const source = "https://fixture.example/list?token=private#key"
	lookups, submits := 0, 0
	finder := func(context.Context, string, string, time.Time, func(string) (bool, error)) (candidate, error) {
		lookups++
		return candidate{source, time.Now()}, nil
	}
	service.find = finder
	host.submit = func(url, key string) (catalog.ImportJob, error) {
		submits++
		if url != source || key != importKey(source) || strings.Contains(key, "private") {
			t.Fatal("wrong URL or idempotency key")
		}
		host.job = catalog.ImportJob{ID: 1, Started: time.Now().Unix(), State: "running"}
		return host.job, nil
	}
	for _, count := range []int{-1, 3, 4} {
		host.count = count
		if wait := service.step(ctx); wait != 63*time.Second {
			t.Fatalf("delay at count %d = %s", count, wait)
		}
	}
	host.count = 2
	host.countErr = errors.New("private queue error")
	service.step(ctx)
	if lookups != 0 || submits != 0 {
		t.Fatal("Autofeed queried the feed while the queue was unavailable or full")
	}
	host.countErr = nil
	service.find = func(context.Context, string, string, time.Time, func(string) (bool, error)) (candidate, error) {
		host.count = 3
		return candidate{source, time.Now()}, nil
	}
	service.step(ctx)
	if submits != 0 {
		t.Fatal("Autofeed did not recheck the live queue before submission")
	}
	host.count = 2
	service.find = finder
	service.step(ctx)
	service.step(ctx)
	if lookups != 1 || submits != 1 {
		t.Fatal("Autofeed failed to resume with one import in flight")
	}
	update.Enabled = false
	if err := service.Save(update); err != nil {
		t.Fatal(err)
	}
	host.job.State, host.job.AccountsAdded, host.job.FailedItems = "imported", 4, 1
	host.count = 6
	service.step(ctx)
	if result := service.View().Status.Result; result.AccountsAdded != 4 || result.FailedItems != 1 {
		t.Fatalf("partial results were not reported: %+v", result)
	}
	update.Enabled = true
	if err := service.Save(update); err != nil {
		t.Fatal(err)
	}
	service = Open(service.root, host)
	service.find = finder
	if delay := service.step(ctx); delay < 62*time.Second || delay > 64*time.Second {
		t.Fatalf("restart discarded the pacing interval: %s", delay)
	}
	b, _ := json.Marshal(service.View())
	if strings.Contains(string(b), "fixture-secret") || strings.Contains(string(b), source) || lookups != 1 {
		t.Fatal("settings or status leaked data, or restart submitted again")
	}
	info, err := os.Stat(service.root + "/config/autofeed.json")
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("settings must be stored privately", err)
	}
}

func TestServiceRetriesSameSubmissionAndCancelsOnDisable(t *testing.T) {
	host := &fixtureHost{}
	service, update := enableFixture(t, host)
	ctx := context.Background()
	lookups := 0
	service.find = func(context.Context, string, string, time.Time, func(string) (bool, error)) (candidate, error) {
		lookups++
		return candidate{"https://fixture.example/list", time.Now()}, nil
	}
	var key, payload string
	host.submit = func(url, id string) (catalog.ImportJob, error) {
		key, payload = id, url
		return catalog.ImportJob{}, errors.New("retry private payload")
	}
	service.step(ctx)
	service.lastAttempt = time.Now().Add(-64 * time.Second)
	host.submit = func(url, id string) (catalog.ImportJob, error) {
		if id != key || url != payload {
			t.Fatal("retry changed key or URL")
		}
		return catalog.ImportJob{ID: 9, State: "interrupted"}, nil
	}
	service.step(ctx)
	if lookups != 1 || service.View().Status.Result.State != "interrupted" {
		t.Fatal("retry did not reuse the pending URL or report interruption")
	}
	service.lastAttempt = time.Now().Add(-64 * time.Second)
	update.Enabled = false
	service.find = func(context.Context, string, string, time.Time, func(string) (bool, error)) (candidate, error) {
		if err := service.Save(update); err != nil {
			t.Fatal(err)
		}
		return candidate{"https://fixture.example/other", time.Now()}, nil
	}
	host.submit = func(string, string) (catalog.ImportJob, error) {
		t.Fatal("a submission escaped after Autofeed was disabled")
		return catalog.ImportJob{}, nil
	}
	service.step(ctx)
}

func TestServiceBacksOffWhenFeedIsEmpty(t *testing.T) {
	host := &fixtureHost{}
	service, _ := enableFixture(t, host)
	ctx := context.Background()
	lookups := 0
	service.find = func(context.Context, string, string, time.Time, func(string) (bool, error)) (candidate, error) {
		lookups++
		return candidate{}, nil
	}
	for _, want := range []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 6 * time.Hour, 6 * time.Hour} {
		if delay := service.step(ctx); delay != want {
			t.Fatalf("empty feed delay = %s, want %s", delay, want)
		}
		checks := lookups
		service.step(ctx)
		if lookups != checks || service.View().Status.NextFeedCheck == nil {
			t.Fatal("Redlisten was called during the backoff, or the next check was hidden")
		}
		service.retryUntil = time.Now().Add(-time.Second)
	}
	service.find = func(context.Context, string, string, time.Time, func(string) (bool, error)) (candidate, error) {
		return candidate{"https://fixture.example/list", time.Now()}, nil
	}
	host.submit = func(string, string) (catalog.ImportJob, error) {
		host.job = catalog.ImportJob{ID: 1, Started: time.Now().Unix(), State: "running"}
		return host.job, nil
	}
	service.step(ctx)
	if service.feedBackoff != 0 || service.View().Status.NextFeedCheck != nil {
		t.Fatal("normal pacing did not resume after finding a post")
	}
}

func TestServiceHonoursLongerRedlistenRetry(t *testing.T) {
	service, _ := enableFixture(t, &fixtureHost{})
	service.find = func(context.Context, string, string, time.Time, func(string) (bool, error)) (candidate, error) {
		return candidate{}, &feedError{message: "Redlisten rate limit reached.", retry: 8 * time.Hour}
	}
	if delay := service.step(context.Background()); delay != 8*time.Hour {
		t.Fatalf("retry = %s", delay)
	}
}

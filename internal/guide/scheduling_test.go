package guide

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"antennarr/internal/catalog"
)

type headerOnly struct{ read, closed bool }

func (b *headerOnly) Read([]byte) (int, error) {
	b.read = true
	return 0, io.EOF
}

func (b *headerOnly) Close() error {
	b.closed = true
	return nil
}

func TestBulkDefersBeforeReadingAndLearnsSize(t *testing.T) {
	ctx := context.Background()
	body := &headerOnly{}
	requests := 0
	s := &Service{client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.Path == "/small" {
			return guideResponse(r, 200, "<tv/>"), nil
		}
		return &http.Response{Request: r, StatusCode: 200, Body: body, ContentLength: 55_000_000}, nil
	})}}
	now := time.Now()
	s.traffic.charge(now, allowance(true)-40_000_000)
	large := &job{url: "https://fixture.example/large"}
	small := &job{url: "https://fixture.example/small"}
	for _, force := range []bool{false, true} {
		run := &refreshRun{force: force, now: now.Unix()}
		_, _, _, err := s.readBulk(ctx, run, large)
		if !errors.Is(err, errGuideBacklog) || run.receivedBytes != 0 || run.bulkNeed < 55_000_000 || body.read || !body.closed || requests != 1 {
			t.Fatal("response size was ignored", err, requests, run.bulkNeed, body)
		}
	}
	if _, _, _, err := s.readBulk(ctx, &refreshRun{now: now.Unix()}, small); err != nil {
		t.Fatal(err)
	}
	if requests != 2 {
		t.Fatal("smaller job could not use available bytes")
	}
	// After the cold-read floor is reached only the measured small feed fits.
	s.traffic.charge(now, 30_000_000)
	run := &refreshRun{force: true, now: now.Unix()}
	if _, _, _, err := s.readBulk(ctx, run, &job{url: "https://fixture.example/new"}); !errors.Is(err, errGuideBacklog) {
		t.Fatal(err)
	}
	if _, _, _, err := s.readBulk(ctx, run, small); err != nil || requests != 3 {
		t.Fatal("lost measured size", requests, err)
	}
}

func TestBulkRotationAcrossRollingDay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = 4
		body := "<tv>" + strings.Repeat(" ", 1000) + "</tv>"
		var order []string
		s := &Service{client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			order = append(order, r.URL.Path)
			return guideResponse(r, 200, body), nil
		})}}
		jobs := []*job{}
		for _, id := range []string{"a", "b", "c", "d"} {
			j := &job{url: "https://fixture.example/" + id}
			jobs = append(jobs, j)
			s.bulk.observe(bulkIdentity(j), int64(len(body)), nil)
		}
		// One measured feed fits in each window. Keep presenting the same
		// catalogue order and force fresh reads so cache hits can't fake fairness.
		until := time.Now().Add(24 * time.Hour)
		for time.Now().Before(until) {
			now := time.Now()
			s.traffic.charge(now, allowance(true)-1100)
			run := &refreshRun{force: true, now: now.Unix(), in: inputs{jobs: append([]*job(nil), jobs...)}}
			run.prioritiseBulk(s.bulk.history)
			for i, j := range run.in.jobs {
				_, _, _, err := s.readBulk(context.Background(), run, j)
				if i == 0 && err != nil || i > 0 && !errors.Is(err, errGuideBacklog) {
					t.Fatal(i, err)
				}
			}
			wake := s.budgetRetry(run, now)
			if wake.Sub(now) != 61*time.Minute {
				t.Fatal("wrong budget wake", wake.Sub(now))
			}
			time.Sleep(wake.Sub(now))
		}
		if len(order) != 24 {
			t.Fatal("expected 24 windows", len(order))
		}
		for i, got := range order {
			if got != []string{"/a", "/b", "/c", "/d"}[i%count] {
				t.Fatal("feed starved", order)
			}
		}
	})
}

func TestBusyFeedRetriesOnlyWhenItFits(t *testing.T) {
	now := time.Unix(7200, 0)
	s := &Service{}
	s.traffic.charge(now, allowance(true)-10_000_000)
	run := &refreshRun{bulkNeed: 50_000_000, busyNeed: 5_000_000, now: now.Unix()}
	if got := s.budgetRetry(run, now); !got.Equal(now.Add(time.Minute)) {
		t.Fatal("smaller busy feed was delayed", got)
	}
	s.traffic.charge(now, 10_000_000)
	if got := s.budgetRetry(run, now); !got.Equal(now.Add(61 * time.Minute)) {
		t.Fatal("busy feed retried without capacity", got)
	}
}

func TestBudgetWakeRespectsStationReserve(t *testing.T) {
	now := time.Unix(7200, 0)
	s := &Service{}
	s.traffic.charge(now.Add(-15*time.Minute), 10_000_000)
	s.traffic.charge(now, 470_000_000)
	run := &refreshRun{bulkNeed: 50_000_000, now: now.Unix()}
	if got := s.budgetRetry(run, now); !got.Equal(now.Add(61 * time.Minute)) {
		t.Fatal("first expiry cannot fit the feed", got)
	}
	c := &channelInput{short: []catalog.GuideRoster{{StreamID: 1}}}
	c.old.ShortChecked = now.Unix()
	run.in.channels = map[string]*channelInput{"one": c}
	if got := s.budgetRetry(run, now); !got.Equal(now.Add(3 * time.Minute)) {
		t.Fatal("missed station retry", got)
	}
	run.stationPending = true
	if got := s.budgetRetry(run, now); !got.Equal(now.Add(time.Minute)) {
		t.Fatal("station queue stopped", got)
	}
	s.traffic.charge(now, stationReserve)
	if got := s.budgetRetry(run, now); !got.Equal(now.Add(46 * time.Minute)) {
		t.Fatal("no station capacity before expiry", got)
	}
}

// Drive the actual service loop in virtual time. Counting network requests
// alone would miss a catalogue rebuild every minute with no bytes left.
func TestGuideServiceSleepsUntilCapacity(t *testing.T) {
	root := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		store, err := catalog.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		var events bytes.Buffer
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewJSONHandler(&events, &slog.HandlerOptions{Level: slog.LevelDebug})))
		defer slog.SetDefault(previous)
		var calls []time.Time
		s, err := New(store, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			calls = append(calls, time.Now())
			return guideResponse(r, 200, "<tv/>"), nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if err := s.SetFeed(ctx, "primary", "https://guide.example/feed"); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		s.traffic.charge(start, allowance(true))
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.Run(ctx)
		}()
		synctest.Wait()
		time.Sleep(61 * time.Minute)
		synctest.Wait()
		cancel()
		<-done
		if len(calls) != 1 || calls[0].Sub(start) != 61*time.Minute {
			t.Fatal("missed first available minute", calls, events.String())
		}
		if strings.Count(events.String(), `"msg":"guide refresh"`) != 2 {
			t.Fatal("expected only the initial check and the refill", events.String())
		}
	})
}

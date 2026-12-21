package engine

import (
	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/media"
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryRankingSurvivesRosterChangesAndExpires(t *testing.T) {
	now := time.Unix(1700000000, 0)
	h := retryHistory{}
	main := &feed{candidate: catalog.Candidate{Provider: "https://a.example"}}
	pool := []catalog.Candidate{
		{StreamID: 1, Provider: "b.example", LastSuccess: now.Add(time.Minute).Unix()},
		{StreamID: 2, Provider: "http://A.example:9090"},
		{StreamID: 3, Provider: "c.example"},
		{StreamID: 4, Provider: "d.example"},
	}
	check := func(history retryHistory, at time.Time, diversity bool, want ...int64) {
		t.Helper()
		ordered := slices.Clone(pool)
		history.order(ordered, main, diversity, at)
		var ids []int64
		for _, c := range ordered {
			ids = append(ids, c.StreamID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("got order %v, want %v", ids, want)
		}
	}
	check(h, now, false, 1, 2, 3, 4)
	check(h, now, true, 1, 3, 4, 2)
	h.failed(1, now)
	h.order(slices.Clone(pool[1:]), main, false, now) // temporarily evicted
	h.failed(1, now.Add(time.Second))
	h.failed(3, now.Add(time.Second))
	check(h, now.Add(2*time.Second), false, 4, 2, 3, 1)
	check(h, now.Add(61*time.Second), false, 3, 4, 2, 1)
	check(h, now.Add(121*time.Second), false, 1, 2, 3, 4)
	check(retryHistory{}, now.Add(2*time.Second), false, 1, 2, 3, 4)
}

func TestRetryHistoryBounds(t *testing.T) {
	now := time.Unix(1700000000, 0)
	h := retryHistory{}
	for i := 1; i <= maxRetryEntries+1; i++ {
		h.failed(int64(i), now.Add(time.Duration(i)*time.Millisecond))
	}
	if _, present := h[1]; present || len(h) != maxRetryEntries {
		t.Fatal("did not evict oldest failure")
	}
	now = now.Add(time.Second)
	for i := 0; i < 100; i++ {
		h.failed(2, now)
	}
	if got := h.order(nil, nil, false, now.Add(7*time.Minute))[2]; got != maxRetryLevel {
		t.Fatalf("uncapped repeat penalty %d", got)
	}
	if got := h.order(nil, nil, false, now.Add(8*time.Minute))[2]; got != 0 {
		t.Fatalf("penalty still active after eight minutes: %d", got)
	}
	h.failed(2, now.Add(forgetFailure))
	if got := h.order(nil, nil, false, now.Add(forgetFailure))[2]; got != 1 || len(h) != 1 {
		t.Fatalf("old history retained: %v", h)
	}
}

type retryCatalogue struct {
	fixtureCatalogue
	expanded atomic.Bool
}

func (c *retryCatalogue) Candidates(string, bool) ([]catalog.Candidate, error) {
	if !c.expanded.Load() {
		return c.candidates[:2], nil
	}
	return c.candidates, nil
}

func TestStandbyRecruitmentAfterDrop(t *testing.T) {
	for _, tc := range []struct {
		name string
		race int
		want int64
	}{
		{"prefer independent standby", 2, 4},
		{"spare slots do not race a recent failure", 5, 4},
		{"only alternative at capacity", 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits := budget.New(5, 2)
			cat := &retryCatalogue{fixtureCatalogue: fixtureCatalogue{candidates: []catalog.Candidate{
				{StreamID: 1, AccountID: 1, Provider: "a.example", Limit: 1, URL: "primary"},
				{StreamID: 2, AccountID: 2, Provider: "b.example", Limit: 1, URL: "dropped"},
				{StreamID: 3, AccountID: 3, Provider: "a.example", Limit: 1, URL: "same"},
				{StreamID: 4, AccountID: 4, Provider: "c.example", Limit: 1, URL: "independent"},
			}}}
			if tc.want == 2 {
				cat.candidates = cat.candidates[:3]
				release, ok := limits.Reserve(3, "a.example", 1, true)
				if !ok {
					t.Fatal("could not occupy alternative")
				}
				defer release()
			} else {
				// A new verification supersedes the ordinary per-pass exclusion.
				cat.candidates[1].LastSuccess = time.Now().Add(time.Minute).Unix()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			var active, closed, attempts atomic.Int32
			source := progressingFixture(&active, &closed)
			startSecond := make(chan struct{})
			loss, drop := context.WithCancel(ctx)
			defer drop()
			e := &Engine{
				Catalogue: cat, Budget: limits, RaceSize: tc.race,
				Copy: func(ctx context.Context, url string, emit func([]byte)) error {
					if url == "dropped" && attempts.Add(1) == 1 {
						select {
						case <-startSecond:
						case <-ctx.Done():
							return ctx.Err()
						}
						standby, stop := context.WithCancel(ctx)
						defer stop()
						unsubscribe := context.AfterFunc(loss, stop)
						defer unsubscribe()
						err := source(standby, url, emit)
						cat.expanded.Store(true)
						return err
					}
					if url == "same" {
						<-ctx.Done()
						return ctx.Err()
					}
					if url == "independent" {
						// Keep the cleaner feed in flight across a recruitment tick.
						select {
						case <-time.After(700 * time.Millisecond):
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					return source(ctx, url, emit)
				},
				Inspect: func(context.Context, []byte) (media.Info, error) {
					return media.Info{Codec: "h264", AudioCodec: "aac"}, nil
				},
				NewOutput: func(_ context.Context, emit func([]byte), _ int) (Output, error) {
					return &testOutput{emit: emit}, nil
				},
			}
			done := make(chan error, 1)
			go func() { done <- e.Run(ctx, "fixture", func([]byte) {}) }()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
				if active.Load() != closed.Load() || limits.AccountUsage(1)+limits.AccountUsage(2)+limits.AccountUsage(4) != 0 {
					t.Fatal("playback leaked a source or reservation")
				}
			}()
			started, triggered := false, false
			for ctx.Err() == nil {
				state := e.Status()
				if len(state) > 0 && state[0].Primary == 1 {
					if !started {
						close(startSecond)
						started = true
					}
					if !triggered && state[0].Ghost == 2 {
						drop()
						triggered = true
					}
					if triggered && state[0].Ghost == tc.want && (tc.want != 2 || attempts.Load() > 1) {
						if tc.want != 2 && attempts.Load() != 1 {
							t.Fatalf("recruited failed source %d times", attempts.Load())
						}
						return
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Fatalf("missing expected standby %d, failed source attempts %d", tc.want, attempts.Load())
		})
	}
}

func TestRetryCanRestoreMissingPrimaryWhileAlternativeIsSlow(t *testing.T) {
	cat := &fixtureCatalogue{candidates: []catalog.Candidate{
		{StreamID: 1, AccountID: 1, Limit: 1, URL: "rechecked", LastSuccess: time.Now().Add(time.Minute).Unix()},
		{StreamID: 2, AccountID: 2, Limit: 1, URL: "slow"},
	}}
	var active, closed, attempts atomic.Int32
	source := progressingFixture(&active, &closed)
	e := &Engine{
		Catalogue: cat, Budget: budget.New(2, 2), RaceSize: 2,
		Copy: func(ctx context.Context, url string, emit func([]byte)) error {
			if url == "slow" {
				<-ctx.Done()
				return ctx.Err()
			}
			if attempts.Add(1) == 1 {
				return errors.New("temporary loss")
			}
			return source(ctx, url, emit)
		},
		Inspect: func(context.Context, []byte) (media.Info, error) {
			return media.Info{Codec: "h264", AudioCodec: "aac"}, nil
		},
		NewOutput: func(_ context.Context, emit func([]byte), _ int) (Output, error) {
			return &testOutput{emit: emit}, nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx, "fixture", func([]byte) {}) }()
	defer func() { cancel(); <-done }()
	for ctx.Err() == nil {
		if state := e.Status(); len(state) > 0 && state[0].Primary == 1 && state[0].FirstOutputMS > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("missing primary waited for an unresponsive alternative")
}

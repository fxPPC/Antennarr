package engine

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/media"
)

type outageCatalogue struct {
	fixtureCatalogue
	outage    chan struct{}
	available atomic.Bool
	readError bool
	readDelay time.Duration
	checks    []time.Time
}

func (c *outageCatalogue) Candidates(_ string, roster bool) ([]catalog.Candidate, error) {
	select {
	case <-c.outage:
		if roster {
			c.checks = append(c.checks, time.Now())
			time.Sleep(c.readDelay)
		}
		if c.readError {
			return nil, errors.New("catalogue unavailable")
		}
		if !c.available.Load() {
			return nil, nil
		}
		return c.candidates[1:], nil
	default:
		return c.candidates[:1], nil
	}
}

func TestRecoveryAfterSolePrimaryLoss(t *testing.T) {
	for _, scenario := range []string{"immediately available", "available after one miss", "slot busy", "slow catalogue", "continued outage", "catalogue error"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cat := &outageCatalogue{outage: make(chan struct{}), readError: scenario == "catalogue error"}
				if scenario == "slow catalogue" {
					cat.readDelay = 50 * time.Millisecond
				}
				cat.candidates = []catalog.Candidate{
					{StreamID: 1, AccountID: 1, Limit: 1, URL: "1", Provider: "first.example"},
					{StreamID: 2, AccountID: 2, Limit: 1, URL: "2", Provider: "second.example"},
				}
				var opens, first, last atomic.Int64
				e := &Engine{Catalogue: cat, Budget: budget.New(2, 1), RaceSize: 2,
					Copy: func(ctx context.Context, name string, emit func([]byte)) error {
						opens.Add(1)
						id := name[0] - '0'
						var lost <-chan struct{}
						if id == 1 {
							lost = cat.outage
						}
						tick := time.NewTicker(20 * time.Millisecond)
						defer tick.Stop()
						var stamp uint64
						for {
							select {
							case <-ctx.Done():
								return ctx.Err()
							case <-lost:
								return errors.New("disconnect")
							case <-tick.C:
								stamp += 1800
								emit(clockPackets(stamp, id))
							}
						}
					},
					Inspect: func(context.Context, []byte) (media.Info, error) {
						return media.Info{Codec: "mpeg2video", AudioCodec: "ac3"}, nil
					},
					NewOutput: func(_ context.Context, emit func([]byte), _ int) (Output, error) { return &testOutput{emit: emit}, nil },
				}
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan error, 1)
				go func() {
					done <- e.Run(ctx, "outage", func(b []byte) {
						if b[22] == 1 {
							last.Store(time.Now().UnixNano())
						} else if b[22] == 2 {
							first.CompareAndSwap(0, time.Now().UnixNano())
						}
					})
				}()
				defer func() {
					cancel()
					if err := <-done; err != nil {
						t.Error(err)
					}
					if err := e.FlushMetrics(context.Background()); err != nil {
						t.Error(err)
					}
					if len(e.Status()) != 0 || e.Budget.Snapshot().Total != 0 {
						t.Error("cancelled channel retained status or reservations")
					}
				}()
				status := func() Status {
					t.Helper()
					synctest.Wait()
					state := e.Status()
					if len(state) != 1 {
						t.Fatalf("channel lost: %+v", state)
					}
					return state[0]
				}
				// Let the optional standby search reach its ten-second ceiling.
				// Offset the drop from packet and controller ticks for determinism.
				time.Sleep(35*time.Second + 10*time.Millisecond)
				if s := status(); s.Primary != 1 || s.Ghost != 0 || s.SourceRetryMS != 0 || s.Recovery != "" || last.Load() == 0 {
					t.Fatalf("missing sole primary: %+v", s)
				}
				if scenario == "immediately available" || scenario == "slot busy" {
					cat.available.Store(true)
				}
				var release func()
				if scenario == "slot busy" {
					var ok bool
					release, ok = e.Budget.Reserve(3, "second.example", 1, true)
					if !ok {
						t.Fatal("could not reserve second provider")
					}
					defer release()
				}
				close(cat.outage)
				synctest.Wait()
				time.Sleep(100*time.Millisecond + cat.readDelay)
				s := status()
				delayMS := cat.readDelay.Milliseconds()
				if s.Primary != 0 || s.Recovery != "Waiting for a working source" || s.LastIssue != "source stopped" || s.LastOutputAgeMS != 100+delayMS || s.SourceRetryMS != 500-delayMS || s.RetrySeconds != 0 {
					t.Fatalf("missing or inaccurate first recovery status: %+v", s)
				}
				time.Sleep(200*time.Millisecond - cat.readDelay)
				if s := status(); scenario != "immediately available" && (s.SourceRetryMS != 300 || s.LastOutputAgeMS != 300 || opens.Load() != 1) {
					t.Fatalf("stale countdown or unexpected upstream: %+v, opens=%d", s, opens.Load())
				}
				switch scenario {
				case "catalogue error", "continued outage":
					time.Sleep(time.Minute)
					s := status()
					var intervals []time.Duration
					for i := 1; i < len(cat.checks); i++ {
						intervals = append(intervals, cat.checks[i].Sub(cat.checks[i-1]))
					}
					want := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 10 * time.Second, 10 * time.Second, 10 * time.Second, 10 * time.Second}
					if !slices.Equal(intervals, want) || opens.Load() != 1 || s.LastOutputAgeMS != 60300 || s.SourceRetryMS != 5300 || s.OutputRestarts != 0 || s.Recovery == "" {
						t.Fatalf("unbounded search or stale status: intervals=%v opens=%d state=%+v", intervals, opens.Load(), s)
					}
					return // Cancel with a retry pending.
				case "slot busy":
					release()
				case "available after one miss", "slow catalogue":
					cat.available.Store(true)
				}
				time.Sleep(time.Second)
				s = status()
				gap := time.Duration(first.Load() - last.Load())
				limit := 800 * time.Millisecond
				checks := 2
				if scenario == "immediately available" {
					limit = 300 * time.Millisecond
					checks = 1
				}
				if s.LastHandoff == nil || s.LastHandoff.SourceChecks != checks || s.LastHandoff.OutputGapMS != gap.Milliseconds() {
					t.Fatalf("handoff does not match gap %s and %d checks: %+v", gap, checks, s.LastHandoff)
				}
				if gap <= 0 || gap > limit || opens.Load() != 2 || s.Primary != 2 || s.Failovers != 1 || s.OutputRestarts != 0 || s.LastOutputAgeMS > 20 || s.Recovery != "" || s.SourceRetryMS != 0 {
					t.Fatalf("unexpected replacement: gap=%s, opens=%d, state=%+v", gap, opens.Load(), s)
				}
				t.Logf("interruption %s", gap)
			})
		})
	}
}

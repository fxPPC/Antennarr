package engine

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/media"
)

// Mark synthetic video packets as random access so standby replay can start.
// The fake inspector substitutes for a decoder, and the analyser reads the PES timestamps.
func clockPackets(stamp uint64, source byte) []byte {
	b := make([]byte, 2*188)
	for track := range 2 {
		p := b[track*188 : (track+1)*188]
		p[0], p[1], p[2], p[3], p[4], p[5] = 0x47, 0x41, byte(track), 0x30, 1, 0x40
		pes := p[6:]
		pes[2], pes[3], pes[6], pes[7], pes[8] = 1, 0xe0, 0x80, 0x80, 5
		pes[9], pes[10], pes[11], pes[12], pes[13] = 0x21|byte(stamp>>29)&0x0e, byte(stamp>>22), 1|byte(stamp>>14)&0xfe, byte(stamp>>7), 1|byte(stamp<<1)
		if track == 1 {
			pes[3], pes[14], pes[15] = 0xbd, 0x0b, 0x77
		}
		pes[16] = source
	}
	return b
}

type clockCatalogue struct {
	fixtureCatalogue
	rejected atomic.Int64
	strikes  chan catalog.Result
	reasons  chan string
}

func (c *clockCatalogue) Invalidate(id int64) { c.rejected.Store(id) }
func (c *clockCatalogue) Candidates(_ string, _ bool) ([]catalog.Candidate, error) {
	var available []catalog.Candidate
	for _, src := range c.candidates {
		if src.StreamID != c.rejected.Load() {
			available = append(available, src)
		}
	}
	return available, nil
}
func (c *clockCatalogue) Record(_ int64, r catalog.Result) error {
	if !r.Success {
		c.strikes <- r
	}
	return nil
}
func (c *clockCatalogue) Event(kind, _ string, _ int64, reason string) {
	if kind == "source_failure" {
		c.reasons <- reason
	}
}

func TestLiveClockDriftFailsOnlyTheAffectedSource(t *testing.T) {
	for _, role := range []string{"primary", "standby", "startup candidate"} {
		t.Run(role, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cat := &clockCatalogue{
					fixtureCatalogue: fixtureCatalogue{candidates: []catalog.Candidate{
						{StreamID: 1, AccountID: 1, Limit: 1, URL: "one"},
						{StreamID: 2, AccountID: 2, Limit: 1, URL: "two"},
					}},
					strikes: make(chan catalog.Result, 4), reasons: make(chan string, 4),
				}
				var speedSource, writes atomic.Int64
				start := time.Now()
				if role == "startup candidate" {
					speedSource.Store(1)
				}
				copyFeed := func(ctx context.Context, name string, emit func([]byte)) error {
					id := int64(1)
					if name == "two" {
						id = 2
						time.Sleep(400 * time.Millisecond)
					}
					tick := time.NewTicker(20 * time.Millisecond)
					defer tick.Stop()
					var stamp uint64
					for {
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-tick.C:
							step := uint64(1800) // 20 ms at 90 kHz
							if speedSource.Load() == id {
								step *= 2
							}
							stamp += step
							emit(clockPackets(stamp, byte(id)))
						}
					}
				}
				e := &Engine{Meter: NewPlaybackMeter(), Catalogue: cat, Budget: budget.New(4, 4), RaceSize: 2, Copy: copyFeed,
					Inspect: func(_ context.Context, sample []byte) (media.Info, error) {
						if role == "startup candidate" && sample[22] == 1 && time.Since(start) < 12*time.Second {
							return media.Info{}, errors.New("waiting for a decodable picture")
						}
						return media.Info{Codec: "mpeg2video", AudioCodec: "ac3"}, nil
					},
					NewOutput: func(_ context.Context, emit func([]byte), _ int) (Output, error) { return &testOutput{emit: emit}, nil },
				}
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan error, 1)
				go func() { done <- e.Run(ctx, "test", func([]byte) { writes.Add(1) }) }()
				defer func() { cancel(); <-done; e.FlushMetrics(context.Background()) }()
				time.Sleep(time.Second)
				synctest.Wait()
				initial := e.Status()
				if len(initial) != 1 || writes.Load() == 0 {
					t.Fatal("channel never produced output")
				}
				badID, finalID, switches := int64(1), int64(2), 0
				switch role {
				case "startup candidate":
					if initial[0].Primary != 2 || initial[0].Ghost != 0 {
						t.Fatalf("non-ready candidate joined the pair: %+v", initial)
					}
				case "primary", "standby":
					if initial[0].Primary != 1 || initial[0].Ghost != 2 {
						t.Fatalf("initial pair not ready: %+v", initial)
					}
					if role == "standby" {
						badID, finalID = 2, 1
					} else {
						switches = 1
					}
					speedSource.Store(badID)
				}
				time.Sleep(12 * time.Second)
				synctest.Wait()
				state := e.Status()
				if len(state) != 1 || state[0].Primary != finalID || state[0].Ghost != 0 || state[0].Failovers != switches || state[0].OutputRestarts != 0 || state[0].LastIssue == "" {
					t.Fatalf("incorrect state after %s drift: %+v", role, state)
				}
				totals := e.Meter.Snapshot()
				if totals.Starts != 1 || totals.Failovers != uint64(switches) || totals.SourceFailures != 1 || totals.PrimaryFailures != uint64(switches) {
					t.Fatalf("incorrect playback totals after %s drift: %+v", role, totals)
				}
				if cat.rejected.Load() != badID || len(cat.strikes) != 1 || len(cat.reasons) != 1 {
					t.Fatalf("wrong rejection: stream=%d strikes=%d events=%d", cat.rejected.Load(), len(cat.strikes), len(cat.reasons))
				}
				if r, reason := <-cat.strikes, <-cat.reasons; r.Reason != "source media clock drift" || r.Stalls != 0 || reason != role+": "+r.Reason {
					t.Fatalf("unexpected clock strike %q and event %q", r.Reason, reason)
				}
				before := writes.Load()
				time.Sleep(time.Second)
				if writes.Load() <= before {
					t.Fatal("healthy source stopped delivering after clock failure")
				}
			})
		})
	}
}

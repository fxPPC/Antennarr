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
	"antennarr/internal/stream"
)

func TestVideoContinuityIsTemporaryAndBounded(t *testing.T) {
	var v videoContinuity
	now := time.Now()
	if !v.accept(1, "h264", false, now) || v.accept(2, "hevc", true, now) || !v.retryUntil.IsZero() {
		t.Fatal("incompatible standby changed the tune")
	}
	c := catalog.Candidate{StreamID: 2, Codec: "h264", LastSuccess: now.Unix()}
	if !v.held(c, now.Add(time.Second)) {
		t.Fatal("a stale catalogue entry overrode an actual format mismatch")
	}
	c.LastSuccess++
	if v.held(c, now.Add(time.Second)) {
		t.Fatal("newer verification blocked")
	}
	for id := int64(1); id <= maxRetryEntries+1; id++ {
		v.accept(id, "hevc", true, now.Add(time.Duration(id)))
	}
	if len(v.rejected) != maxRetryEntries || v.held(catalog.Candidate{StreamID: 1}, now) {
		t.Fatal("retained unbounded format history")
	}
	if v.held(catalog.Candidate{StreamID: 3}, now.Add(codecRecheck+time.Second)) {
		t.Fatal("temporary incompatibility became permanent")
	}
	if loggedCodec("https://private.example/secret") != "other" || loggedCodec("hevc") != "hevc" {
		t.Fatal("unexpected codec log label")
	}
}

type codecCatalogue struct {
	fixtureCatalogue
	dropped, compatible atomic.Bool
	released, failed    atomic.Int32
}

func (c *codecCatalogue) Candidates(_ string, _ bool) ([]catalog.Candidate, error) {
	first, last := 0, 2
	if c.dropped.Load() {
		first++
	}
	if c.compatible.Load() {
		last++
	}
	return c.candidates[first:last], nil
}

func (c *codecCatalogue) Event(kind, _ string, id int64, reason string) {
	if id == 2 && kind == "source_released" && (reason == "startup candidate: video codec mismatch; verified roster retained" || reason == "primary replacement candidate: video codec mismatch; verified roster retained") {
		c.released.Add(1)
	}
}

func (c *codecCatalogue) Record(id int64, r catalog.Result) error {
	if id == 2 && !r.Success {
		c.failed.Add(1)
	}
	return nil
}

func TestVideoCodecChangeCannotEnterViewerStream(t *testing.T) {
	for _, scenario := range []string{"compatible standby", "compatible replacement", "incompatible only", "slow compatible replacement"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// The second stream is mislabelled. Trust its decoded HEVC,
				// then keep looking, including past a stale tag on stream 3.
				cat := &codecCatalogue{fixtureCatalogue: fixtureCatalogue{candidates: []catalog.Candidate{
					{StreamID: 1, AccountID: 1, Limit: 1, URL: "1", Codec: "mpeg2video"},
					{StreamID: 2, AccountID: 2, Limit: 1, URL: "2", Codec: "mpeg2video"},
					{StreamID: 3, AccountID: 3, Limit: 1, URL: "3", Codec: "hevc"},
				}}}
				cat.compatible.Store(scenario == "compatible standby")
				var attempts, badPackets, replacementPackets atomic.Int32
				copyFeed := func(ctx context.Context, name string, emit func([]byte)) error {
					id := name[0] - '0'
					if id == 2 {
						attempts.Add(1)
						time.Sleep(100 * time.Millisecond)
					}
					if id == 3 && scenario == "slow compatible replacement" {
						time.Sleep(11 * time.Second)
					}
					tick := time.NewTicker(20 * time.Millisecond)
					defer tick.Stop()
					var stamp uint64
					for {
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-tick.C:
							if id == 1 && cat.dropped.Load() {
								return errors.New("disconnect")
							}
							stamp += 1800
							emit(clockPackets(stamp, id))
						}
					}
				}
				eng := &Engine{Catalogue: cat, Budget: budget.New(2, 2), RaceSize: 2, Meter: NewPlaybackMeter(), Copy: copyFeed,
					Inspect: func(_ context.Context, b []byte) (media.Info, error) {
						codec := "mpeg2video"
						if b[22] == 2 {
							codec = "hevc"
						}
						return media.Info{Codec: codec, AudioCodec: "ac3"}, nil
					},
					NewOutput: func(_ context.Context, emit func([]byte), _ int) (Output, error) { return &testOutput{emit: emit}, nil },
				}
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan error, 1)
				go func() {
					done <- eng.Run(ctx, "codec", func(b []byte) {
						if len(b) > 22 {
							switch b[22] {
							case 2:
								badPackets.Add(1)
							case 3:
								replacementPackets.Add(1)
							}
						}
					})
				}()
				defer cancel()
				time.Sleep(12 * time.Second)
				synctest.Wait()
				st := eng.Status()
				if len(st) != 1 || st[0].Primary != 1 || st[0].CodecSkips != 1 || attempts.Load() != 1 || cat.released.Load() != 1 {
					t.Fatalf("standby mismatch was retried or displaced the primary: %+v attempts=%d released=%d", st, attempts.Load(), cat.released.Load())
				}
				if scenario == "compatible standby" {
					if st[0].Ghost != 3 || st[0].GhostCodec != "mpeg2video" {
						t.Fatalf("missing compatible standby: %+v", st)
					}
				} else if st[0].Ghost != 0 {
					t.Fatalf("incompatible standby accepted: %+v", st)
				}
				cat.dropped.Store(true)
				time.Sleep(time.Second)
				synctest.Wait()
				if scenario == "compatible standby" {
					state := eng.Status()
					if len(state) != 1 || state[0].LastHandoff == nil || state[0].LastHandoff.SourceChecks != 0 || state[0].SourceRetryMS != 0 || state[0].Recovery != "" {
						t.Fatalf("ready standby needed another search: %+v", state)
					}
				} else {
					state := eng.Status()
					if len(state) != 1 || state[0].Recovery != "Waiting for a compatible video source" || state[0].SourceRetryMS <= 0 {
						t.Fatalf("missing compatible source search: %+v", state)
					}
				}
				if scenario == "compatible replacement" || scenario == "slow compatible replacement" {
					cat.compatible.Store(true)
				}
				time.Sleep(8 * time.Second)
				synctest.Wait()
				if scenario == "incompatible only" {
					// The next check would fall after the retune deadline.
					state := eng.Status()
					if len(state) != 1 || state[0].Recovery != "Waiting for a compatible video source" || state[0].SourceRetryMS != 0 {
						t.Fatalf("advertised a retry past the codec deadline: %+v", state)
					}
				}
				time.Sleep(7 * time.Second)
				synctest.Wait()
				if scenario == "incompatible only" {
					select {
					case err := <-done:
						if !errors.Is(err, stream.ErrCodecChange) {
							t.Fatalf("unexpected retune result: %v", err)
						}
					default:
						t.Fatal("channel left hanging after incompatible-only recruitment")
					}
					if attempts.Load() != 2 || eng.Meter.Snapshot().Failovers != 0 {
						t.Fatalf("incompatible source retried or promoted: %d", attempts.Load())
					}
				} else {
					state := eng.Status()
					if len(state) != 1 || state[0].Primary != 3 || state[0].Failovers != 1 || replacementPackets.Load() == 0 {
						t.Fatalf("compatible source failed to take over: %+v", state)
					}
					cancel()
					if err := <-done; err != nil {
						t.Fatal(err)
					}
				}
				if err := eng.FlushMetrics(context.Background()); err != nil {
					t.Fatal(err)
				}
				if badPackets.Load() != 0 || cat.failed.Load() != 0 || eng.Budget.Snapshot().Total != 0 {
					t.Fatal("incompatible video escaped, healthy stream struck, or capacity leaked")
				}
			})
		})
	}
}

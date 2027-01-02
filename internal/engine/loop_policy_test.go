package engine

import (
	"context"
	"encoding/binary"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/media"
)

type loopCatalogue struct {
	fixtureCatalogue
	loopCredit, healthyCredit atomic.Int32
}

func (c *loopCatalogue) Record(id int64, r catalog.Result) error {
	if r.Success && r.Reason == "stable playback" {
		if id == 3 {
			c.healthyCredit.Add(1)
		} else {
			c.loopCredit.Add(1)
		}
	}
	return nil
}

// The first two sources repeat two seconds of pictures with advancing
// clocks and continuity counters. Source three always has fresh pictures.
func loopPolicyPackets(frame int, source byte) []byte {
	data := clockPackets(uint64(frame)*3600, source)
	data[3] |= byte(frame*3) & 15
	data[188+3] |= byte(frame) & 15
	// A synthetic in-band SPS, PPS and IDR for the real handoff scanner.
	copy(data[20:], []byte{0, 0, 1, 0x67, 1, 0, 0, 1, 0x68, 1, 0, 0, 1, 0x65, 0x88, source})
	for i := 1; i <= 2; i++ {
		var p [188]byte
		p[0], p[1], p[3] = 0x47, 1, 0x10|byte(frame*3+i)&15
		data = append(data, p[:]...)
	}
	if source != 3 {
		frame %= 50
	}
	binary.BigEndian.PutUint32(data[len(data)-4:], uint32(frame))
	return data
}

func TestVideoLoopRecoveryPolicy(t *testing.T) {
	for _, tc := range []struct {
		name      string
		sources   int
		primary   int64
		failovers int
	}{
		{"sole looping source", 1, 1, 0},
		{"both sources loop", 2, 1, 0},
		{"two loops and a healthy third source", 3, 3, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cat := &loopCatalogue{}
				cat.candidates = []catalog.Candidate{
					{StreamID: 1, AccountID: 1, Limit: 1, Provider: "one.test", URL: "1"},
					{StreamID: 2, AccountID: 2, Limit: 1, Provider: "two.test", URL: "2"},
					{StreamID: 3, AccountID: 3, Limit: 1, Provider: "three.test", URL: "3"},
				}[:tc.sources]
				e := &Engine{
					Catalogue: cat, Budget: budget.New(2, 2), RaceSize: 2,
					Copy: func(ctx context.Context, name string, emit func([]byte)) error {
						source := name[0] - '0'
						if source == 2 {
							time.Sleep(240 * time.Millisecond) // establish the first primary
						}
						tick := time.NewTicker(40 * time.Millisecond)
						defer tick.Stop()
						for frame := 0; ; frame++ {
							select {
							case <-ctx.Done():
								return ctx.Err()
							case <-tick.C:
								emit(loopPolicyPackets(frame, source))
							}
						}
					},
					Inspect: func(context.Context, []byte) (media.Info, error) {
						return media.Info{Codec: "h264", AudioCodec: "ac3"}, nil
					},
					NewOutput: func(_ context.Context, emit func([]byte), _ int) (Output, error) {
						return &testOutput{emit: emit}, nil
					},
				}
				ctx, cancel := context.WithCancel(t.Context())
				var pictures, lastSource atomic.Int64
				done := make(chan error, 1)
				go func() {
					done <- e.Run(ctx, "test", func(data []byte) {
						for ; len(data) >= 188; data = data[188:] {
							if data[1]&0x5f == 0x41 && data[2] == 0 {
								pictures.Add(1)
								lastSource.Store(int64(data[35]))
							}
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
				}()
				status := func() Status {
					t.Helper()
					synctest.Wait()
					states := e.Status()
					if len(states) != 1 {
						t.Fatal("channel stopped")
					}
					return states[0]
				}
				time.Sleep(time.Second)
				initial := status()
				if initial.Primary != 1 || (tc.sources > 1 && initial.Ghost != 2) || initial.Looping || lastSource.Load() != 1 {
					t.Fatalf("unexpected starting pair or video output: %+v", initial)
				}
				// Check at 20 seconds, then after a full 30-second accounting period.
				for _, delay := range []time.Duration{19 * time.Second, 31 * time.Second} {
					time.Sleep(delay)
					s := status()
					if s.Primary != tc.primary || s.Failovers != tc.failovers || s.OutputRestarts != 0 ||
						s.Looping != (tc.primary == 1) || s.VideoReplays == 0 || lastSource.Load() != tc.primary {
						t.Fatalf("unexpected loop recovery, last picture from %d: %+v", lastSource.Load(), s)
					}
					before := pictures.Load()
					time.Sleep(time.Second)
					synctest.Wait()
					if pictures.Load() <= before {
						t.Fatal("existing tuner stopped delivering video")
					}
				}
				if cat.loopCredit.Load() != 0 {
					t.Fatal("confirmed loop credited as stable playback")
				}
				if tc.primary == 3 && cat.healthyCredit.Load() == 0 {
					t.Fatal("healthy replacement lost its stable-playback credit")
				}
			})
		})
	}
}

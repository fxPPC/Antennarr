package tuner

import (
	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/engine"
	"antennarr/internal/media"
	"antennarr/internal/stream"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

type delayedReplacement struct {
	phase atomic.Int32
}

func (c *delayedReplacement) Candidates(string, bool) ([]catalog.Candidate, error) {
	switch c.phase.Load() {
	case 0:
		return []catalog.Candidate{{StreamID: 1, AccountID: 1, URL: "720", Provider: "a.example", Limit: 1, Codec: "h264", Height: 720}}, nil
	case 1:
		return nil, nil
	default:
		return []catalog.Candidate{{StreamID: 2, AccountID: 2, URL: "480", Provider: "b.example", Limit: 1, Codec: "h264", Height: 480}}, nil
	}
}
func (c *delayedReplacement) Record(int64, catalog.Result) error  { return nil }
func (c *delayedReplacement) Event(string, string, int64, string) {}

// A valid timestamp sequence can hide a long interruption in real time.
// Measure the HTTP reader as well as decoding the complete response.
func TestHTTPWhenOnlySourceDisappears(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("need FFmpeg fixtures")
	}
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	c := &delayedReplacement{}
	var returned, opened atomic.Int64
	var reads atomic.Int32
	e := &engine.Engine{Catalogue: c, Budget: budget.New(2, 2), Binary: ff, Meter: engine.NewPlaybackMeter(), RaceSize: 2,
		Copy: func(ctx context.Context, id string, emit func([]byte)) error {
			reads.Add(1)
			child, stop := context.WithCancel(ctx)
			defer stop()
			if id == "720" {
				timer := time.AfterFunc(26*time.Second, func() { c.phase.Store(1); stop() })
				defer timer.Stop()
				_ = stream.FixtureRunner(ff, dir)(child, id, emit)
				if c.phase.Load() == 1 {
					go func() { time.Sleep(300 * time.Millisecond); returned.Store(time.Now().UnixNano()); c.phase.Store(2) }()
				}
				return errors.New("deliberate feed drop")
			}
			opened.Store(time.Now().UnixNano())
			return stream.FixtureRunner(ff, dir)(ctx, id, emit)
		},
		Inspect: func(ctx context.Context, b []byte) (media.Info, error) { return media.Inspect(ctx, ff, b) },
	}
	s := testServer(t)
	s.Streams = stream.NewTransport(4, 5*time.Second, func(ctx context.Context, id string, emit func([]byte)) error { return e.Run(ctx, "test-1", emit) })
	h := httptest.NewServer(s.TunerHandler())
	defer h.Close()
	defer s.Streams.Close()
	client := h.Client()
	client.Timeout = 57 * time.Second
	res, err := client.Get(h.URL + "/auto/v901")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("status %d", res.StatusCode)
	}
	var f bytes.Buffer
	prev := time.Now()
	var longest time.Duration
	var written int
	var until time.Time
	var confirmed engine.Status
	buf := make([]byte, 32<<10)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			f.Write(buf[:n])
			now := time.Now()
			if d := now.Sub(prev); d > longest {
				longest = d
			}
			prev = now
			written += n
			if until.IsZero() {
				active := e.Status()
				if len(active) == 1 && active[0].Primary == 2 && active[0].Failovers == 1 {
					until = time.Now().Add(4 * time.Second)
				}
			} else if now.After(until) {
				active := e.Status()
				if len(active) != 1 {
					t.Fatal("lost channel")
				}
				confirmed = active[0]
				s.Streams.Stop("test-1")
				until = time.Now().Add(time.Hour)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	s.Streams.Close()
	if err := e.FlushMetrics(context.Background()); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 2 || confirmed.Primary != 2 || confirmed.Failovers != 1 || confirmed.OutputRestarts != 0 || s.Streams.Status().Viewers != 0 || e.Budget.Snapshot().Total != 0 {
		t.Fatalf("failed to restore: %+v", confirmed)
	}
	delay := time.Duration(opened.Load() - returned.Load())
	if returned.Load() == 0 || delay < 0 || delay > 3*time.Second || longest > 5*time.Second {
		t.Fatalf("replacement took %v after eligibility, longest HTTP pause %v", delay, longest)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	decode := exec.CommandContext(ctx, ff, "-nostdin", "-v", "error", "-xerror", "-threads", "1", "-i", "pipe:0", "-map", "0:v:0", "-map", "0:a:0", "-f", "null", "-")
	decode.Stdin = &f
	if output, err := decode.CombinedOutput(); err != nil || len(output) != 0 {
		t.Fatalf("strict decode: %v %s", err, output)
	}
	t.Logf("one HTTP response %d bytes, long gap %v, eligible-to-launch %v, engine gap %d ms, output restarts %d, switches %d, remaining viewers %d", written, longest, delay, confirmed.SwitchGapMS, confirmed.OutputRestarts, confirmed.Failovers, s.Streams.Status().Viewers)
}

package tuner

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"antennarr/internal/stream"
)

// Exercise the grace period, rapid HTTP disconnects, and late joining on
// both tuner routes. Decode both recordings, including the shared replay.
func TestSharedTransportRetunesDecode(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated H.264 fixtures")
	}
	s := testServer(t)
	runner := stream.FixtureRunner("ffmpeg", dir)
	var runs atomic.Int32
	s.Streams = stream.NewTransport(4, 10*time.Second, func(ctx context.Context, id string, emit func([]byte)) error {
		runs.Add(1)
		return runner(ctx, id, emit)
	})
	httpd := httptest.NewServer(s.TunerHandler())
	defer httpd.Close()
	defer s.Streams.Close()
	client := httpd.Client()
	client.Timeout = 20 * time.Second
	var maxTune time.Duration
	open := func(path string) io.ReadCloser {
		t.Helper()
		start := time.Now()
		res, err := client.Get(httpd.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			t.Fatalf("%s returned %d", path, res.StatusCode)
		}
		maxTune = max(time.Since(start), maxTune)
		return res.Body
	}
	waitCount := func(n int) {
		t.Helper()
		limit := time.Now().Add(2 * time.Second)
		for s.Streams.Status().Viewers != n {
			if time.Now().After(limit) {
				t.Fatalf("want %d viewers, got %+v", n, s.Streams.Status())
			}
			time.Sleep(time.Millisecond)
		}
	}
	short := func() {
		t.Helper()
		b := open("/auto/v901")
		defer b.Close()
		if _, err := io.CopyN(io.Discard, b, 1316); err != nil {
			t.Fatal(err)
		}
	}
	short()
	waitCount(0)
	maxTune = 0
	drain := func(b io.ReadCloser) <-chan []byte {
		out := make(chan []byte, 1)
		go func() {
			defer b.Close()
			data, err := io.ReadAll(io.LimitReader(b, 8<<20))
			if err != nil {
				t.Errorf("unexpected HTTP read: %v", err)
			}
			out <- data
		}()
		return out
	}
	steady := drain(open("/auto/v901"))
	for range 12 {
		short()
		waitCount(1)
	}
	warm := drain(open("/stream/" + s.broadcastID("test-1")))
	waitCount(2)
	time.Sleep(2500 * time.Millisecond)
	if !s.Streams.Stop("test-1") {
		t.Fatal("lost the shared channel")
	}
	for name, capture := range map[string]<-chan []byte{"steady": steady, "late": warm} {
		body := <-capture
		if len(body) < 1316 || len(body)%188 != 0 {
			t.Fatalf("invalid %s capture length %d", name, len(body))
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-xerror", "-threads", "1", "-i", "pipe:0", "-map", "0:v:0", "-map", "0:a:0", "-f", "null", "-")
		cmd.Stdin = bytes.NewReader(body)
		d, err := cmd.CombinedOutput()
		cancel()
		if err != nil || len(d) != 0 {
			t.Fatalf("invalid %s decode %s (%v)", name, d, err)
		}
		t.Logf("%s decoded video and audio from %d transport bytes", name, len(body))
	}
	waitCount(0)
	if runs.Load() != 1 {
		t.Fatalf("%d upstreams", runs.Load())
	}
	t.Logf("one FFmpeg upstream, 15 HTTP tunes, 0 slots left in use, slowest non-initial tune %v", maxTune)
}

package tuner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"antennarr/internal/stream"
)

// Use real sockets and both tuner URLs. Publish one numbered packet at a
// time so a client cannot pass the test by reading a backlog after a retune.
func TestLiveHTTPDisconnectAndReconnectKeepOtherViewerContinuous(t *testing.T) {
	s := testServer(t)
	packets := make(chan byte)
	var starts atomic.Int32
	s.Streams = stream.New(2, time.Minute, func(ctx context.Context, _ string, emit func([]byte)) error {
		starts.Add(1)
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case n := <-packets:
				emit([]byte{n})
			}
		}
	})
	httpd := httptest.NewServer(s.TunerHandler())
	defer httpd.Close()
	defer s.Streams.Close()
	client := httpd.Client()
	client.Timeout = 10 * time.Second
	waitCount := func(want int) {
		t.Helper()
		until := time.Now().Add(2 * time.Second)
		for s.Streams.Status().Viewers != want {
			if time.Now().After(until) {
				t.Fatalf("want %d attached viewers, got %+v", want, s.Streams.Status())
			}
			time.Sleep(time.Millisecond)
		}
	}
	pump := func(n byte) {
		t.Helper()
		select {
		case packets <- n:
		case <-time.After(2 * time.Second):
			t.Fatal("controller stopped")
		}
	}
	check := func(b io.Reader, n byte) {
		t.Helper()
		var buf [1]byte
		if _, err := io.ReadFull(b, buf[:]); err != nil || buf[0] != n {
			t.Fatalf("expected packet %d, got %d: %v", n, buf[0], err)
		}
	}
	tune := func(path string, viewers int, n byte) io.ReadCloser {
		t.Helper()
		var res *http.Response
		var err error
		ready := make(chan struct{})
		go func() { res, err = client.Get(httpd.URL + path); close(ready) }()
		waitCount(viewers)
		pump(n)
		<-ready
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			t.Fatalf("tune returned %d", res.StatusCode)
		}
		check(res.Body, n)
		return res.Body
	}
	steady := tune("/stream/"+s.broadcastID("test-1"), 1, 0)
	defer steady.Close()
	for n := byte(1); n <= 9; n += 2 {
		other := tune("/auto/v901", 2, n)
		check(steady, n)
		other.Close()
		waitCount(1)
		pump(n + 1)
		check(steady, n+1)
	}
	steady.Close()
	waitCount(0)
	again := tune("/auto/v901", 1, 11)
	again.Close()
	waitCount(0)
	if starts.Load() != 1 {
		t.Fatalf("%d pipelines for one channel", starts.Load())
	}
}

type viewerWriter struct {
	*httptest.ResponseRecorder
	deadline           time.Time
	writeErr, flushErr error
	stall              chan struct{}
}

func (w *viewerWriter) SetWriteDeadline(d time.Time) error { w.deadline = d; return nil }
func (w *viewerWriter) Write(data []byte) (int, error) {
	if w.stall != nil {
		<-w.stall
	}
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return w.ResponseRecorder.Write(data)
}
func (w *viewerWriter) FlushError() error { return w.flushErr }

// Use net.Pipe's actual write deadline with a peer that never reads.
type stalledResponse struct {
	net.Conn
	header http.Header
}

func (w stalledResponse) Header() http.Header { return w.header }
func (w stalledResponse) WriteHeader(int)     {}
func (w stalledResponse) FlushError() error   { return nil }

func TestViewerWriteDeadlineFreesOnlySlotForImmediateRetune(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := captureViewerLog(t)
		s := testServer(t)
		s.Streams.SetLimit(1)
		writer, peer := net.Pipe()
		defer writer.Close()
		defer peer.Close()
		w := stalledResponse{writer, make(http.Header)}
		go s.TunerHandler().ServeHTTP(w, httptest.NewRequest("GET", "/auto/v901", nil))
		synctest.Wait()
		time.Sleep(5*time.Second - time.Millisecond)
		if s.Streams.Status().Viewers != 1 {
			t.Fatal("write deadline fired early")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if s.Streams.Status().Viewers != 0 || !strings.Contains(log.String(), `"reason":"write_timeout"`) {
			t.Fatal("blocked write failed to release viewer", log.String())
		}
		next, err := s.Streams.SubscribeViewer(t.Context(), "test-1", "720")
		if err != nil || next.Join != "reconnect" {
			t.Fatal("replacement lost warm controller", err)
		}
		next.Release()
	})
}

func TestCancellationReleasesSlotWhileWriterIsStalled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testServer(t)
		frames := make(chan []byte)
		s.Streams = stream.New(1, time.Minute, func(ctx context.Context, _ string, emit func([]byte)) error {
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case packet := <-frames:
					emit(packet)
				}
			}
		})
		defer s.Streams.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w := &viewerWriter{ResponseRecorder: httptest.NewRecorder(), stall: make(chan struct{})}
		unstall := sync.OnceFunc(func() { close(w.stall) })
		defer unstall()
		go s.TunerHandler().ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/auto/v901", nil))
		frames <- []byte{1}
		synctest.Wait()
		if w.deadline.IsZero() {
			t.Fatal("writer not blocked in the media send")
		}
		cancel()
		synctest.Wait()
		if s.Streams.Status().Viewers != 0 {
			t.Fatal("stalled writer retained a cancelled viewer")
		}
		next, err := s.Streams.SubscribeViewer(t.Context(), "test-1", "720")
		if err != nil || next.Join != "reconnect" {
			t.Fatal("retune unavailable", err)
		}
		defer next.Release()
		unstall()
		synctest.Wait()
		frames <- []byte{2}
		if !bytes.Equal(<-next.Data, []byte{2}) || s.Streams.Status().Viewers != 1 {
			t.Fatal("old writer released the replacement")
		}
	})
}

func captureViewerLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&b, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &b
}

func TestViewerLogIdentifiesStageWithoutClientOrSourceDetails(t *testing.T) {
	sensitive := errors.New("secret-provider.invalid?token=secret-source")
	for _, tc := range []struct {
		reason       string
		write, flush error
	}{
		{"write_failed", sensitive, nil},
		{"write_timeout", os.ErrDeadlineExceeded, nil},
		{"flush_failed", nil, sensitive},
		{"flush_timeout", nil, os.ErrDeadlineExceeded},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			log := captureViewerLog(t)
			s := testServer(t)
			s.Config.Channels[0].ID = "https://secret-source.invalid/watch?secret-key"
			req := httptest.NewRequest("GET", "/auto/v901?session=secret-id", nil)
			req.Header.Set("Authorization", "secret-client")
			req.Header.Set("User-Agent", "secret-player")
			req.RemoteAddr = "192.0.2.55:5443"
			w := &viewerWriter{ResponseRecorder: httptest.NewRecorder(), writeErr: tc.write, flushErr: tc.flush}
			s.TunerHandler().ServeHTTP(w, req)
			s.Streams.Close()
			if strings.Contains(log.String(), "secret") || strings.Contains(log.String(), "192.0.2.55") {
				t.Fatal("viewer diagnostic leaked private information")
			}
			var row map[string]any
			if json.Unmarshal(log.Bytes(), &row) != nil || row["reason"] != tc.reason ||
				row["viewer_id"] != float64(1) || row["channel_id"] != "redacted" ||
				row["first_byte_ms"] != float64(-1) || row["bytes_flushed"] != float64(0) || row["last_flush_age_ms"] != float64(-1) {
				t.Fatal("wrong exit record", log.String())
			}
			if s.Streams.Status().Viewers != 0 {
				t.Fatal("slot leaked")
			}
		})
	}
}

func TestViewerStartupAndRecoveryUseSeparateDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := captureViewerLog(t)
		packets := make(chan []byte)
		w := &viewerWriter{ResponseRecorder: httptest.NewRecorder()}
		sub := &stream.Subscription{ID: 8, Data: packets, Join: "retune", Release: func() string { return "video_codec_change" }}
		go serveViewer(w, httptest.NewRequest("GET", "/auto/v901", nil), "test-1", sub)
		synctest.Wait()
		time.Sleep(3 * time.Second)
		packets <- []byte{1}
		synctest.Wait()
		if !w.deadline.IsZero() {
			t.Fatal("deadline retained during recovery")
		}
		time.Sleep(40 * time.Second)
		packets <- []byte{2}
		synctest.Wait()
		time.Sleep(7 * time.Second)
		close(packets)
		synctest.Wait()
		if !bytes.Equal(w.Body.Bytes(), []byte{1, 2}) {
			t.Fatal("recovery interrupted")
		}
		for _, part := range []string{`"join":"retune"`, `"first_byte_ms":3000`, `"reason":"video_codec_change"`, `"max_flush_gap_ms":40000`, `"last_flush_age_ms":7000`, `"bytes_flushed":2`} {
			if !strings.Contains(log.String(), part) {
				t.Fatal("missing playback diagnostic", part, log.String())
			}
		}
		timeout := httptest.NewRecorder()
		serveViewer(timeout, httptest.NewRequest("GET", "/auto/v901", nil), "test-1", &stream.Subscription{
			ID: 9, Data: make(chan []byte), Release: func() string { return "" },
		})
		if timeout.Code != http.StatusGatewayTimeout || !strings.Contains(log.String(), `"reason":"startup_timeout"`) {
			t.Fatal("unbounded startup", timeout.Code, log.String())
		}
	})
}

// Keep one HTTP request open beyond the original playback report. Advancing
// a fake clock tests the tuner's lifetime, not Plex's own session expiry.
func TestLongTuneEndsAtCodecBoundaryAndReopensCleanly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := captureViewerLog(t)
		s := testServer(t)
		var calls atomic.Int32
		s.Streams = stream.New(1, time.Minute, func(ctx context.Context, _ string, emit func([]byte)) error {
			if calls.Add(1) == 1 {
				for range 300 {
					emit([]byte{1})
					time.Sleep(time.Second)
				}
				return stream.ErrCodecChange
			}
			emit([]byte{2})
			return nil
		})
		defer s.Streams.Close()
		h := s.TunerHandler()
		for _, want := range [][]byte{bytes.Repeat([]byte{1}, 300), {2}} {
			w := tunerRequest(h, "GET", "/auto/v901")
			if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), want) || s.Streams.Status().Viewers != 0 {
				t.Fatalf("unexpected media after retuning: status %d, bytes %d", w.Code, w.Body.Len())
			}
		}
		if !strings.Contains(log.String(), `"reason":"video_codec_change"`) || !strings.Contains(log.String(), `"duration_ms":300000`) {
			t.Fatal("codec boundary or five-minute session missing", log.String())
		}
	})
}

// A cached random-access picture alone must not commit HTTP 200 and
// disable the startup timer while a shared upstream is stalled.
func TestStalledTransportJoinWaitsForLiveMedia(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires transport fixture")
	}
	fixture, err := os.ReadFile(filepath.Join(dir, "720.ts"))
	const split = 1730 * 188
	if err != nil || len(fixture) <= split {
		t.Fatalf("missing or short transport fixture: %v", err)
	}
	synctest.Test(t, func(t *testing.T) {
		s := testServer(t)
		resume := make(chan struct{})
		s.Streams = stream.NewTransport(2, time.Minute, func(ctx context.Context, _ string, emit func([]byte)) error {
			emit(fixture[:split])
			select {
			case <-resume:
				emit(fixture[split:])
			case <-ctx.Done():
			}
			<-ctx.Done()
			return ctx.Err()
		})
		defer s.Streams.Close()
		h := s.TunerHandler()
		tune := func(ctx context.Context) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			go h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/auto/v901", nil))
			synctest.Wait()
			return w
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		steady := tune(ctx)
		initial := steady.Body.Len()
		if initial == 0 {
			t.Fatal("first viewer received no video")
		}
		stalled := tune(t.Context())
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if stalled.Code != http.StatusGatewayTimeout || s.Streams.Status().Viewers != 1 {
			t.Fatalf("stalled join returned %d with %d bytes, viewers %d", stalled.Code, stalled.Body.Len(), s.Streams.Status().Viewers)
		}
		warm := tune(ctx)
		if warm.Body.Len() != 0 {
			t.Fatal("replay committed without live media")
		}
		close(resume)
		synctest.Wait()
		if steady.Body.Len() <= initial || warm.Code != http.StatusOK ||
			!bytes.HasSuffix(warm.Body.Bytes(), steady.Body.Bytes()[initial:]) {
			t.Fatal("recovery failed to reach both viewers")
		}
		cancel()
		synctest.Wait()
		if s.Streams.Status().Viewers != 0 {
			t.Fatal("cancelled viewers retained slots")
		}
		// The grace-period controller still has a cached picture.
		reconnect := tune(t.Context())
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if reconnect.Code != http.StatusGatewayTimeout || s.Streams.Status().Viewers != 0 {
			t.Fatal("stale grace-period replay kept a reconnect open")
		}
	})
}

// One warm-tune replay can be 4 MiB. A peer reading 64 KiB every 100 ms
// makes continuous progress but needs more than five seconds for that burst.
func TestViewerLargeReplayDeadline(t *testing.T) {
	replay := make([]byte, 4<<20)
	for i := range replay {
		replay[i] = byte(i >> 16)
	}
	for _, tc := range []struct {
		name               string
		chunk, reads       int
		interval, duration time.Duration
		wantErr            error
	}{
		{"steady", 64 << 10, 64, 100 * time.Millisecond, 6400 * time.Millisecond, nil},
		{"stops", 256 << 10, 1, time.Second, 6 * time.Second, os.ErrDeadlineExceeded},
		{"trickle", 256 << 10, 2, 4 * time.Second, 10 * time.Second, os.ErrDeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				writer, peer := net.Pipe()
				defer peer.Close()
				w := stalledResponse{writer, make(http.Header)}
				done := make(chan error, 1)
				start := time.Now()
				go func() {
					_, err := flushMedia(http.NewResponseController(w), w, replay)
					writer.Close()
					done <- err
				}()
				got := make([]byte, tc.chunk*tc.reads)
				for i := range tc.reads {
					time.Sleep(tc.interval)
					if _, err := io.ReadFull(peer, got[i*tc.chunk:(i+1)*tc.chunk]); err != nil {
						t.Fatalf("read %d failed: %v", i, err)
					}
				}
				if err := <-done; !errors.Is(err, tc.wantErr) || time.Since(start) != tc.duration {
					t.Fatalf("write ended after %v: %v", time.Since(start), err)
				}
				if !bytes.Equal(replay[:len(got)], got) {
					t.Fatal("replay bytes changed")
				}
			})
		})
	}
}

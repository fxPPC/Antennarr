package tuner

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"antennarr/internal/admin"
	"antennarr/internal/stream"
)

func TestReconnectOverlappingTunerRequestsShareOnePipeline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := captureViewerLog(t)
		s := testServer(t)
		s.Admin = &admin.API{}
		var starts atomic.Int32
		pump := make(chan byte)
		s.Streams = stream.New(4, time.Second, func(ctx context.Context, _ string, send func([]byte)) error {
			starts.Add(1)
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case n := <-pump:
					send([]byte{n})
				}
			}
		})
		defer s.Streams.Close()
		h := s.TunerHandler()
		tune := func(path string) (*httptest.ResponseRecorder, context.CancelFunc) {
			ctx, cancel := context.WithCancel(t.Context())
			w := httptest.NewRecorder()
			go h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", path, nil))
			synctest.Wait()
			return w, cancel
		}
		hdhr, m3u := "/auto/v901", "/stream/"+s.broadcastID("test-1")
		var steady []*httptest.ResponseRecorder
		for range 3 {
			w, cancel := tune(hdhr)
			defer cancel()
			steady = append(steady, w)
		}
		other, closeOther := tune(m3u)
		pump <- 0
		synctest.Wait()
		for i, delay := range []int{30, 70, 120, 180} {
			next, cancel := tune([]string{hdhr, m3u}[i%2])
			if st := s.Streams.Status(); st.Viewers != 4 || !st.Outgoing[0].ReconnectPending {
				t.Fatal("not waiting on active channel", st)
			}
			time.Sleep(time.Duration(delay) * time.Millisecond)
			if next.Body.Len() != 0 || other.Body.Len() != 1 || s.Streams.Status().Viewers != 4 {
				t.Fatal("preemption, premature response, or overbooking")
			}
			closeOther()
			synctest.Wait()
			st := s.Streams.Status()
			if st.Viewers != 4 || st.Outgoing[0].ReconnectPending || st.Outgoing[0].Connections[3].AdmissionWaitMS != int64(delay) {
				t.Fatalf("unexpected overlap after %d ms: %+v", delay, st)
			}
			pump <- byte(i + 1)
			synctest.Wait()
			if next.Code != http.StatusOK || !bytes.Equal(next.Body.Bytes(), []byte{byte(i + 1)}) {
				t.Fatalf("replacement %d: %d %v", i, next.Code, next.Body.Bytes())
			}
			other, closeOther = next, cancel
		}
		closeOther()
		synctest.Wait()
		for _, w := range steady {
			if !bytes.Equal(w.Body.Bytes(), []byte{0, 1, 2, 3, 4}) {
				t.Fatal("other viewer interrupted", w.Body.Bytes())
			}
		}
		if starts.Load() != 1 || s.Streams.Status().Viewers != 3 || !strings.Contains(log.String(), `"admission_wait_ms":180`) {
			t.Fatal("unexpected pipeline or missing wait diagnostic", log.String())
		}
	})
}

func TestActiveDeliveryDistinguishesWriterAndSourceStalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := captureViewerLog(t)
		s := testServer(t)
		pump := make(chan []byte)
		s.Streams = stream.New(1, time.Second, func(ctx context.Context, _ string, send func([]byte)) error {
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case data := <-pump:
					send(data)
				}
			}
		})
		defer s.Streams.Close()
		h := s.Handler()
		status := func() stream.Connection {
			t.Helper()
			synctest.Wait()
			w := httptest.NewRecorder()
			req := httptest.NewRequest("GET", "/api/status", nil)
			req.SetBasicAuth("admin", s.Password)
			h.ServeHTTP(w, req)
			var st stream.Status
			if json.Unmarshal(w.Body.Bytes(), &st) != nil || len(st.Outgoing) != 1 || len(st.Outgoing[0].Connections) != 1 ||
				strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "192.0.2.5") {
				t.Fatal("invalid or unsafe viewer diagnostics", w.Body.String())
			}
			return st.Outgoing[0].Connections[0]
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w := &viewerWriter{ResponseRecorder: httptest.NewRecorder(), stall: make(chan struct{})}
		request := httptest.NewRequestWithContext(ctx, "GET", "/auto/v901?session=private-key", nil)
		request.Header.Set("User-Agent", "private-player")
		request.RemoteAddr = "192.0.2.5:1729"
		go h.ServeHTTP(w, request)
		pump <- []byte{0}
		synctest.Wait()
		pump <- []byte{1, 2}
		pump <- []byte{3, 4, 5}
		synctest.Wait()
		time.Sleep(time.Second)
		if c := status(); c.ViewerID != 1 || c.Join != "fresh" || c.BytesFlushed != 0 || c.FirstByteMS != -1 || c.LastFlushAgeMS != -1 ||
			c.QueuedBytes != 5 || c.QueuedChunks != 2 || c.PeakQueuedBytes != 5 || c.PeakQueuedChunks != 2 {
			t.Fatal("writer pressure or timing incorrect", c)
		}
		close(w.stall)
		synctest.Wait()
		time.Sleep(2750 * time.Millisecond)
		if c := status(); c.DurationMS != 3750 || c.FirstByteMS != 1000 || c.BytesFlushed != 6 || c.LastFlushAgeMS != 2750 ||
			c.QueuedBytes != 0 || c.QueuedChunks != 0 || c.PeakQueuedBytes != 5 || c.PeakQueuedChunks != 2 {
			t.Fatal("source stall misreported as writer pressure", c)
		}
		pump <- []byte{6}
		if c := status(); c.BytesFlushed != 7 || c.LastFlushAgeMS != 0 || c.MaxFlushGapMS != 2750 {
			t.Fatal("recovery timing incorrect", c)
		}
		cancel()
		synctest.Wait()
		if len(s.Streams.Status().Outgoing) != 0 || strings.Contains(log.String(), "private") || strings.Contains(log.String(), "192.0.2.5") {
			t.Fatal("inactive viewer retained or private data logged")
		}
		for _, part := range []string{`"reason":"request_cancelled"`, `"peak_queued_bytes":5`, `"peak_queued_chunks":2`, `"max_flush_gap_ms":2750`} {
			if !strings.Contains(log.String(), part) {
				t.Fatal("missing final diagnostic", part, log.String())
			}
		}
	})
}

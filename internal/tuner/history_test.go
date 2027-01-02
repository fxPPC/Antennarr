package tuner

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"antennarr/internal/admin"
	"antennarr/internal/monitor"
)

func TestViewerHistoryWithLoggingDisabled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError})))
		defer slog.SetDefault(prev)
		s := testServer(t)
		s.Streams.SetLimit(1)
		h := s.TunerHandler()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, "GET", "/auto/v901?key=secret", nil)
		req.RemoteAddr = "192.0.2.1:441"
		req.Header.Set("User-Agent", "secret")
		go h.ServeHTTP(httptest.NewRecorder(), req)
		synctest.Wait()
		if len(s.Streams.RecentViewers()) != 0 {
			t.Fatal("active request shown as ended")
		}
		if w := tunerRequest(h, "GET", "/stream/"+s.broadcastID("test-1")); w.Code != 503 {
			t.Fatal("full tuner accepted another viewer")
		}
		cancel()
		synctest.Wait()
		rows := s.Streams.RecentViewers()
		if len(rows) != 2 {
			t.Fatal("missing events", rows)
		}
		end, reject := rows[0], rows[1]
		if end.Kind != "ended" || end.Reason != "request_cancelled" || end.Route != "hdhr" || end.Join != "fresh" || end.ViewerID != 1 || end.Channel != "test-1" ||
			end.BytesFlushed != 1316 || end.DurationMS != 250 || end.LastFlushAgeMS != 250 || end.PeakQueuedBytes != 1316 || end.At.Location() != time.UTC {
			t.Fatal("wrong end record", end)
		}
		if reject.Kind != "rejected" || reject.ViewerID != 0 || reject.Route != "m3u" || reject.AdmissionWaitMS != 250 ||
			reject.Reason != "tuner_unavailable" || reject.FirstByteMS != -1 || reject.LastFlushAgeMS != -1 {
			t.Fatal("wrong refusal record", reject)
		}
		data, err := json.Marshal(rows)
		if err != nil || strings.Contains(string(data), "secret") || strings.Contains(string(data), "192.0.2.1") {
			t.Fatal("client data stored")
		}
	})
}

func TestViewerHistoryOnlyOnAuthenticatedMonitor(t *testing.T) {
	s := testServer(t)
	s.Streams.RecordRejection("station-9", "hdhr", "tuner_unavailable", time.Millisecond)
	s.Admin = &admin.API{Monitor: func(context.Context) (monitor.Snapshot, error) {
		return monitor.Snapshot{RecentViewers: s.Streams.RecentViewers()}, nil
	}}
	h := s.AdminHandler()
	for _, tc := range []struct {
		path    string
		login   bool
		status  int
		visible bool
	}{
		{"/api/monitor", false, 401, false},
		{"/api/status", true, 200, false},
		{"/api/monitor", true, 200, true},
	} {
		r := httptest.NewRequest("GET", tc.path, nil)
		if tc.login {
			r.SetBasicAuth("admin", s.Password)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || strings.Contains(w.Body.String(), "station-9") != tc.visible ||
			strings.Contains(w.Body.String(), `"recent_viewers"`) != tc.visible ||
			tc.visible && w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("unexpected monitor access or caching", tc, w.Code)
		}
	}
	if w := tunerRequest(s.TunerHandler(), "GET", "/api/monitor"); w.Code != 404 {
		t.Fatal("tuner exposed administration")
	}
}

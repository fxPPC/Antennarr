package tuner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"antennarr/internal/stream"
)

func TestThumbnailRouteRequiresAuthenticationAndActiveOutput(t *testing.T) {
	m := stream.NewTransport(1, time.Second, func(ctx context.Context, _ string, _ func([]byte)) error {
		<-ctx.Done()
		return ctx.Err()
	})
	defer m.Close()
	s := &Server{Streams: m, Password: "fixture password"}
	h := s.AdminHandler()
	code := func(method string, auth bool) int {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/api/outgoing/fixture/thumbnail?capture=1", nil)
		if auth {
			r.SetBasicAuth("admin", s.Password)
		}
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized && w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("thumbnail route missing private cache control: %v", w.Header())
		}
		return w.Code
	}
	if got := code(http.MethodGet, false); got != http.StatusUnauthorized {
		t.Fatalf("unauthenticated thumbnail status=%d", got)
	}
	if got := code(http.MethodGet, true); got != http.StatusNotFound {
		t.Fatalf("inactive thumbnail status=%d", got)
	}
	_, release, err := m.Subscribe("fixture", "")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if got := code(http.MethodGet, true); got != http.StatusNoContent {
		t.Fatalf("pending thumbnail status=%d", got)
	}
	if got := code(http.MethodHead, true); got != http.StatusNoContent {
		t.Fatalf("pending thumbnail HEAD status=%d", got)
	}
}

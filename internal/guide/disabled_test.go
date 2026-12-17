package guide

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"antennarr/internal/catalog"
)

func TestGlobalGuideSwitch(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var calls atomic.Int32
	started := make(chan struct{})
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return guideResponse(r, 200, `<tv><channel id="fixture"><display-name>Fixture</display-name></channel></tv>`), nil
	})}
	ctx := context.Background()
	s, err := New(store, client)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetFeed(ctx, "primary", "https://fixture.example/guide"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Refresh(ctx) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("download never started")
	}
	s.SetDisabled(true)
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("download was not cancelled", err)
	}
	s.PreferencesChanged()
	for _, force := range []bool{false, true} {
		if err := s.refresh(ctx, force); !errors.Is(err, ErrGuidesDisabled) {
			t.Fatal("disabled refresh", err)
		}
	}
	if _, err = s.Programmes(ctx, "primary"); !errors.Is(err, ErrGuidesDisabled) {
		t.Fatal("disabled export", err)
	}
	w := httptest.NewRecorder()
	s.Admin(w, httptest.NewRequest(http.MethodPost, "/api/guide/refresh", strings.NewReader(`{"profile_id":"primary"}`)))
	if w.Code != http.StatusBadRequest || calls.Load() != 1 {
		t.Fatal("manual refresh bypassed switch", w.Code, calls.Load())
	}
	s.SetDisabled(false)
	if err := s.refresh(ctx, false); err != nil || calls.Load() != 2 {
		t.Fatal("guide did not resume", err, calls.Load())
	}
}

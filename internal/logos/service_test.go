package logos

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"antennarr/internal/guide"
	"antennarr/internal/ingest"
)

func picture(t *testing.T, x, y int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, x, y))
	img.Set(0, 0, color.NRGBA{R: 255, A: 120})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestNormalise(t *testing.T) {
	// Generated 8×4 red frame, lossless WebP.
	webp, err := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvB8AAAAcQ9Y/+ByKi/wEA")
	if err != nil {
		t.Fatal(err)
	}
	var j bytes.Buffer
	if err := jpeg.Encode(&j, image.NewGray(image.Rect(0, 0, 10, 20)), nil); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		raw  []byte
		w, h int
	}{
		{j.Bytes(), 10, 20}, {webp, 8, 4}, {picture(t, 640, 360), 320, 180}, {picture(t, 1, 960), 1, 320}, {picture(t, 22, 10), 22, 10},
	} {
		out, err := Normalise(bytes.NewReader(append(tt.raw, "trailing private metadata"...)))
		if err != nil || bytes.Contains(out, []byte("private")) {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(out))
		if err != nil || img.Bounds().Dx() != tt.w || img.Bounds().Dy() != tt.h {
			t.Fatal("incorrect output", err)
		}
		if tt.w == 22 {
			if _, _, _, a := img.At(0, 0).RGBA(); a != 120*257 {
				t.Fatal("lost transparency")
			}
		}
	}
	for _, raw := range [][]byte{nil, []byte("<svg/>"), []byte("<html>"), picture(t, 4097, 1), picture(t, 32, 32)[:37]} {
		if _, err := Normalise(bytes.NewReader(raw)); err == nil {
			t.Fatal("invalid image accepted")
		}
	}
	if _, err := Normalise(bytes.NewReader(make([]byte, MaxBytes+1))); !errors.Is(err, ErrTooLarge) {
		t.Fatal(err)
	}
}

type fixtureTransport func(*http.Request) (*http.Response, error)

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fixture(t *testing.T, transport fixtureTransport) *Service {
	t.Helper()
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, err = store.SaveChannel(catalog.Channel{ID: "one", Number: "1", Name: "Fixture TV", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	rows, err := ingest.Parse([]byte(`#EXTM3U
#EXTINF:-1 tvg-logo="https://art.example/one?sig=private",Fixture TV
https://tv.example/one.ts`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Import(rows, "fixture"); err != nil {
		t.Fatal(err)
	}
	return &Service{Store: store, Client: &http.Client{Transport: transport}, Budget: budget.New(3, 1),
		Settings:        func() config.Settings { return config.Settings{} },
		GuideCandidates: func(context.Context) (map[string]string, error) { return nil, nil }}
}

func replyImage(body []byte) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))}
}

func TestAutomaticLogos(t *testing.T) {
	ctx := t.Context()
	calls := 0
	art := picture(t, 25, 25)
	s := fixture(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "art.example" || r.Header.Get("Authorization") != "" {
			t.Fatal("unexpected request")
		}
		return replyImage(art), nil
	})
	state := func() catalog.LogoInfo {
		m, err := s.Store.ChannelLogos(ctx, "primary")
		if err != nil {
			t.Fatal(err)
		}
		return m["one"]
	}
	release, ok := s.Budget.Reserve(1, "art.example", 1, true)
	if !ok {
		t.Fatal("fixture reservation")
	}
	s.refresh(ctx)
	if calls != 0 {
		t.Fatal("competed with playback")
	}
	release()
	s.refresh(ctx)
	info := state()
	if info.Revision == "" || info.Custom || strings.Contains(info.Source, "private") {
		t.Fatal("no local logo or leaked source")
	}
	s.refresh(ctx)
	if calls != 1 {
		t.Fatal("downloaded a fresh image")
	}
	if err := s.Store.SetCustomLogo(ctx, "primary", "one", picture(t, 7, 6)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.DB.Exec("UPDATE channel_logos SET refresh_after=0"); err != nil {
		t.Fatal(err)
	}
	s.refresh(ctx)
	if !state().Custom || state().Revision == info.Revision || calls != 1 {
		t.Fatal("custom logo lost")
	}
	if err := s.Store.SetCustomLogo(ctx, "primary", "one", nil); err != nil {
		t.Fatal(err)
	}
	art = []byte("not an image")
	s.refresh(ctx)
	s.refresh(ctx)
	if state().Revision != info.Revision || calls != 2 {
		t.Fatal("failed refresh displaced last good logo or retried immediately", calls)
	}
	// A slow request cannot reinstate a logo after its mapping disappeared.
	if _, err := s.Store.DB.Exec("DELETE FROM mappings"); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.CacheLogo(ctx, "one", "https://art.example/one?sig=private", false, picture(t, 2, 2), time.Now()); err != nil {
		t.Fatal(err)
	}
	if state().Revision != "" {
		t.Fatal("stale result committed or removed mapping still served")
	}
}

func TestMatchedGuideLogoAndFallback(t *testing.T) {
	for _, broken := range []bool{true, false} {
		ctx := t.Context()
		var hosts []string
		s := fixture(t, func(r *http.Request) (*http.Response, error) {
			hosts = append(hosts, r.URL.Host)
			if r.URL.Host == "guide.example" && broken {
				return replyImage([]byte("missing")), nil
			}
			return replyImage(picture(t, 15, 10)), nil
		})
		g, err := guide.New(s.Store, &http.Client{Transport: fixtureTransport(func(r *http.Request) (*http.Response, error) {
			return replyImage([]byte(`<tv><channel id="x"><display-name>Fixture TV</display-name><icon src="https://guide.example/icon"/></channel></tv>`)), nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		if err = g.SetFeed(ctx, "primary", "https://guide.example/feed"); err != nil {
			t.Fatal(err)
		}
		if err = g.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		s.GuideCandidates = g.LogoCandidates
		s.refresh(ctx)
		s.refresh(ctx)
		want := "guide.example"
		if broken {
			want += ",art.example"
		}
		if strings.Join(hosts, ",") != want {
			t.Fatal("selection", hosts)
		}
		if _, _, err := s.Store.AdminLogo(ctx, "primary", "one"); err != nil {
			t.Fatal(err)
		}
	}
}

// Direct transport tests use no channel selection. Background requests always
// supply their planned targets for the catalogue to revalidate at dispatch.
func (s *Service) download(ctx context.Context, raw string) ([]byte, error) {
	return s.downloadSelected(ctx, raw, s.generation(), nil)
}

func TestPreemptAndRedirects(t *testing.T) {
	begin := make(chan struct{})
	s := fixture(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "art.example" {
			t.Error("followed invalid redirect")
		}
		if r.URL.Path == "/redirect" {
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"http://127.0.0.1/"}}, Body: http.NoBody}, nil
		}
		close(begin)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	if _, err := s.download(t.Context(), "https://art.example/redirect"); err == nil {
		t.Fatal("accepted redirect")
	}
	if _, err := s.download(t.Context(), "http://127.0.0.1/"); err == nil {
		t.Fatal("accepted private source")
	}
	done := make(chan struct{})
	go func() { defer close(done); s.refresh(t.Context()) }()
	select {
	case <-begin:
	case <-time.After(3 * time.Second):
		t.Fatal("no download")
	}
	s.Preempt()
	<-done
	if s.Budget.Snapshot().Total != 0 || len(s.retry) > 0 {
		t.Fatal("pre-emption leaked capacity or penalised artwork")
	}
}

func TestLogoDownloadLimits(t *testing.T) {
	calls := 0
	s := fixture(t, func(r *http.Request) (*http.Response, error) {
		calls++
		return replyImage(picture(t, 24, 24)), nil
	})
	s.Settings = func() config.Settings { return config.Settings{CheckAPISeconds: 30, CheckGlobalSeconds: 2} }
	const raw = "https://art.example/icon"
	release, ok := s.Budget.Reserve(1, "art.example", 2, false)
	if !ok {
		t.Fatal("missing test reservation")
	}
	if _, err := s.download(t.Context(), raw); !errors.Is(err, errDeferred) {
		t.Fatal("shared provider already in use", err)
	}
	release()
	if _, err := s.download(t.Context(), raw); err != nil {
		t.Fatal("first request", err)
	}
	if _, err := s.download(t.Context(), raw); !errors.Is(err, errDeferred) || calls != 1 {
		t.Fatal("ignored provider pacing", calls, err)
	}
	if s.Budget.Snapshot().Total != 0 {
		t.Fatal("leaked download reservation")
	}
}

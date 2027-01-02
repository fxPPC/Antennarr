package logos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"antennarr/internal/catalog"
)

func TestArtworkFailureDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   string
	}{
		{404, "not_found"}, {410, "not_found"}, {429, "rate_limit"}, {502, "http"}, {200, "invalid_image"}, {0, "network"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			calls := 0
			s := fixture(t, func(*http.Request) (*http.Response, error) {
				calls++
				if tc.status == 0 {
					return nil, errors.New("private signed request")
				}
				r := replyImage([]byte("not an image"))
				r.StatusCode = tc.status
				return r, nil
			})
			if s.Diagnostics() != nil {
				t.Fatal("invented state before first pass")
			}
			before := time.Now()
			s.refresh(t.Context())
			d := s.Diagnostics()["one"]
			if d.Issue != tc.want || d.State != "retry" || d.Choices != 1 || d.RetryAt < before.Add(6*time.Hour).Unix() {
				t.Fatalf("unexpected failure diagnostic %+v", d)
			}
			data, _ := json.Marshal(d)
			if strings.Contains(string(data), "private") || strings.Contains(string(data), "example") {
				t.Fatal("provider data in diagnostics")
			}
			delete(s.Diagnostics(), "one")
			s.refresh(t.Context())
			if calls != 1 || s.Diagnostics()["one"] != d {
				t.Fatal("reader or cooling link affected scheduling")
			}
		})
	}
}

func TestLogoAlternativeAndCachedRefresh(t *testing.T) {
	data := picture(t, 16, 16)
	good := true
	s := fixture(t, func(r *http.Request) (*http.Response, error) {
		result := replyImage(data)
		if !good || r.URL.Host == "guide.example" {
			result.StatusCode = 404
		}
		return result, nil
	})
	s.GuideCandidates = func(context.Context) (map[string]string, error) {
		return map[string]string{"one": "https://guide.example/icon"}, nil
	}
	// A guide choice requires a current guide record to be admitted. Simulate
	// the failed choice here, then exercise the normal worker and cached result.
	now := time.Now()
	s.retry = map[[32]byte]retryWindow{sha256.Sum256([]byte("https://guide.example/icon")): {now.Add(time.Hour), "not_found"}}
	raw, d := s.choose(now, []string{"https://guide.example/icon", "https://art.example/one"}, "", catalog.LogoInfo{})
	if raw != "https://art.example/one" || d.State != "queued" || d.Issue != "not_found" || d.Choices != 2 || d.RetryAt != 0 {
		t.Fatal(d)
	}
	s.refresh(t.Context())
	if got := s.Diagnostics()["one"]; got.State != "ready" || got.Choices != 2 || got.Issue != "" {
		t.Fatal(got)
	}
	if _, e := s.Store.DB.Exec("UPDATE channel_logos SET refresh_after=0"); e != nil {
		t.Fatal(e)
	}
	good = false
	s.refresh(t.Context())
	d = s.Diagnostics()["one"]
	if d.State != "retry" || d.RetryAt != now.Add(time.Hour).Unix() {
		t.Fatal(d)
	}
	if _, _, err := s.Store.AdminLogo(t.Context(), "primary", "one"); err != nil {
		t.Fatal("lost working cache", err)
	}
}

func TestLogoDiagnosticsDuringDownload(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	data := picture(t, 24, 24)
	s := fixture(t, func(*http.Request) (*http.Response, error) { close(entered); <-release; return replyImage(data), nil })
	done := make(chan struct{})
	go func() { defer close(done); s.refresh(t.Context()) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("no download")
	}
	state := s.Diagnostics()
	delete(s.Diagnostics(), "one")
	close(release)
	<-done
	if state["one"].State != "queued" || s.Diagnostics()["one"].State != "ready" {
		t.Fatal("state snapshots not isolated")
	}
}

func TestArtworkDistinctLinksAndBodyFailures(t *testing.T) {
	const guide = "https://art.example/one"
	const alt = "https://art.example/two"
	if got := guideFirst(guide, []string{alt, guide}); !slices.Equal(got, []string{guide, alt}) {
		t.Fatal(got)
	}
	now := time.Now()
	service := &Service{retry: map[[32]byte]retryWindow{sha256.Sum256([]byte(guide)): {now.Add(time.Hour), "not_found"}}}
	_, status := service.choose(now, guideFirst(guide, []string{guide}), guide, catalog.LogoInfo{})
	if status.State != "retry" || status.Choices != 1 || status.Issue != "not_found" {
		t.Fatal(status)
	}
	_, err := Normalise(iotest.ErrReader(errors.New("private address")))
	if issueFor(err) != "network" || strings.Contains(err.Error(), "private") {
		t.Fatal("read error misclassified or leaked")
	}
	_, err = Normalise(bytes.NewReader(picture(t, 4100, 3)))
	if issueFor(err) != "oversize" {
		t.Fatal(err)
	}
}

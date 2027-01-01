package logos

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"antennarr/internal/config"
	"antennarr/internal/ingest"
)

func noLogoRequest(t *testing.T) fixtureTransport {
	t.Helper()
	return func(*http.Request) (*http.Response, error) {
		t.Error("unexpected artwork request")
		return nil, context.Canceled
	}
}

// A rejected image request must not advance either the host's or the global
// catalogue deadline. Check with the same account queue used at tune time.
func TestArtworkYieldsBeforePacing(t *testing.T) {
	for _, reason := range []string{"waiting viewer", "viewer during admission", "provider taken", "pause", "disabled tuner"} {
		t.Run(reason, func(t *testing.T) {
			s := fixture(t, noLogoRequest(t))
			s.Settings = config.FreshSettings
			rows, err := ingest.Parse([]byte("#EXTM3U\n#EXTINF:-1,Other\nhttps://art.example/live/u/p/3.ts\n"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Store.Import(rows, "fixture"); err != nil {
				t.Fatal(err)
			}
			now := time.Now().Unix()
			if _, err := s.Store.QueueAccount(now, time.Hour); err != nil {
				t.Fatal(err)
			}
			switch reason {
			case "waiting viewer":
				s.Live = func() bool { return true }
			case "viewer during admission":
				calls := 0
				s.Live = func() bool { calls++; return calls > 1 }
			case "provider taken":
				s.Live = func() bool {
					release, ok := s.Budget.Reserve(1, "art.example", 1, false)
					if ok {
						t.Cleanup(release)
					}
					return false
				}
			case "pause":
				// Simulate the pause completing just after the old settings
				// were read and before the request has a cancellation handle.
				s.Settings = func() config.Settings {
					checked := config.FreshSettings()
					s.Preempt()
					return checked
				}
			case "disabled tuner":
				s.GuideCandidates = func(ctx context.Context) (map[string]string, error) {
					p, err := s.Store.Profile("primary")
					if err != nil {
						t.Fatal(err)
					}
					p.Enabled = false
					if _, err := s.Store.SaveProfile(p); err != nil {
						t.Fatal(err)
					}
					return nil, nil
				}
			}
			s.refresh(t.Context())
			if _, err := s.Store.QueueAccount(now+12, time.Hour); err != nil {
				t.Fatal("provider unavailable at tune deadline", err)
			}
			if ready, err := s.Store.ReserveCheck("art.example", "api", 0, 2*time.Second, 33*time.Second); err != nil || ready != 0 {
				t.Fatal("unused provider or global slot consumed", ready, err)
			}
			if len(s.retry) != 0 {
				t.Error("local cancellation marked a logo as broken")
			}
		})
	}
}

func TestArtworkRateLimitAndAlternateSource(t *testing.T) {
	calls := 0
	s := fixture(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host == "art.example" {
			return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"3600"}}, Body: http.NoBody}, nil
		}
		return replyImage(picture(t, 20, 20)), nil
	})
	rows, err := ingest.Parse([]byte("#EXTM3U\n#EXTINF:-1 tvg-logo=\"https://other.example/icon.png\",Fixture TV\nhttps://tv2.example/two.ts\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.Import(rows, "fixture"); err != nil {
		t.Fatal(err)
	}
	s.refresh(t.Context())
	if _, err := s.download(t.Context(), "https://art.example/another"); !errors.Is(err, errDeferred) {
		t.Fatal("ignored Retry-After on another URL", err)
	}
	if until, err := s.Store.ProviderBlockedUntil("art.example"); err != nil || until != 0 {
		t.Fatal("a logo blocked catalogue discovery", err, until)
	}
	s.refresh(t.Context())
	s.refresh(t.Context())
	if calls != 2 {
		t.Fatal("expected one request per host and a cached fallback", calls)
	}
	if _, _, err := s.Store.AdminLogo(t.Context(), "primary", "one"); err != nil {
		t.Fatal("missing fallback", err)
	}
}

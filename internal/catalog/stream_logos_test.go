package catalog

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"antennarr/internal/ingest"
)

func checkStreamLogo(t *testing.T, s *Store, channel, want string) {
	t.Helper()
	got, err := s.StreamLogoCandidates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got[channel] != want || len(got) > 1 || (want == "" && len(got) != 0) {
		t.Fatalf("unexpected provider artwork for channel %s", channel)
	}
}

func TestStreamLogoSelectionAndReimport(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.SaveChannel(Channel{Number: "1", Name: "Fixture TV", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := ingest.Parse([]byte(`#EXTM3U
#EXTINF:-1 tvg-logo="https://art.example/one.png",Fixture TV
https://one.example/live/u/p/1.ts
#EXTINF:-1 tvg-logo="https://art.example/two.png",Fixture TV
https://two.example/live/u/p/2.ts
`))
	if err != nil || len(entries) != 2 {
		t.Fatal(err)
	}
	if _, err = s.Import(entries, "fixture"); err != nil {
		t.Fatal(err)
	}
	first, second := entries[0].LogoURL, entries[1].LogoURL
	checkStreamLogo(t, s, id, first)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.DB.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE streams SET state='healthy' WHERE id=2")
	checkStreamLogo(t, s, id, second)
	exec("UPDATE streams SET state='healthy' WHERE id=1")
	checkStreamLogo(t, s, id, first)
	exec("INSERT INTO roster VALUES(?,2,2,1,1,1)", id)
	checkStreamLogo(t, s, id, second)
	exec("UPDATE accounts SET state='manually_blocked' WHERE id=2")
	checkStreamLogo(t, s, id, first)
	exec("UPDATE accounts SET state='healthy' WHERE id=2")
	exec("UPDATE mappings SET enabled=0 WHERE stream_id=2")
	checkStreamLogo(t, s, id, first)
	exec("UPDATE channels SET enabled=0")
	checkStreamLogo(t, s, id, "")
	exec("UPDATE channels SET enabled=1")
	exec("UPDATE output_profiles SET enabled=0")
	checkStreamLogo(t, s, id, "")
	exec("UPDATE output_profiles SET enabled=1")

	entries[0].LogoURL = "https://art.example/changed.png"
	if _, err = s.Import(entries, "fixture"); err != nil {
		t.Fatal(err)
	}
	playlistLogo := entries[0].LogoURL
	checkStreamLogo(t, s, id, playlistLogo)
	if err := s.CacheLogo(t.Context(), id, playlistLogo, false, []byte("cached"), time.Now()); err != nil {
		t.Fatal(err)
	}
	cached := func(want bool) {
		t.Helper()
		images, err := s.ChannelLogos(t.Context(), "primary")
		if _, ok := images[id]; err != nil || ok != want {
			t.Fatalf("automatic image present=%v want=%v err=%v", ok, want, err)
		}
	}
	// The same Xtream stream can appear in a playlist with tvg-logo
	// and in the provider's get_live_streams response without stream_icon.
	entries[0].LogoURL = ""
	if _, err = s.ImportDiscoveredCatalogue(entries[:1]); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, id, playlistLogo)
	if err = s.RefreshStreamLogos(t.Context(), 1, entries[:1]); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, id, playlistLogo)
	cached(true)
	// Another mapped stream can supply the same image. An explicit
	// reimport retires the cached image only after both links are gone.
	exec("UPDATE mappings SET enabled=1 WHERE stream_id=2")
	entries[1].LogoURL = playlistLogo
	if _, err = s.Import(entries[1:], "fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Import(entries[:1], "fixture"); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, id, playlistLogo)
	cached(true)
	entries[1].LogoURL = ""
	if _, err = s.Import(entries[1:], "fixture"); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, id, "")
	cached(false)
	var streams int
	if err = s.DB.QueryRow("SELECT count(*) FROM streams").Scan(&streams); err != nil || streams != 2 {
		t.Fatal("logo changes altered stream identity", streams, err)
	}
}

func TestStreamLogoRefreshOnlyTouchesSavedEntries(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.SaveChannel(Channel{Number: "1", Name: "Fixture TV", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := ingest.Parse([]byte(`#EXTM3U
#EXTINF:-1,Fixture TV
https://one.example/live/u/p/1.ts
#EXTINF:-1,Other
https://one.example/live/u/p/2.ts
`))
	if err != nil || len(entries) != 2 {
		t.Fatal(err)
	}
	if _, err = s.Import(entries[:1], "fixture"); err != nil {
		t.Fatal(err)
	}
	entries[0].LogoURL = "https://art.example/one.png"
	entries[1].LogoURL = "https://art.example/other.png"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = s.RefreshStreamLogos(ctx, 1, entries); !errors.Is(err, context.Canceled) {
		t.Fatal("cancelled refresh:", err)
	}
	checkStreamLogo(t, s, id, "")
	if err = s.RefreshStreamLogos(t.Context(), 1, entries); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, id, entries[0].LogoURL)
	// Reusing a numeric Xtream ID for an unrelated station must never
	// attach the incoming station's artwork to a full, saved roster.
	original := entries[0].LogoURL
	entries[0].Name = "Other"
	entries[0].LogoURL = entries[1].LogoURL
	if err = s.RefreshStreamLogos(t.Context(), 1, entries); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, id, original)
	var streams int
	if err = s.DB.QueryRow("SELECT count(*) FROM streams").Scan(&streams); err != nil || streams != 1 {
		t.Fatal("logo refresh admitted another stream", streams, err)
	}
}

func TestPortalLogoFollowsSubscription(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, err := s.SaveChannel(Channel{Number: "1", Name: "One", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	a := ingest.PortalAccount{PortalURL: "https://provider.example", PlaylistURL: "https://provider.example/list", MAC: "02:00:00:00:00:01"}
	channels := []ingest.PortalChannel{{Key: fingerprint("one"), Name: "One", URL: "https://media.example/one", LogoURL: "https://art.example/one.png"}}
	if _, err = s.SavePortalCatalogue(a, channels); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, id, channels[0].LogoURL)
	if _, err = s.SavePortalCatalogue(a, nil); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, id, "")
	if err := s.CacheLogo(t.Context(), id, channels[0].LogoURL, false, []byte("late"), time.Now()); err != nil {
		t.Fatal(err)
	}
	var cached int
	if err := s.DB.QueryRow("SELECT count(*) FROM channel_logos WHERE channel_id=?", id).Scan(&cached); err != nil || cached != 0 {
		t.Fatal("accepted a late image for an unsubscribed portal channel", err)
	}
	channels[0].LogoURL = "https://art.example/new.png"
	if _, err = s.SavePortalCatalogue(a, channels); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, id, channels[0].LogoURL)
}

func TestStreamLogoSourceChanges(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	id, err := s.SaveChannel(Channel{Number: "1", Name: "News", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := ingest.Parse([]byte(`#EXTM3U
#EXTINF:-1 tvg-id="news.us" tvg-logo="https://art.example/a.png",News
https://one.example/live/u/p/9.ts
#EXTINF:-1 tvg-logo="https://art.example/b.png",News
https://two.example/other.ts
#EXTINF:-1 tvg-logo="https://art.example/b.png",News
https://two.example/another.ts
`))
	if err != nil || len(entries) != 3 {
		t.Fatal(err)
	}
	if _, err := s.Import(entries, "fixture"); err != nil {
		t.Fatal(err)
	}
	first, second := entries[0].LogoURL, entries[1].LogoURL
	options, err := s.StreamLogoOptions(ctx)
	if err != nil || !slices.Equal(options[id], []string{first, second}) {
		t.Fatal("unexpected stream artwork options", err)
	}
	if ok, err := s.ReserveLogoCheck(ctx, second, []LogoTarget{{ID: id}}, 0, 0, func() error { return nil }); err != nil || !ok {
		t.Fatal("secondary stream should be eligible for fallback", err)
	}
	other := entries[0]
	other.TVGID, other.LogoURL = "sports.us", "https://art.example/sport.png"
	if err := s.RefreshStreamLogos(ctx, 1, []ingest.Entry{other}); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, id, first)
	if err := s.CacheLogo(ctx, id, first, false, []byte("news"), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	rev, _, err := s.AdminLogo(ctx, "primary", id)
	if err != nil {
		t.Fatal(err)
	}
	hidden := func() {
		t.Helper()
		if _, _, err := s.AdminLogo(ctx, "primary", id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("admin retained an orphaned image", err)
		}
		if _, err := s.TunerLogo(ctx, "primary", rev); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("tuner retained an orphaned image", err)
		}
	}
	if _, err := s.DB.Exec("UPDATE accounts SET state='manually_blocked' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if err := s.CacheLogo(ctx, id, first, false, []byte("late"), time.Now()); err != nil {
		t.Fatal(err)
	}
	hidden()
	if _, err := s.DB.Exec("UPDATE accounts SET state='healthy' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TunerLogo(ctx, "primary", rev); err != nil {
		t.Fatal("late result displaced the previous image", err)
	}
	// Replace the link, then remove it before the next download. Neither
	// the failed image update nor a different source may keep the old URL live.
	for _, url := range []string{"https://art.example/new.png", ""} {
		entries[0].LogoURL = url
		if _, err := s.Import(entries[:1], "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	hidden()
}

func TestChannelSpecificArtworkBeforeSharedFallback(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, c := range []Channel{{ID: "one", Number: "1", Name: "Example News", Enabled: true}, {ID: "two", Number: "2", Name: "Example Sports", Enabled: true}} {
		if _, err := s.SaveChannel(c); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := ingest.Parse([]byte(`#EXTM3U
#EXTINF:-1 tvg-logo="https://art.example/shared",Example News
https://one.example/live/a/p/1.ts
#EXTINF:-1 tvg-logo="https://art.example/shared",Example Sports
https://one.example/live/a/p/2.ts
#EXTINF:-1 tvg-logo="https://art.example/news",Example News
https://two.example/live/a/p/3.ts
#EXTINF:-1 tvg-logo="https://art.example/news",Example News
https://two.example/live/a/p/4.ts
`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Import(rows, "fixture"); err != nil {
		t.Fatal(err)
	}
	options, err := s.StreamLogoOptions(t.Context())
	if err != nil || !slices.Equal(options["one"], []string{"https://art.example/news", "https://art.example/shared"}) || !slices.Equal(options["two"], []string{"https://art.example/shared"}) {
		t.Fatal(options, err)
	}
	if _, err := s.DB.Exec("UPDATE channels SET enabled=0 WHERE id='two'"); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, "one", "https://art.example/shared")
}

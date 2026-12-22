package catalog

import (
	"context"
	"errors"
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
	channels[0].LogoURL = "https://art.example/new.png"
	if _, err = s.SavePortalCatalogue(a, channels); err != nil {
		t.Fatal(err)
	}
	checkStreamLogo(t, s, id, channels[0].LogoURL)
}

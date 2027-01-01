package guide

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"antennarr/internal/catalog"
)

func TestXMLTVChannelIcons(t *testing.T) {
	const raw = `<tv>
		<channel id="local"><icon src="file:///var/tmp/picture"/><icon src="https://cdn.example/a?x=1&amp;y=2"/><icon src="https://cdn.example/b"/></channel>
		<channel id="unsafe"><icon src="http://127.0.0.1/a"/><icon src="https://u:p@cdn.example/a"/><icon src="images/a"/></channel>
		<channel id="skipped"><icon src="https://cdn.example/c"/></channel>
		<channel id="show"/>
		<programme channel="show" start="19700101001500 +0000" stop="19700101002500 +0000">
			<title>Daily bulletin</title><icon src="https://cdn.example/programme"/>
		</programme></tv>`
	stations, err := parseSelectedSource(strings.NewReader(raw), 1200, nil, func(_ string, st *station) bool {
		return st.id != "skipped"
	})
	if err != nil {
		t.Fatal(err)
	}
	if stations["local"].logo != "https://cdn.example/a?x=1&y=2" {
		t.Fatal("did not select first safe channel icon")
	}
	for _, id := range []string{"skipped", "unsafe", "show"} {
		if stations[id].logo != "" {
			t.Fatalf("retained unsafe, unrelated, or programme artwork for %s", id)
		}
	}
}

func TestGuideLogoMatchesAndPrivacy(t *testing.T) {
	db, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ch := catalog.Channel{ProfileID: "primary", ID: "logo-fixture", Number: "801", Enabled: true, Name: "News"}
	save := func() {
		t.Helper()
		if _, err := db.SaveChannel(ch); err != nil {
			t.Fatal(err)
		}
	}
	save()
	const news = "https://images.example/news?sig=private"
	const sport = "https://images.example/sport?sig=private"
	body := `<tv>
		<channel id="news"><display-name>News</display-name><icon src="` + news + `"/></channel>
		<channel id="sport"><display-name>Sport</display-name><icon src="` + sport + `"/></channel>
		<channel id="blank"><display-name>No logo</display-name></channel>
	</tv>`
	status := http.StatusOK
	s, err := New(db, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "guide.example" {
			t.Fatal("guide service fetched an image")
		}
		return guideResponse(r, status, body), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.SetFeed(ctx, ch.ProfileID, "https://guide.example/listings"); err != nil {
		t.Fatal(err)
	}
	refresh := func() {
		t.Helper()
		if err := s.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		urls, err := s.LogoCandidates(ctx)
		wantCount := 0
		if want != "" {
			wantCount = 1
		}
		if err != nil || urls[ch.ID] != want || len(urls) != wantCount {
			t.Fatalf("wrong XMLTV logo selection, %d candidates, err=%v", len(urls), err)
		}
	}
	refresh()
	check(news)
	for _, path := range []string{"/api/guide?profile_id=primary", "/api/guide/channel?profile_id=primary&id=" + ch.ID, "/api/guide/stations?profile_id=primary&q=News"} {
		w := httptest.NewRecorder()
		s.Admin(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "images.example") || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("guide API failed or exposed provider artwork in %s", path)
		}
	}
	cache := func(raw string) {
		t.Helper()
		if err := db.CacheLogo(ctx, ch.ID, raw, true, []byte("image"), time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	cached := func(want bool) {
		t.Helper()
		_, _, err := db.AdminLogo(ctx, ch.ProfileID, ch.ID)
		if (want && err != nil) || (!want && !errors.Is(err, sql.ErrNoRows)) {
			t.Fatalf("cached guide image wanted=%v, err=%v", want, err)
		}
	}
	cache(news)
	status = http.StatusServiceUnavailable
	if err := s.Refresh(ctx); err == nil {
		t.Fatal("expected temporary feed error")
	}
	check(news)
	cached(true)
	status = http.StatusOK
	s.SetDisabled(true)
	check("")
	s.SetDisabled(false)
	check(news)
	ch.Enabled = false
	save()
	check("")
	ch.Enabled, ch.Number = true, "802"
	save()
	check(news)
	cached(true)
	for _, tc := range []struct{ id, want string }{{"sport", sport}, {"blank", ""}, {"", news}} {
		pin := ""
		if tc.id != "" {
			pin = stationID("guide.example", tc.id)
		}
		if err := s.SetPin(ctx, ch.ProfileID, ch.ID, pin); err != nil {
			t.Fatal(err)
		}
		check("")
		refresh()
		check(tc.want)
	}
	cache(news)
	ch.Name = "Sport"
	save()
	check("")
	cache(news) // Image request started before the edit.
	cached(false)
	refresh()
	check(sport)
	cache(sport)
	cached(true)
	// A successful refresh explicitly removing the matched icon invalidates
	// its cached copy, even without a new station name or guide URL.
	original := body
	body = strings.ReplaceAll(body, `<icon src="`+sport+`"/>`, "")
	refresh()
	check("")
	cached(false)
	body = original
	if err := s.SetFeed(ctx, ch.ProfileID, "https://guide.example/replacement"); err != nil {
		t.Fatal(err)
	}
	check("")
	refresh()
	check(sport)
	cache(sport)
	cached(true)
	p, err := db.Profile(ch.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	p.GuidesDisabled = true
	if _, err := db.SaveProfile(p); err != nil {
		t.Fatal(err)
	}
	check("")
	cached(false)
	cache(sport)
	cached(false)
	p.GuidesDisabled = false
	if _, err := db.SaveProfile(p); err != nil {
		t.Fatal(err)
	}
	cached(false)
}

func TestAmbiguousGuideLogoRequiresPin(t *testing.T) {
	candidates := []Candidate{
		{ID: "a", Source: "guide.example", logo: "https://images.example/a"},
		{ID: "b", Source: "guide.example", logo: "https://images.example/b"},
	}
	if chooseLogo(candidates, &channelInput{}) != nil {
		t.Fatal("accepted ambiguous logo")
	}
	if got := chooseLogo(candidates, &channelInput{pin: "b"}); got == nil || got.URL != candidates[1].logo {
		t.Fatal("ignored pinned logo")
	}
}

func TestGuideEditsInvalidateOnlyCachedGuideImages(t *testing.T) {
	db, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const feed = "https://guide.example/listings"
	ctx := context.Background()
	s, err := New(db, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetFeed(ctx, "primary", feed); err != nil {
		t.Fatal(err)
	}
	for id, number := range map[string]string{"pin": "801", "feed": "802", "stream": "803"} {
		_, err := db.SaveChannel(catalog.Channel{ID: id, Name: id, Number: number, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = db.DB.Exec(`INSERT INTO guide_channels(channel_id,pin) VALUES('pin','original');
		INSERT INTO channel_logos(channel_id,custom,revision,png,source,refresh_after) VALUES
		('pin',0,'a',x'01','guide:original',0),('pin',1,'b',x'02','',0),
		('feed',0,'c',x'03','guide:another',0),('stream',0,'d',x'04','stream:original',0)`)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		var got string
		if err := db.DB.QueryRow(`SELECT group_concat(revision,'' ORDER BY revision) FROM channel_logos`).Scan(&got); err != nil || got != want {
			t.Fatalf("cached revisions %q, want %q, err=%v", got, want, err)
		}
	}
	if err := s.SetFeed(ctx, "primary", feed); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPin(ctx, "primary", "pin", "original"); err != nil {
		t.Fatal(err)
	}
	check("abcd")
	if err := s.SetPin(ctx, "primary", "pin", ""); err != nil {
		t.Fatal(err)
	}
	check("bcd")
	if err := s.SetFeed(ctx, "primary", ""); err != nil {
		t.Fatal(err)
	}
	check("bd")
}

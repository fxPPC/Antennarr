package guide

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
)

func TestGuideCoverageStopsAtFirstGap(t *testing.T) {
	s := snapshot{Schedule: []Programme{
		{Start: 100, Stop: 200, Title: "News", State: "confirmed", Origins: 2},
		{Start: 200, Stop: 300, Title: "Sport", State: "single", Origins: 1},
		{Start: 400, Stop: 500, Title: "Film", State: "pinned", Origins: 1},
	}}
	for _, tc := range []struct {
		at    int64
		state string
		until int64
		next  string
	}{
		{99, "gap", 0, "News"}, {100, "confirmed", 300, "Sport"}, {225, "single", 300, "Film"},
		{300, "gap", 0, "Film"}, {400, "pinned", 500, ""}, {500, "missing", 0, ""},
	} {
		v := s.info("", tc.at)
		if v.State != tc.state || v.Until != tc.until || (v.Next == nil) != (tc.next == "") || (v.Next != nil && v.Next.Title != tc.next) {
			t.Errorf("at %d: %+v, want %s until %d, next %q", tc.at, v, tc.state, tc.until, tc.next)
		}
	}
}

func TestResavingGuideDuringOutagePreservesStationSearch(t *testing.T) {
	db, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.SaveChannel(catalog.Channel{ID: "coverage", Name: "One", Number: "801", Enabled: true, ProfileID: "primary"})
	if err != nil {
		t.Fatal(err)
	}
	status := 200
	s, err := New(db, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{Request: r, StatusCode: status, Body: io.NopCloser(strings.NewReader(`<tv><channel id="other"><display-name>Other station</display-name></channel></tv>`))}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	feed := "https://operator.example/guide.xml"
	if err := s.SetFeed(ctx, "primary", feed); err != nil {
		t.Fatal(err)
	}
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	status = 503
	if err := s.SetFeed(ctx, "primary", feed); err != nil {
		t.Fatal(err)
	}
	if err := s.Refresh(ctx); err == nil {
		t.Fatal("all feeds failed without an error")
	}
	id := stationID("operator.example", "other")
	if err := s.SetPin(ctx, "primary", "coverage", id); err != nil {
		t.Fatalf("cached search result became unusable: %v", err)
	}
	if err := s.SetFeed(ctx, "primary", feed+"?replacement"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.DB.QueryRow("SELECT count(*) FROM guide_stations WHERE profile_id='primary'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("old station index retained after replacement: %d %v", n, err)
	}
}

func TestXMLTVOptionalStopAtHorizon(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	start := now.Add(horizon - time.Minute)
	next := start.Add(30 * time.Minute)
	timestamp := func(d time.Time) string { return d.Format("20060102150405 -0700") }
	// Listings may be supplied out of order. Only the nearest start on this station can bound its last entry.
	xml := fmt.Sprintf(`<tv><programme channel="A" start="%s"><title>Late</title></programme><programme channel="B" start="%s"><title>Other</title></programme><programme channel="A" start="%s"><title>Boundary bulletin</title></programme><programme channel="A" start="%s"><title>Next</title></programme></tv>`, timestamp(next.Add(time.Hour)), timestamp(start.Add(time.Minute)), timestamp(start), timestamp(next))
	got, err := parseXMLTV(strings.NewReader(xml), now.Unix())
	if err != nil {
		t.Fatal(err)
	}
	rows := got["A"].programmes
	if len(rows) != 1 || rows[0].Title != "Boundary bulletin" || rows[0].Stop != next.Unix() {
		t.Fatalf("last in-window listing: %+v", rows)
	}
}

func TestXMLTVDuplicatesCannotCastAFalseVote(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC).Unix()
	start := `<programme channel="A" start="20261120115500 +0000"`
	end := ` stop="20261120123000 +0000">`
	news := start + end + `<title>Local news</title></programme>`
	film := start + end + `<title>Film</title></programme>`
	detailed := start + `><title>Local news</title><sub-title>Midday</sub-title><desc>Regional bulletin</desc></programme>`
	for _, pair := range []string{film + news, news + film, detailed + news, news + detailed} {
		st, err := parseXMLTV(strings.NewReader("<tv>"+pair+"</tv>"), now)
		if err != nil {
			t.Fatal(err)
		}
		rows := st["A"].programmes
		if strings.Contains(pair, "<title>Film") {
			if len(rows) != 0 {
				t.Errorf("conflicting copies nominated %+v", rows)
			}
			old := Programme{Start: now - 300, Stop: now + 1800, Title: "Incumbent"}
			got, _ := resolve([]Candidate{{Source: "a", programmes: rows}}, []Programme{old}, "", now)
			if len(got) != 1 || got[0].Title != "Incumbent" || got[0].State != "cached" {
				t.Errorf("turnover: %+v", got)
			}
		} else if len(rows) != 1 || rows[0].Subtitle != "Midday" || rows[0].Description != "Regional bulletin" || rows[0].Stop != now+1800 {
			t.Errorf("lost compatible details or explicit end: %+v", rows)
		}
	}
}

func TestContinuousCoverageEndsAtFirstGap(t *testing.T) {
	snap := snapshot{Schedule: []Programme{{Start: 10, Stop: 30}, {Start: 28, Stop: 40}, {Start: 40, Stop: 50}, {Start: 51, Stop: 90}}, RefillBusy: true}
	s := snap.info("", 20)
	if s.CoverageSeconds != 30 || s.FirstGap != 50 || !s.BusySource {
		t.Fatal(s)
	}
	s = snap.info("", 50)
	if s.CoverageSeconds != 0 || s.FirstGap != 50 {
		t.Fatal(s)
	}
}

func TestStationRefillBusyStatus(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ch := catalog.Channel{ID: "news", ProfileID: "primary", Name: "News", Number: "1800", Enabled: true}
	if _, err = store.SaveChannel(ch); err != nil {
		t.Fatal(err)
	}
	s, err := New(store, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	s.Budget = budget.New(4, 3)
	row := catalog.GuideRoster{ChannelID: ch.ID, StreamID: 8, Account: 5, Provider: "edge.example", Limit: 1}
	c := &channelInput{ch: ch, short: []catalog.GuideRoster{row}, matched: true}
	run := &refreshRun{now: time.Now().Unix(), in: inputs{channels: map[string]*channelInput{ch.ID: c}}}
	ctx := context.Background()
	req := httptest.NewRequest("GET", "/api/guide/channel?profile_id=primary&id=news", nil)
	check := func(want bool) {
		t.Helper()
		if err := s.publish(ctx, run.in, nil, nil, run.now); err != nil {
			t.Fatal(err)
		}
		out, err := s.get(req)
		if err != nil {
			t.Fatal(err)
		}
		if got := out.(summary); got.BusySource != want {
			t.Fatalf("busy_source = %v, want %v (issues %v)", got.BusySource, want, got.SourceIssues)
		}
	}

	// A busy bulk feed can apply to the whole tuner. Its issue is still available in channel details.
	run.recordAttempt(&job{profiles: map[string]bool{"primary": true}, origin: "bulk.example"}, errGuideBusy)
	check(false)

	// Playback takes the last slot before the station request can be queued.
	release, ok := s.Budget.Reserve(row.Account, row.Provider, row.Limit, true)
	if !ok {
		t.Fatal("could not reserve playback slot")
	}
	s.addShortJobs(run)
	if len(run.in.jobs) != 0 {
		t.Fatal("queued a refill on a busy account")
	}
	check(true)

	release()
	s.addShortJobs(run)
	if len(run.in.jobs) != 1 {
		t.Fatal("free account did not get the refill")
	}
	check(false)

	// The source can become busy again between queueing and dispatch.
	j := run.in.jobs[0]
	run.recordAttempt(j, errGuideBusy)
	check(true)
	run.recordAttempt(j, nil)
	check(false)
}

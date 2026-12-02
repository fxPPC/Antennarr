package guide

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
)

func guideResponse(r *http.Request, status int, body string) *http.Response {
	return &http.Response{Request: r, StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

// A complete four-day fixture should not need any per-stream requests.
func fourDayGuide(start time.Time, id, name, title string) string {
	var xml strings.Builder
	fmt.Fprintf(&xml, `<tv><channel id="%s"><display-name>%s</display-name></channel>`, id, name)
	for range 4 {
		stop := start.Add(24 * time.Hour)
		fmt.Fprintf(&xml, `<programme channel="%s" start="%s" stop="%s"><title>%s</title></programme>`,
			id, start.Format("20060102150405 -0700"), stop.Format("20060102150405 -0700"), title)
		start = stop
	}
	return xml.String() + "</tv>"
}

// Model a 150-channel lineup with no station IDs, one named XMLTV match,
// and multi-day schedules available only through the subscribed stream IDs.
func TestAccountEPGRecoversUnlabelledLineup(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	secret := `{"Endpoint":"https://lineup.example","Username":"fixture","Password":"fixture"}`
	if _, err = store.DB.Exec(`INSERT INTO accounts(id,identity,provider,kind,secret,state,created) VALUES(10,'fixture','lineup.example','xtream',?,'healthy',0)`, secret); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 150; i++ {
		name := fmt.Sprintf("Local channel %03d", i)
		id := fmt.Sprintf("guide-test-%03d", i)
		if _, err := store.SaveChannel(catalog.Channel{ID: id, Name: name, ProfileID: "primary", Number: fmt.Sprint(i + 1000), Enabled: true}); err != nil {
			t.Fatal(err)
		}
		media := fmt.Sprintf(`{"URL":"https://lineup.example/live/fixture/fixture/%d.ts"}`, i)
		if _, err := store.DB.Exec(`INSERT INTO streams(id,account_id,identity,name,tvg_id,secret) VALUES(?,10,?,?,'',?)`, i, id, name, media); err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB.Exec(`INSERT INTO roster VALUES(?,?,10,0,1,1)`, id, i); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	ids := map[string]int{}
	bulk := 0
	srv, _ := New(store, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.URL.Host != "lineup.example" || q.Get("username") != "fixture" || q.Get("password") != "fixture" {
			t.Fatal("wrong account")
		}
		if r.URL.Path == "/xmltv.php" {
			bulk++
			xml := fourDayGuide(now, "named", "Local channel 001", "First shift")
			return guideResponse(r, 200, xml), nil
		}
		id := q.Get("stream_id")
		if r.URL.Path != "/player_api.php" || q.Get("action") != "get_short_epg" || q.Get("limit") != "96" || id == "" || id == "1" {
			t.Fatal("unexpected short-guide request", id)
		}
		ids[id]++
		var rows []map[string]any
		for h := 0; h < 96; h++ {
			start := now.Add(time.Duration(h) * time.Hour)
			rows = append(rows, map[string]any{"start_timestamp": fmt.Sprint(start.Unix()), "stop_timestamp": start.Add(time.Hour).Unix(), "title": base64.StdEncoding.EncodeToString([]byte("Bulletin " + id)), "description": "Provider listing"})
		}
		raw, _ := json.Marshal(map[string]any{"epg_listings": rows})
		return guideResponse(r, 200, string(raw)), nil
	})})
	for pass := 0; pass < 4; pass++ {
		n := len(ids)
		if err := srv.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		if len(ids)-n > maxShortRequests {
			t.Fatal("request budget exceeded")
		}
	}
	schedules, err := srv.Programmes(ctx, "primary")
	if err != nil || len(schedules) != 150 || len(ids) != 149 || bulk != 4 {
		t.Fatalf("channels=%d fetched=%d bulk=%d err=%v", len(schedules), len(ids), bulk, err)
	}
	for id, rows := range schedules {
		current, next := nowNext(rows, time.Now().Unix())
		tomorrow, _ := nowNext(rows, time.Now().Add(24*time.Hour).Unix())
		if current == nil || next == nil || tomorrow == nil {
			t.Fatalf("short horizon on %s", id)
		}
		if id != "guide-test-001" && ((current.State != "single" && current.State != "cached") || !strings.HasPrefix(current.Title, "Bulletin ")) {
			t.Fatal(id, current)
		}
	}
	for id, n := range ids {
		if n != 1 {
			t.Fatalf("stream %s fetched %d times during one fill", id, n)
		}
	}
	// The search index must also work immediately on upgrading an existing
	// database, without another successful external feed refresh.
	resp := httptest.NewRecorder()
	srv.Admin(resp, httptest.NewRequest("GET", "/api/guide/stations?profile_id=primary&q=stream:149", nil))
	var result struct{ Candidates []Candidate }
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil || len(result.Candidates) != 1 || result.Candidates[0].Station != "stream:149" {
		t.Fatal(resp.Body.String())
	}
	if err := srv.SetPin(ctx, "primary", "guide-test-148", result.Candidates[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := srv.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	schedules, err = srv.Programmes(ctx, "primary")
	if err != nil || len(schedules["guide-test-148"]) == 0 || schedules["guide-test-148"][0].Title != "Bulletin 149" {
		t.Fatal("known account station pin did not resolve", err)
	}
}

func TestInterruptedRefreshResumesUnfinishedFeed(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	alt, err := store.AddProfilePreset("uk-london")
	if err != nil {
		t.Fatal(err)
	}
	alt.Enabled = true
	if _, err = store.SaveProfile(alt); err != nil {
		t.Fatal(err)
	}
	first, second := "primary", alt.ID
	if first > second {
		first, second = second, first
	}
	ch, err := store.SaveChannel(catalog.Channel{ID: "first-feed", ProfileID: first, Number: "1780", Name: "Fixture station", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	body := fmt.Sprintf(`<tv><channel id="f"><display-name>Fixture station</display-name></channel><programme channel="f" start="%s" stop="%s"><title>Running</title></programme></tv>`, now.Add(-time.Minute).Format("20060102150405 -0700"), now.Add(time.Hour).Format("20060102150405 -0700"))
	var calls, wait atomic.Int32
	started := make(chan struct{})
	s, _ := New(store, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "first.example" {
			calls.Add(1)
		} else if wait.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return guideResponse(r, 200, body), nil
	})})
	ctx := context.Background()
	if err := s.SetFeed(ctx, first, "https://first.example/guide"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFeed(ctx, second, "https://second.example/guide"); err != nil {
		t.Fatal(err)
	}
	<-s.wake
	done := make(chan error, 1)
	go func() { done <- s.Refresh(ctx) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("second feed did not start")
	}
	s.Preempt()
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
	rows, err := s.Programmes(ctx, first)
	if err != nil || len(rows[ch]) != 1 {
		t.Fatal("completed listing missing", err)
	}
	select {
	case <-s.wake:
	default:
		t.Fatal("interrupted refresh did not queue another attempt")
	}
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || wait.Load() != 2 {
		t.Fatal("completed feed downloaded twice", calls.Load(), wait.Load())
	}
}

func TestMissingGuideRecordsSafeFailureAndTimestamps(t *testing.T) {
	db, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ch, err := db.SaveChannel(catalog.Channel{ID: "no-guide", Name: "Fixture", ProfileID: "primary", Number: "1781", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := New(db, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) { return guideResponse(r, 503, "unavailable"), nil })})
	ctx := context.Background()
	if err = s.SetFeed(ctx, "primary", "https://guide.example/guide?secret=private"); err != nil {
		t.Fatal(err)
	}
	if err = s.Refresh(ctx); err == nil {
		t.Fatal("total upstream failure reported success")
	}
	w := httptest.NewRecorder()
	s.Admin(w, httptest.NewRequest("GET", "/api/guide/channel?profile_id=primary&id="+ch, nil))
	var got summary
	if err = json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Checked == 0 || got.LastSuccess != 0 || !strings.Contains(got.Reason, "503") || strings.Contains(w.Body.String(), "secret") {
		t.Fatal(w.Body.String())
	}
}

func TestAlternatePackageAndExtendedAccountListings(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	for i, name := range []string{"Package service", "Stream service"} {
		id := fmt.Sprintf("test-%d", i)
		if _, err := store.SaveChannel(catalog.Channel{ID: id, Name: name, ProfileID: "primary", Number: fmt.Sprint(1300 + i), Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 2; i++ {
		secret := fmt.Sprintf(`{"Endpoint":"https://package.example","Username":"fixture%d","Password":"fixture"}`, i)
		if _, err := store.DB.Exec(`INSERT INTO accounts(id,identity,provider,kind,secret,state,created) VALUES(?,?,'package.example','xtream',?,'healthy',0)`, i, fmt.Sprint(i), secret); err != nil {
			t.Fatal(err)
		}
		for ch, name := range []string{"Package service", "Stream service"} {
			n := 10*i + ch
			raw := fmt.Sprintf(`{"URL":"https://package.example/live/fixture%d/fixture/%d.ts"}`, i, n)
			if _, err := store.DB.Exec(`INSERT INTO streams(id,account_id,identity,name,tvg_id,secret) VALUES(?,?,?,?,'',?)`, n, i, fmt.Sprint(n), name, raw); err != nil {
				t.Fatal(err)
			}
			if _, err := store.DB.Exec(`INSERT INTO roster VALUES(?,?,?,0,1,1)`, fmt.Sprintf("test-%d", ch), n, i); err != nil {
				t.Fatal(err)
			}
		}
	}
	now := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	calls := map[string]int{}
	s, _ := New(store, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		user := q.Get("username")
		if r.URL.Path == "/xmltv.php" {
			calls[user]++
			if user == "fixture1" {
				response := guideResponse(r, 200, "oversized feed")
				response.ContentLength = maxAccountGuideBytes + 1
				return response, nil
			}
			xml := fourDayGuide(now, "a", "Package service", "Package schedule")
			return guideResponse(r, 200, xml), nil
		}
		action := q.Get("action")
		calls[action]++
		if user != "fixture1" || q.Get("stream_id") != "11" {
			t.Fatal("stream outside expected account")
		}
		if action == "get_short_epg" {
			return guideResponse(r, 200, `{"epg_listings":[]}`), nil
		}
		if action != "get_simple_data_table" {
			t.Fatal("unexpected player action")
		}
		rbody := fmt.Sprintf(`{"epg_listings":[{"start_timestamp":%d,"stop_timestamp":"%d","title":"Extended programme"},{"start_timestamp":%d,"stop_timestamp":%d,"title":"WW91ciBzdWJzY3JpcHRpb24gZXhwaXJlZC4gUGxlYXNlIHJlbmV3IQ=="}]}`, now.Unix(), now.Add(28*time.Hour).Unix(), now.Add(28*time.Hour).Unix(), now.Add(29*time.Hour).Unix())
		return guideResponse(r, 200, rbody), nil
	})})
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	out, err := s.Programmes(ctx, "primary")
	if err != nil || len(out["test-0"]) != 4 || len(out["test-1"]) != 1 {
		t.Fatal(out, err)
	}
	if out["test-0"][0].Title != "Package schedule" || out["test-1"][0].Title != "Extended programme" || out["test-1"][0].Origins != 1 {
		t.Fatal(out)
	}
	w := httptest.NewRecorder()
	s.Admin(w, httptest.NewRequest("GET", "/api/guide/channel?profile_id=primary&id=test-1", nil))
	if !strings.Contains(w.Body.String(), "256 MiB") {
		t.Fatal("lost XMLTV size diagnostic after fallback", w.Body.String())
	}
	// The first account exceeds the limit for both its requested and default windows.
	for key, want := range map[string]int{"fixture1": 2, "fixture2": 1, "get_short_epg": 1, "get_simple_data_table": 1} {
		if calls[key] != want {
			t.Fatal(calls)
		}
	}
}

func TestCrossRosterMatchNeedsUniqueStationAndMarket(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for i, name := range []string{"Subscription channel", "Horizon News", "Valley News", "Central News", "Unmarked News"} {
		_, err := store.SaveChannel(catalog.Channel{ID: fmt.Sprintf("regional-%d", i), Region: "US", Name: name, ProfileID: "primary", Number: fmt.Sprint(1800 + i), Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.DB.Exec(`INSERT INTO accounts(id,identity,provider,kind,secret,state,created) VALUES(5,'fixture','subscription.example','direct','{}','healthy',0);
    INSERT INTO streams(id,account_id,identity,name,tvg_id,secret) VALUES(5,5,'fixture','Subscription channel','sub','{"GuideURL":"https://guide.example/export"}');
    INSERT INTO roster VALUES('regional-0',5,5,0,1,1)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	var xml strings.Builder
	xml.WriteString("<tv>")
	for _, row := range [][]string{{"horizon.us", "Horizon News"}, {"valley.ca", "Valley News"}, {"central1.us", "Central News"}, {"central2.us", "Central News"}, {"opaque", "Unmarked News"}} {
		fmt.Fprintf(&xml, `<channel id="%s"><display-name>%s</display-name></channel><programme channel="%s" start="%s" stop="%s"><title>Reported bulletin</title></programme>`, row[0], row[1], row[0], now.Add(-time.Minute).Format("20060102150405 -0700"), now.Add(time.Hour).Format("20060102150405 -0700"))
	}
	xml.WriteString("</tv>")
	s, _ := New(store, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) { return guideResponse(r, 200, xml.String()), nil })})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	out, err := s.Programmes(context.Background(), "primary")
	if err != nil || len(out) != 1 || len(out["regional-1"]) != 1 {
		t.Fatalf("wrong market, ambiguous or missing match: %+v %v", out, err)
	}
}

func TestSharedProviderRotatesAlternatePackages(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, err = store.SaveChannel(catalog.Channel{ID: "rota", Name: "Fixture station", Number: "1212", ProfileID: "primary", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		secret := fmt.Sprintf(`{"Endpoint":"https://rota.example","Username":"fixture%d","Password":"test"}`, i)
		if _, err := store.DB.Exec(`INSERT INTO accounts(id,identity,provider,kind,secret,state,created) VALUES(?,?,'rota.example','xtream',?,'healthy',0)`, i, fmt.Sprint(i), secret); err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB.Exec(`INSERT INTO streams(id,account_id,identity,name,tvg_id,secret) VALUES(?,?,?,'Fixture station','fixture','{}')`, i, i, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB.Exec(`INSERT INTO roster VALUES('rota',?,?,0,1,1)`, i, i); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	calls := 0
	s, _ := New(store, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		key := r.URL.Query().Get("username")
		if key != "fixture4" {
			return guideResponse(r, 200, "<tv/>"), nil
		}
		body := fmt.Sprintf(`<tv><channel id="fixture"/><programme start="%s" stop="%s" channel="fixture"><title>Only available in fourth package</title></programme></tv>`, now.Add(-time.Minute).Format("20060102150405 -0700"), now.Add(8*time.Hour).Format("20060102150405 -0700"))
		return guideResponse(r, 200, body), nil
	})})
	for pass := 0; pass < 2; pass++ {
		n := calls
		if err := s.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		if calls-n > 3 {
			t.Fatal("exceeded two alternate packages per host")
		}
	}
	out, err := s.Programmes(context.Background(), "primary")
	if err != nil || len(out["rota"]) != 1 {
		t.Fatal("fourth package was starved", err)
	}
}

func TestBusySubscriptionUsesOtherEligibleRosterAccount(t *testing.T) {
	c := &channelInput{ch: catalog.Channel{ID: "c", ProfileID: "primary"}, short: []catalog.GuideRoster{
		{StreamNumber: "40", ChannelID: "c", Account: 1, StreamID: 40, Limit: 1}, {StreamNumber: "50", ChannelID: "c", Account: 2, StreamID: 50, Limit: 1}}}
	run := &refreshRun{now: time.Now().Unix(), in: inputs{channels: map[string]*channelInput{"c": c}}}
	s := &Service{Budget: budget.New(4, 2)}
	release, ok := s.Budget.Reserve(1, "first.example", 1, true)
	if !ok {
		t.Fatal("could not occupy test account")
	}
	defer release()
	s.addShortJobs(run)
	if len(run.in.jobs) != 1 || run.in.jobs[0].account != 2 {
		t.Fatal("free account skipped behind occupied subscription", run.in.jobs)
	}
}

func TestMappedGuideRequiresCurrentVerifiedStreamAndAccount(t *testing.T) {
	db, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i, id := range []string{"subscribed", "no-roster"} {
		if _, err := db.SaveChannel(catalog.Channel{ID: id, Name: id, ProfileID: "primary", Number: fmt.Sprint(1300 + i), Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 7; i++ {
		secret := fmt.Sprintf(`{"Endpoint":"https://mapped.example","Username":"user%d","Password":"fixture"}`, i)
		if _, err := db.DB.Exec(`INSERT INTO accounts(id,identity,provider,kind,secret,state,created,catalogue_checked,last_check) VALUES(?,?,'mapped.example','xtream',?,'healthy',0,unixepoch(),unixepoch())`, i, fmt.Sprint(i), secret); err != nil {
			t.Fatal(err)
		}
		for k := 0; k < 2; k++ {
			number := i*10 + k
			url := fmt.Sprintf(`{"URL":"https://mapped.example/live/user%d/fixture/%d.ts"}`, i, number)
			if _, err := db.DB.Exec(`INSERT INTO streams(id,account_id,identity,name,tvg_id,secret,state,last_success) VALUES(?,?,?,'no-roster','',?,'healthy',unixepoch()-?)`, number, i, fmt.Sprint(number), url, i); err != nil {
				t.Fatal(err)
			}
			if k == 0 && i != 7 {
				if _, err := db.DB.Exec(`INSERT INTO roster VALUES('subscribed',?,?,0,1,1)`, number, i); err != nil {
					t.Fatal(err)
				}
			}
			if k == 1 {
				if _, err := db.DB.Exec(`INSERT INTO mappings VALUES('no-roster',?,1,'manual')`, number); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if _, err := db.DB.Exec(`UPDATE accounts SET last_check=0 WHERE id=4; UPDATE streams SET last_success=0 WHERE id=51; UPDATE accounts SET expires=1 WHERE id=6`); err != nil {
		t.Fatal(err)
	}
	rows, err := db.GuideRosters(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var mapped []catalog.GuideRoster
	for _, r := range rows {
		if r.MappedOnly {
			mapped = append(mapped, r)
			if r.Account > 3 {
				t.Fatal("out-of-scope account", r.Account)
			}
		}
	}
	if len(mapped) != 3 {
		t.Fatal("expected three recent mapped alternatives", len(mapped))
	}
	selected := mapped[0]
	now := time.Now().Unix()
	srv, _ := New(db, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/xmltv.php" {
			return guideResponse(r, 200, "<tv/>"), nil
		}
		q := r.URL.Query()
		if q.Get("stream_id") == selected.StreamNumber {
			raw := fmt.Sprintf(`{"epg_listings":[{"start_timestamp":%d,"stop_timestamp":%d,"title":"Recovered from current mapping"}]}`, now-60, now+27*3600)
			return guideResponse(r, 200, raw), nil
		}
		return guideResponse(r, 200, `{"epg_listings":[]}`), nil
	})})
	if err := srv.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	shows, err := srv.Programmes(context.Background(), "primary")
	if err != nil || len(shows["no-roster"]) != 1 || shows["no-roster"][0].Title != "Recovered from current mapping" {
		t.Fatal("verified off-roster subscription did not contribute", err, shows)
	}
	if _, err := db.GuideSubscription(context.Background(), selected); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec(`UPDATE mappings SET enabled=0 WHERE stream_id=?`, selected.StreamID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GuideSubscription(context.Background(), selected); err == nil {
		t.Fatal("ignored withdrawn mapping")
	}
}

func TestFullProviderLeavesStationRequestsForOtherTuners(t *testing.T) {
	s := &Service{Budget: budget.New(3, 1)}
	release, ok := s.Budget.Reserve(99, "busy.example", 1, true)
	if !ok {
		t.Fatal("could not reserve the provider for playback")
	}
	defer release()
	in := inputs{channels: make(map[string]*channelInput)}
	add := func(id, profile, host string, account int64) {
		in.channels[id] = &channelInput{
			ch:    catalog.Channel{ID: id, ProfileID: profile},
			short: []catalog.GuideRoster{{ChannelID: id, Provider: host, Account: account, Limit: 1, StreamNumber: "1"}},
		}
	}
	// Equally due stations from the first city sort before the second city.
	// Its guide account is idle, but another account occupies its provider.
	for i := 0; i < maxShortRequests+1; i++ {
		add(fmt.Sprintf("primary-%03d", i), "primary", "busy.example", 1)
	}
	add("tuner-2-001", "tuner-2", "free.example", 2)
	plan := func() *refreshRun {
		r := &refreshRun{now: time.Now().Unix(), in: in}
		s.addShortJobs(r)
		return r
	}
	for range 2 {
		r := plan()
		if !r.deferred || len(r.in.jobs) != 1 || r.in.jobs[0].account != 2 {
			t.Fatalf("free city lost its station request: %d jobs, deferred=%t", len(r.in.jobs), r.deferred)
		}
	}
	release()
	r := plan()
	if r.deferred || !r.backlog || len(r.in.jobs) != maxShortRequests || r.in.jobs[0].account != 1 {
		t.Fatalf("released provider did not resume under the cap: %d jobs, deferred=%t, backlog=%t", len(r.in.jobs), r.deferred, r.backlog)
	}
}

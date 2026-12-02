package guide

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"antennarr/internal/catalog"
)

// The bulk feed can cover two broadcast days and the short API a little
// more. Only the same subscription's full station table covers day three.
func TestAccountGuideRefillsRollingDay(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.SaveChannel(catalog.Channel{ID: "rolling", Name: "Fixture", Number: "1800", ProfileID: "primary", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`INSERT INTO accounts(id,identity,provider,kind,secret,state,created)
	    VALUES(9,'fixture','edge.example','xtream','{"Endpoint":"https://edge.example","Username":"test","Password":"fixture"}','healthy',0);
	    INSERT INTO streams(id,account_id,identity,name,tvg_id,secret)
	    VALUES(12,9,'fixture','Fixture','station','{"URL":"https://edge.example/live/test/fixture/12.ts"}');
	    INSERT INTO roster VALUES('rolling',12,9,0,1,1)`); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Truncate(time.Hour)
	var bulk strings.Builder
	bulk.WriteString(`<tv><channel id="station"/>`)
	var listings []map[string]any
	for h := 0; h < 100; h++ {
		start := base.Add(time.Duration(h) * time.Hour)
		stop := start.Add(time.Hour)
		title := fmt.Sprintf("Programme %d", h)
		if h < 47 {
			fmt.Fprintf(&bulk, `<programme channel="station" start="%s" stop="%s"><title>%s</title></programme>`,
				start.Format("20060102150405 -0700"), stop.Format("20060102150405 -0700"), title)
		}
		listings = append(listings, map[string]any{"start_timestamp": start.Unix(), "stop_timestamp": stop.Unix(), "title": title})
	}
	bulk.WriteString("</tv>")
	calls := map[string]int{}
	service, err := New(store, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/xmltv.php" {
			return guideResponse(r, 200, bulk.String()), nil
		}
		action := r.URL.Query().Get("action")
		rows := listings
		switch action {
		case "get_short_epg":
			rows = listings[:60]
		case "get_simple_data_table":
		default:
			t.Fatalf("unexpected station action %q", action)
		}
		calls[action]++
		data, err := json.Marshal(map[string]any{"epg_listings": rows})
		if err != nil {
			t.Fatal(err)
		}
		return guideResponse(r, 200, string(data)), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := service.Refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	schedule, err := service.Programmes(context.Background(), "primary")
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []int{24, 47, 48, 60, 72, 84, 99} {
		on, _ := nowNext(schedule["rolling"], base.Add(time.Duration(h)*time.Hour).Unix())
		if on == nil || on.Title != fmt.Sprintf("Programme %d", h) {
			t.Errorf("hour %d: %+v", h, on)
		}
	}
	if calls["get_short_epg"] != 1 || calls["get_simple_data_table"] != 1 {
		t.Errorf("expected a single short and extended request across both passes, got %v", calls)
	}
}

func TestStationRefillBudgetAndPriority(t *testing.T) {
	now := time.Now().Unix()
	run := &refreshRun{now: now, in: inputs{channels: map[string]*channelInput{}}}
	add := func(id string, depth, checked int64) {
		c := &channelInput{ch: catalog.Channel{ID: id, ProfileID: "primary"}, short: []catalog.GuideRoster{{ChannelID: id, Account: 9, StreamNumber: "12", Limit: 1}}}
		if depth > 0 {
			c.old.Schedule = []Programme{{Start: now, Stop: now + depth}}
		}
		c.old.ShortChecked = checked
		run.in.channels[id] = c
	}
	for i := range maxShortRequests + 3 {
		add(fmt.Sprintf("buffer-%03d", i), 26*3600, 0)
	}
	add("missing", 0, now-30*60)
	add("day-boundary", 24*3600, now-30*60)
	add("already-deep", refillDepth, 0)
	add("recently-checked-buffer", 26*3600, now-30*60)
	(&Service{}).addShortJobs(run)
	if !run.backlog || len(run.in.jobs) != maxShortRequests || run.stationRequests != maxShortRequests {
		t.Fatalf("backlog=%v jobs=%d requests=%d", run.backlog, len(run.in.jobs), run.stationRequests)
	}
	if !run.in.jobs[0].targets["missing"] || !run.in.jobs[1].targets["day-boundary"] {
		t.Fatal("headroom work displaced a missing or expiring schedule")
	}
	for _, j := range run.in.jobs {
		if j.targets["already-deep"] || j.targets["recently-checked-buffer"] {
			t.Fatal("unnecessary station request")
		}
	}
}

func TestStationSearchBeyondTwoDayBulk(t *testing.T) {
	now := int64(1700000000)
	run := &refreshRun{now: now, in: inputs{channels: map[string]*channelInput{}}}
	for name, hours := range map[string]int64{"short": 26, "two-days": 48, "three-days": 72, "complete": 84, "recent": 48, "pending": 48} {
		c := &channelInput{ch: catalog.Channel{ID: name, ProfileID: "primary"}, short: []catalog.GuideRoster{{ChannelID: name, Account: 1, StreamID: 1, StreamNumber: "1", Limit: 1}}}
		c.old.Schedule = []Programme{{Start: now, Stop: now + hours*3600}}
		if name == "short" || name == "recent" || name == "pending" {
			c.old.ShortChecked = now - 3*3600
		}
		if name == "pending" {
			c.old.ExtendedPending, c.old.LastStream = true, 1
		}
		run.in.channels[name] = c
	}
	(&Service{}).addShortJobs(run)
	var got []string
	for _, j := range run.in.jobs {
		got = append(got, j.short.ChannelID)
	}
	if want := []string{"short", "two-days", "three-days", "pending"}; !slices.Equal(got, want) {
		t.Fatalf("station order %v, want %v", got, want)
	}
	if !run.in.jobs[3].extended {
		t.Fatal("lost the pending full request")
	}
}

package admin

import (
	"antennarr/internal/activity"
	"antennarr/internal/catalog"
	"antennarr/internal/ingest"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestActivityReportsRealQueueTotals(t *testing.T) {
	s, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.SaveChannel(catalog.Channel{Number: "1", Name: "CNN", Region: "US", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	entry, _ := ingest.FromURL("https://fixture.example/live/user/pass/1.ts", "CNN", "")
	if _, err = s.Import([]ingest.Entry{entry}, "fixture"); err != nil {
		t.Fatal(err)
	}
	if err = s.EnableRosters(catalog.RosterPolicy{Target: 2, Preference: "stability", Race: 5}); err != nil {
		t.Fatal(err)
	}
	a := API{Store: s, Activity: &activity.Tracker{}}
	check := func(accounts, streams, discovery int) {
		t.Helper()
		w := httptest.NewRecorder()
		a.rosterSummary(w, httptest.NewRequest("GET", "/api/roster?queue=1", nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var got catalog.RosterSummary
		if err = json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		r := got
		if r.QueuedAccounts != accounts || r.QueuedStreams != streams || r.AwaitingDiscovery != discovery {
			t.Fatalf("queue accounts/streams/discovery = %d/%d/%d; want %d/%d/%d", r.QueuedAccounts, r.QueuedStreams, r.AwaitingDiscovery, accounts, streams, discovery)
		}
	}
	check(1, 1, 1)
	s.DB.Exec("UPDATE accounts SET state='retired'")
	s.DB.Exec("UPDATE streams SET state='retired'")
	check(0, 0, 0)
}

func TestTimelineFiltersAndLinksFailoverAccounts(t *testing.T) {
	s, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	channel, err := s.SaveChannel(catalog.Channel{Number: "10", Name: "Fixture News", Region: "US", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	s.PlaybackEvent("failover", channel, 0, 12, 11, "promoted live ghost")
	s.PlaybackEvent("account_capacity_strike", "", 0, 14, 0, "Account was full")
	if _, err := s.CreateImportJob("autofeed", "running", "", "synthetic"); err != nil {
		t.Fatal(err)
	}
	a := API{Store: s}
	read := func(query string) []timelineEvent {
		t.Helper()
		w := httptest.NewRecorder()
		a.timeline(w, httptest.NewRequest("GET", "/api/timeline?"+query, nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var page struct {
			Items []timelineEvent
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page.Items
	}
	got := read("type=playback&q=fixture&profile=primary")
	if len(got) != 1 || got[0].AccountID != 12 || got[0].PreviousAccount != 11 || got[0].ChannelID != channel {
		t.Fatalf("failover: %+v", got)
	}
	got = read("type=capacity&profile=shared")
	if len(got) != 1 || got[0].AccountID != 14 {
		t.Fatalf("shared capacity: %+v", got)
	}
	got = read("type=imports&q=autofeed")
	if len(got) != 1 || got[0].Kind != "import_running" {
		t.Fatalf("import: %+v", got)
	}
}

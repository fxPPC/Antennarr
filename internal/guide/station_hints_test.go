package guide

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"antennarr/internal/catalog"
)

func TestVerifiedStationHintsReuseOneSubscriptionGuide(t *testing.T) {
	db, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.DB.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	for i, c := range []string{"Anchor", "Local Choice", "Local Number", "Foreign Number", "Stale Choice"} {
		_, err := db.SaveChannel(catalog.Channel{ID: fmt.Sprint(i), Name: c, ProfileID: "primary", Region: "US", Number: fmt.Sprint(1500 + i), Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
	}
	for i, host := range []string{"feed.example", "feed.example", "meta-a.example", "meta-b.example", "expired.example"} {
		secret := fmt.Sprintf(`{"Endpoint":"https://%s","Username":"user%d","Password":"fixture"}`, host, i+1)
		exec(`INSERT INTO accounts(id,identity,provider,kind,secret,state,created,catalogue_checked,last_check) VALUES(?,?,?,'xtream',?,'healthy',0,unixepoch(),unixepoch())`, i+1, fmt.Sprint(i+1), host, secret)
	}
	exec(`UPDATE accounts SET expires=1 WHERE id=5`)
	exec(`INSERT INTO streams(id,account_id,identity,name,tvg_id,secret,state,last_success) VALUES(1,1,'anchor','Anchor','Anchor.us','{}','healthy',unixepoch())`)
	exec(`INSERT INTO roster VALUES('0',1,1,0,1,1)`)
	type hint struct {
		channel, account int
		name, id         string
	}
	for i, h := range []hint{{1, 3, "Local Choice", "LocalChoice.us"}, {1, 4, "Local Choice", "LocalChoice.us"}, {2, 2, "Local Number", "103"}, {3, 3, "Foreign Number", "102"}, {3, 4, "Foreign Number", "102"}, {4, 3, "Stale Choice", "StaleChoice.us"}, {4, 5, "Stale Choice", "StaleChoice.us"}} {
		exec(`INSERT INTO streams(id,account_id,identity,name,tvg_id,secret,state,last_success) VALUES(?,?,?,?,?,'{}','healthy',unixepoch())`, i+2, h.account, fmt.Sprint(i+2), h.name, h.id)
		exec(`INSERT INTO mappings VALUES(?,?,1,'manual')`, fmt.Sprint(h.channel), i+2)
	}
	now := time.Now().UTC()
	xml := "<tv>"
	for _, h := range []hint{{0, 0, "Anchor", "Anchor.us"}, {1, 0, "Local Choice", "LocalChoice.us"}, {2, 0, "Local Number", "103"}, {3, 0, "Foreign Number", "102"}, {4, 0, "Stale Choice", "StaleChoice.us"}} {
		xml += fmt.Sprintf(`<channel id="%s"><display-name>US | %s HD</display-name></channel><programme channel="%s" start="%s" stop="%s"><title>%s schedule</title></programme>`, h.id, h.name, h.id, now.Add(-time.Hour).Format("20060102150405 -0700"), now.Add(25*time.Hour).Format("20060102150405 -0700"), h.name)
	}
	calls := 0
	s, _ := New(db, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "feed.example" || r.URL.Path != "/xmltv.php" || r.URL.Query().Get("username") != "user1" {
			t.Fatal("contacted a metadata-only subscription")
		}
		return guideResponse(r, 200, xml+"</tv>"), nil
	})})
	if err := s.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	shows, err := s.Programmes(ctx, "primary")
	if err != nil || calls != 1 || len(shows["0"]) != 1 || len(shows["1"]) != 1 || len(shows["2"]) != 1 || len(shows["3"]) != 0 || len(shows["4"]) != 0 {
		t.Fatalf("published schedules=%v requests=%d err=%v", shows, calls, err)
	}
	// Losing a second independent witness withdraws the portable ID. Prior
	// subscribed listings may continue until their advertised stop times.
	for _, q := range []string{
		"UPDATE accounts SET state='manually_blocked' WHERE id=4",
		"UPDATE accounts SET state='healthy' WHERE id=4; UPDATE streams SET last_success=1 WHERE account_id=4",
		"UPDATE streams SET last_success=unixepoch() WHERE account_id=4; UPDATE mappings SET enabled=0 WHERE stream_id=3",
	} {
		exec(q)
		in, err := s.inputs(ctx)
		if err != nil || len(in.stationTargets("feed.example", "primary", "localchoice.us", nil)) != 0 {
			t.Fatalf("retained withdrawn identity: %v", err)
		}
	}
}

func TestGuideHintRequiresAUniqueStationAndCorrectMarket(t *testing.T) {
	ch := catalog.Channel{ID: "target", Name: "Local Choice", Region: "US", ProfileID: "primary"}
	in := inputs{channels: map[string]*channelInput{"target": {ch: ch}, "other": {ch: catalog.Channel{ID: "other", Name: "Other", Region: "US", ProfileID: "primary"}}}, knownIDs: map[string]map[string][]string{}}
	in.addStationHints([]catalog.GuideStationHint{
		{ChannelID: "target", Provider: "first.example", Station: "101", Name: "Local Choice"},
		{ChannelID: "other", Provider: "first.example", Station: "101", Name: "Other"},
		{ChannelID: "target", Provider: "first.example", Station: "LocalChoice.uk", Name: "Local Choice"},
		{ChannelID: "target", Provider: "second.example", Station: "LocalChoice.uk", Name: "Local Choice"},
	})
	if n := len(in.stationTargets("first.example", "primary", "101", nil)); n != 2 {
		t.Fatalf("ambiguous mapping became unique: %d", n)
	}
	if n := len(in.stationTargets("third.example", "primary", "101", nil)); n != 0 {
		t.Fatal("opaque provider ID escaped its host")
	}
	if n := len(in.stationTargets("first.example", "primary", "localchoice.uk", nil)); n != 0 {
		t.Fatal("wrong market admitted")
	}
	local := catalog.Channel{ID: "abc", Name: "ABC", Station: "WABC", Region: "US"}
	if catalog.PortableGuideID(local, "ABC.us") || catalog.PortableGuideID(local, "KABC.us") || catalog.PortableGuideID(ch, "109.us") {
		t.Fatal("non-identifying provider ID treated as portable")
	}
}

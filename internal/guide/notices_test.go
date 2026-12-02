package guide

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"antennarr/internal/catalog"
)

func TestPreviouslyConfirmedRenewalNoticeCannotReachClients(t *testing.T) {
	db, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ch, err := db.SaveChannel(catalog.Channel{ID: "notice", ProfileID: "primary", Number: "1301", Name: "Movie station", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	poison := Programme{Start: now - 60, Stop: now + 3600, Title: "Your subscription expired. Please renew!", State: "confirmed", Origins: 3}
	film := Programme{Start: poison.Stop, Stop: poison.Stop + 3600, Title: "Subscription Expired", Subtitle: "Renewal", Description: "A genuine film about a customer", Episode: "2.4.", EpisodeSystem: "xmltv_ns"}
	old := snapshot{Schedule: []Programme{poison, film}, Checked: now, LastSuccess: now, Candidates: []Candidate{{ID: "candidate", Now: &poison, Next: &film}}}
	raw, _ := json.Marshal(old)
	if _, err = db.DB.Exec("INSERT INTO guide_channels(channel_id,pin,snapshot) VALUES(?,'',?)", ch, string(raw)); err != nil {
		t.Fatal(err)
	}
	s, _ := New(db, http.DefaultClient)
	out, err := s.Programmes(context.Background(), "primary")
	if err != nil || len(out[ch]) != 1 || out[ch][0] != film {
		t.Fatal(out, err)
	}
	w := httptest.NewRecorder()
	s.Admin(w, httptest.NewRequest("GET", "/api/guide/channel?profile_id=primary&id=notice", nil))
	if strings.Contains(w.Body.String(), "Please renew") || !strings.Contains(w.Body.String(), "A genuine film") {
		t.Fatal(w.Body.String())
	}
	legacy := snapshot{Schedule: []Programme{poison}, Conflict: true, LastSuccess: now}
	raw, _ = json.Marshal(legacy)
	if err = json.Unmarshal(raw, &legacy); err != nil || legacy.Conflict || legacy.LastSuccess != 0 || legacy.Reason != noticeReason {
		t.Fatal(legacy, err)
	}

	xml := fmt.Sprintf(`<tv><channel id="movie"><display-name>Movie station</display-name></channel><programme channel="movie" start="%s" stop="%s"><title>%s</title></programme></tv>`, time.Unix(poison.Start, 0).UTC().Format("20060102150405 -0700"), time.Unix(poison.Stop, 0).UTC().Format("20060102150405 -0700"), poison.Title)
	stationMap, err := parseXMLTV(strings.NewReader(xml), now)
	if err != nil || len(stationMap["movie"].programmes) != 0 || !stationMap["movie"].skippedNotice {
		t.Fatal(stationMap, err)
	}
	for _, tc := range []struct {
		title  string
		ignore bool
	}{{"No EPG data available", true}, {"Your account has expired – contact your provider.", true}, {"Renew Now", false}, {"No Information", false}, {"Your Subscription Expired: A Love Story", false}} {
		if guideNotice(tc.title) != tc.ignore {
			t.Error(tc.title)
		}
	}
}

func TestDiscontinuedChannelAndUnannouncedSlotAreNotProgrammes(t *testing.T) {
	rows := []Programme{
		{Start: 100, Stop: 200, Title: "Channel No Longer Available", Description: "This channel is no longer available.", State: "confirmed"},
		{Start: 200, Stop: 300, Title: "To Be Announced", Description: "Programming to be announced."},
		{Start: 300, Stop: 400, Title: "To Be Announced", Description: "A documentary about film premieres."},
		{Start: 400, Stop: 500, Title: "Paid Programming"},
	}
	st := station{programmes: append([]Programme(nil), rows...)}
	if err := normaliseStation(&st, 100); err != nil || !st.skippedNotice || len(st.programmes) != 2 || st.programmes[0] != rows[2] || st.programmes[1] != rows[3] {
		t.Fatalf("fresh guide: %+v %v", st, err)
	}
	cv := Candidate{Now: &rows[0], Next: &rows[1]}
	raw, _ := json.Marshal(snapshot{Schedule: rows, Candidates: []Candidate{cv}})
	var saved snapshot
	if err := json.Unmarshal(raw, &saved); err != nil || len(saved.Schedule) != 2 || saved.Schedule[0] != rows[2] || saved.Schedule[1] != rows[3] || saved.Candidates[0].Now != nil || saved.Candidates[0].Next != nil {
		t.Fatalf("cached guide: %+v %v", saved, err)
	}
}

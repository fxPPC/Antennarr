package guide

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"antennarr/internal/catalog"
)

// Only the anchor's subscription provides this feed. Neither its video stream
// nor a learned provider guide ID belongs to the local station.
func callsignFeed(t *testing.T, raw string) map[string][]Programme {
	t.Helper()
	db, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, c := range []catalog.Channel{
		{ID: "anchor", Name: "Anchor", Number: "1500"},
		{ID: "local", Name: "PBS", Number: "1501", Station: "WNET", Aliases: []string{"PBS 13", "-kids", "-world", "-create"}},
	} {
		c.ProfileID, c.Region, c.Enabled = "primary", "US", true
		if _, err := db.SaveChannel(c); err != nil {
			t.Fatal(err)
		}
	}
	_, err = db.DB.Exec(`INSERT INTO accounts(id,identity,provider,kind,secret,state,created,catalogue_checked,last_check)
		VALUES(1,'fixture','feed.example','xtream','{"Endpoint":"https://feed.example","Username":"test","Password":"fixture"}','healthy',0,unixepoch(),unixepoch());
		INSERT INTO streams(id,account_id,identity,name,tvg_id,secret,state,last_success)
		VALUES(1,1,'anchor','Anchor','Anchor.us','{}','healthy',unixepoch());
		INSERT INTO roster VALUES('anchor',1,1,0,1,1)`)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(db, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "feed.example" || r.URL.Path != "/xmltv.php" {
			t.Fatalf("unexpected guide request path %s", r.URL.Path)
		}
		return guideResponse(r, 200, raw), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Programmes(context.Background(), "primary")
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestConfiguredCallsignUsesOnlyItsOwnSubscribedListings(t *testing.T) {
	for _, tc := range []struct {
		id, name string
		want     bool
	}{
		{"wnet.us", "NY | New York PBS WNET", true},
		{"pbs13wnet.us", "US| PBS 13 (WNET) NEW YORK", true},
		{"wliw.us", "NY | New York PBS WLIW", false},
		{"pbswnjb.us", "US| PBS WNJB New Jersey", false},
		{"wnet.us", "NY | New York PBS WLIW", false},
		{"wnet.us", "PBS (WNET) / PBS (WLIW)", false},
		{"wnet.us", "PBS (WNET) / PBS (wliw)", false},
		{"wnet.us", "PBS (WnEt) / PBS (WliW)", false},
		{"wliw.us", "NY | New York PBS WNET", false},
		{"wnet.us", "US| PBS WNET Kids", false},
		{"wnet2.us", "US| PBS WNET", false},
		{"pbs.us", "US| PBS WNET", false},
		{"wnet.uk", "UK | WNET", false},
		{"wnet.us", "UK | PBS WNET", false},
	} {
		t.Run(tc.id+"/"+tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			raw := fmt.Sprintf(`<tv><channel id="%s"><display-name>%s</display-name></channel><programme channel="%s" start="%s" stop="%s"><title>Local broadcast</title></programme></tv>`, tc.id, tc.name, tc.id, now.Add(-time.Hour).Format("20060102150405 -0700"), now.Add(25*time.Hour).Format("20060102150405 -0700"))
			rows := callsignFeed(t, raw)["local"]
			if (len(rows) == 1) != tc.want || len(rows) > 1 || len(rows) == 1 && rows[0].Title != "Local broadcast" {
				t.Fatalf("published %v, expected match %t", rows, tc.want)
			}
		})
	}
}

func TestConflictingCallsignDescriptorsAreOrderIndependent(t *testing.T) {
	for _, names := range [][]string{
		{"PBS (KBIN) Omaha Nebraska", "PBS 13 (WNET) New York"},
		{"PBS 13 (WNET) New York", "PBS (KBIN) Omaha Nebraska"},
		{"PBS 13 (WNET) New York", "PBS WNET Kids"},
		{"PBS 13 (WNET) New York", "PBS (KBIN) " + strings.Repeat("x", 256)},
	} {
		now := time.Now().UTC()
		raw := fmt.Sprintf(`<tv><channel id="pbs13wnet.us"><display-name>%s</display-name></channel><channel id="pbs13wnet.us"><display-name>%s</display-name></channel><programme channel="pbs13wnet.us" start="%s" stop="%s"><title>Unknown affiliate</title></programme></tv>`, names[0], names[1], now.Add(-time.Hour).Format("20060102150405 -0700"), now.Add(time.Hour).Format("20060102150405 -0700"))
		if rows := callsignFeed(t, raw)["local"]; len(rows) != 0 {
			t.Fatalf("conflicting labels %v published %v", names, rows)
		}
	}
}

func TestConfiguredCallsignRequiresCompleteDisplayNames(t *testing.T) {
	st := &station{id: "wnet.us", names: []string{"PBS WNET"}, namesTruncated: true}
	if confirmsCallsign(st, catalog.Channel{Name: "PBS", Station: "WNET", Region: "US"}) {
		t.Fatal("truncated names corroborated the station")
	}
}

func TestProviderLocalHintCanVetoConfiguredCallsign(t *testing.T) {
	ch := catalog.Channel{ID: "ny", Name: "PBS", Station: "WNET", Region: "US"}
	in := inputs{channels: map[string]*channelInput{"ny": {ch: ch}},
		callsignIDs: map[string]map[string][]string{"primary": {"wnet.us": {"ny"}}},
		localIDs:    map[stationHintKey][]string{{"provider.example", "primary", "wnet.us"}: {"other"}},
	}
	st := &station{id: "wnet.us", names: []string{"NY | PBS WNET"}}
	if ids := in.stationTargets("provider.example", "primary", st.id, st); len(ids) != 0 {
		t.Fatalf("conflicting local guide assignment was overridden: %v", ids)
	}
}

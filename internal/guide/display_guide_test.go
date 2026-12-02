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

func TestDecoratedAccountStations(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	channels := []catalog.Channel{
		{ID: "main", Name: "MGM+", Aliases: []string{"MGM+ East"}, Region: "US"},
		{ID: "drive", Name: "MGM+ Drive-In", Region: "US"},
		{ID: "other", Name: "Other", Region: "US"},
	}
	for i, ch := range channels {
		ch.ProfileID, ch.Number, ch.Enabled = "primary", fmt.Sprint(1600+i), true
		if _, err := store.SaveChannel(ch); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.DB.Exec(`INSERT INTO accounts(id,identity,provider,kind,secret,state,created)
		VALUES(1,'test','test.example','xtream','{"Endpoint":"https://test.example","Username":"user","Password":"fixture"}','healthy',0);
		INSERT INTO streams(id,account_id,identity,name,tvg_id,secret) VALUES
		(1,1,'a','Legacy A','legacy-a','{}'),(2,1,'b','Legacy B','legacy-b','{}'),(3,1,'c','Other','known.us','{}');
		INSERT INTO roster VALUES ('main',1,1,0,1,1),('drive',2,1,0,1,1),('other',3,1,0,1,1)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, tc := range []struct {
		name        string
		stations    map[string][]string
		main, drive bool
	}{
		{"country and quality", map[string][]string{"mgm1.us": {"USA MGM+ East UHD"}, "mgmplusdrivein.us": {"US | MGM+ Drive-In HD"}}, true, true},
		{"unconfirmed feed variant", map[string][]string{"mgm1.us": {"USA MGM", "USA MGM+ East UHD"}}, false, false},
		{"punctuation omitted on East label", map[string][]string{"mgm.us": {"US | MGM+ East HD", "US | MGM East FHD"}}, true, false},
		{"abbreviation alone", map[string][]string{"mgm.us": {"USA MGM East FHD"}}, false, false},
		{"different brand ID", map[string][]string{"unknown.us": {"USA MGM", "USA MGM+ East UHD"}}, false, false},
		{"conflicting abbreviation", map[string][]string{"mgm.us": {"USA MGM+ East UHD", "US | MGM West FHD"}}, false, false},
		{"other country", map[string][]string{"mgm1.ca": {"CA | MGM+ East HD"}}, false, false},
		{"west feed", map[string][]string{"mgm1.us": {"USA MGM+ West UHD"}}, false, false},
		{"mixed descriptors", map[string][]string{"mgm1.us": {"USA MGM+ East UHD", "US | MGM+ Drive-In HD"}}, false, false},
		{"duplicate station", map[string][]string{"mgm1.us": {"USA MGM+ East UHD"}, "mgm2.us": {"US | MGM+ East HD"}}, false, false},
		{"known other channel", map[string][]string{"known.us": {"USA MGM+ East UHD"}}, false, false},
		{"opaque id", map[string][]string{"123": {"USA MGM+ East UHD"}}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := store.DB.Exec("DELETE FROM guide_channels"); err != nil {
				t.Fatal(err)
			}
			var xml strings.Builder
			xml.WriteString("<tv>")
			for id, names := range tc.stations {
				fmt.Fprintf(&xml, `<channel id="%s">`, id)
				for _, n := range names {
					fmt.Fprintf(&xml, "<display-name>%s</display-name>", n)
				}
				fmt.Fprintf(&xml, `</channel><programme channel="%s" start="%s" stop="%s"><title>Fixture</title></programme>`, id, now.Add(-time.Hour).Format("20060102150405 -0700"), now.Add(time.Hour).Format("20060102150405 -0700"))
			}
			xml.WriteString("</tv>")
			srv, _ := New(store, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) { return guideResponse(r, 200, xml.String()), nil })})
			if err := srv.Refresh(context.Background()); err != nil {
				t.Fatal(err)
			}
			rows, err := srv.Programmes(context.Background(), "primary")
			if err != nil || (len(rows["main"]) != 0) != tc.main || (len(rows["drive"]) != 0) != tc.drive {
				t.Fatalf("unexpected schedules %+v, err %v", rows, err)
			}
		})
	}
}

func TestPlusAbbreviationCannotTakeAnotherService(t *testing.T) {
	ch := catalog.Channel{Name: "AMC+", Region: "US"}
	if catalog.GuideDisplayAbbreviation(ch, "amc.us", "US | AMC HD") {
		t.Fatal("AMC and AMC+ are distinct services")
	}
}

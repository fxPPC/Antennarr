package guide

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"antennarr/internal/catalog"
)

func TestAccountXMLTVWindow(t *testing.T) {
	db, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.SaveChannel(catalog.Channel{ID: "window", Name: "Window", Number: "100", Enabled: true, ProfileID: "primary"})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO accounts(id,identity,provider,kind,secret,state,created) VALUES(1,'window','epg.example','xtream','{"Endpoint":"https://epg.example","Username":"fixture","Password":"fixture"}','healthy',0)`,
		`INSERT INTO streams(id,account_id,identity,name,tvg_id,secret) VALUES(1,1,'window','Window','window','{}')`,
		`INSERT INTO roster VALUES('window',1,1,0,1,1)`,
	} {
		if _, err := db.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	xml := fmt.Sprintf(`<tv><channel id="window"><display-name>Window</display-name></channel><programme channel="window" start="%s" stop="%s"><title>Tomorrow</title></programme></tv>`, now.Add(47*time.Hour).Format("20060102150405 -0700"), now.Add(49*time.Hour).Format("20060102150405 -0700"))
	for _, tc := range []struct {
		name                                    string
		windowStatus, calls                     int
		malformed, overLimit, external, success bool
	}{
		{name: "long schedule", windowStatus: 200, calls: 1, success: true},
		{name: "unsupported window", windowStatus: 400, calls: 2, success: true},
		{name: "oversized response", windowStatus: 200, calls: 2, overLimit: true, success: true},
		{name: "invalid response", windowStatus: 200, calls: 2, malformed: true, success: true},
		{name: "provider denied", windowStatus: 403, calls: 1},
		{name: "provider busy", windowStatus: 429, calls: 1},
		{name: "provider unavailable", windowStatus: 503, calls: 1},
		{name: "user supplied this exact URL", external: true, calls: 1, success: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			s, err := New(db, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				calls++
				q := r.URL.Query()
				if q.Get("username") != "fixture" || q.Get("password") != "fixture" || r.URL.Path != "/xmltv.php" {
					t.Fatal("incorrect subscription URL")
				}
				if tc.external || calls > 1 {
					if q.Has("next_days") || q.Has("prev_days") {
						t.Fatal("changed caller-supplied or fallback query")
					}
					return guideResponse(r, 200, xml), nil
				}
				if q.Get("next_days") != "8" || q.Get("prev_days") != "1" {
					t.Fatal("window does not cover the guide horizon and previous evening")
				}
				body := xml
				if tc.malformed {
					body = "<html/>"
				}
				resp := guideResponse(r, tc.windowStatus, body)
				if tc.overLimit {
					resp.ContentLength = maxAccountGuideBytes + 1
				}
				return resp, nil
			})})
			if err != nil {
				t.Fatal(err)
			}
			inputs, err := s.inputs(ctx)
			if err != nil || len(inputs.jobs) != 1 {
				t.Fatalf("jobs=%d, err=%v", len(inputs.jobs), err)
			}
			j := inputs.jobs[0]
			if tc.external {
				j.profiles = map[string]bool{"primary": true}
			}
			stations, _, err := s.fetch(ctx, j, now.Unix(), (&refreshRun{in: inputs}).accountStations(j))
			if (err == nil) != tc.success || calls != tc.calls {
				t.Fatalf("calls=%d, err=%v", calls, err)
			}
			if tc.success {
				slot, _ := nowNext(stations["window"].programmes, now.Add(48*time.Hour).Unix())
				if slot == nil || slot.Title != "Tomorrow" {
					t.Fatal("missing real +48h listing")
				}
			}
		})
	}
}

package guide

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"antennarr/internal/catalog"
)

func TestDeferredRetryKeepsBulkVotesAndRealGaps(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	second, err := store.AddProfilePreset("uk-london")
	if err != nil {
		t.Fatal(err)
	}
	second.Enabled = true
	if _, err = store.SaveProfile(second); err != nil {
		t.Fatal(err)
	}
	ch := catalog.Channel{ID: "retry-test", ProfileID: "primary", Number: "900", Name: "Fixture station", Enabled: true}
	if _, err = store.SaveChannel(ch); err != nil {
		t.Fatal(err)
	}
	secondChannel := catalog.Channel{ID: "recovering-test", ProfileID: second.ID, Number: "901", Name: "Recovered station", Enabled: true}
	if _, err = store.SaveChannel(secondChannel); err != nil {
		t.Fatal(err)
	}
	// This successful bulk source knows the next show but supplies no current one.
	now := time.Now().UTC()
	xml := fmt.Sprintf(`<tv><channel id="fixture"><display-name>Fixture station</display-name></channel><programme channel="fixture" start="%s" stop="%s"><title>Next programme</title></programme></tv>`, now.Add(time.Hour).Format("20060102150405 -0700"), now.Add(2*time.Hour).Format("20060102150405 -0700"))
	recoveredXML := fmt.Sprintf(`<tv><channel id="recovered"><display-name>Recovered station</display-name></channel><programme channel="recovered" start="%s" stop="%s"><title>Recovered programme</title></programme></tv>`, now.Add(-time.Minute).Format("20060102150405 -0700"), now.Add(time.Hour).Format("20060102150405 -0700"))
	requests := map[string]int{}
	busy := true
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		requests[r.URL.Host]++
		if r.URL.Host == "busy.example" {
			if busy {
				return nil, errGuideBusy
			}
			return guideResponse(r, 200, recoveredXML), nil
		}
		return guideResponse(r, 200, xml), nil
	})}
	s, _ := New(store, client)
	for profile, url := range map[string]string{"primary": "https://readable.example/guide", second.ID: "https://busy.example/guide"} {
		if err = s.SetFeed(ctx, profile, url); err != nil {
			t.Fatal(err)
		}
	}
	refresh := func(retry bool) {
		t.Helper()
		if err := s.refresh(ctx, retry); err != nil {
			t.Fatal(err)
		}
	}
	refresh(false)
	if requests["readable.example"] != 1 || s.deferredRun == nil || s.deferredRun.receivedBytes != int64(len(xml)) {
		t.Fatal("initial reads", requests, s.deferredRun)
	}
	// A reused source is evidence from the prior pass, not a new success.
	stamp := now.Add(-5 * time.Minute).Unix()
	if _, err := store.DB.Exec("UPDATE guide_channels SET snapshot=json_set(snapshot,'$.last_success',?) WHERE channel_id=?", stamp, ch.ID); err != nil {
		t.Fatal(err)
	}
	refresh(true)
	var reported int64
	if err := store.DB.QueryRow("SELECT json_extract(snapshot,'$.last_success') FROM guide_channels WHERE channel_id=?", ch.ID).Scan(&reported); err != nil || stamp != reported {
		t.Fatal("reused bulk advanced success time", reported, err)
	}
	if requests["readable.example"] != 1 || requests["busy.example"] != 2 || s.deferredRun == nil || s.deferredRun.reused != 1 || s.deferredRun.receivedBytes != 0 {
		t.Fatal("deferred retry reread bulk", requests, s.deferredRun)
	}
	rows, err := s.Programmes(ctx, "primary")
	if err != nil || len(rows[ch.ID]) != 1 || rows[ch.ID][0].Title != "Next programme" || rows[ch.ID][0].Start <= now.Unix() {
		t.Fatal("external gap or vote lost", rows[ch.ID], err)
	}

	// The deferred provider comes back without rereading the first.
	busy = false
	refresh(true)
	if requests["readable.example"] != 1 || requests["busy.example"] != 3 || s.deferredRun != nil {
		t.Fatal("deferred source failed to recover", requests)
	}
	rows, err = s.Programmes(ctx, second.ID)
	if err != nil || len(rows[secondChannel.ID]) != 1 || rows[secondChannel.ID][0].Title != "Recovered programme" {
		t.Fatal("recovered listings missing from tuner", rows[secondChannel.ID], err)
	}
	busy = true
	refresh(false)
	// Changing the catalogue outside guide admin must invalidate the previous plan.
	ch.Aliases = []string{"Additional label"}
	if _, err = store.SaveChannel(ch); err != nil {
		t.Fatal(err)
	}
	refresh(true)
	if requests["readable.example"] != 3 {
		t.Fatal("edited catalogue reused the old selection", requests)
	}

	s.deferredRun.retryUntil = time.Now().Add(-time.Millisecond)
	refresh(true)
	if requests["readable.example"] != 4 {
		t.Fatal("expired source results reused", requests)
	}
	refresh(false)
	if requests["readable.example"] != 5 {
		t.Fatal("explicit refresh skipped source", requests)
	}

	s, _ = New(store, client)
	busy = false
	refresh(true)
	if requests["readable.example"] != 6 || s.deferredRun != nil {
		t.Fatal("restart failed to read current feeds", requests)
	}
}

func TestGuideFailureClassesAndConsumedBytes(t *testing.T) {
	const private = "sensitive fixture value"
	ctx := context.Background()
	cases := []struct {
		name, body, kind string
		transportFailure bool
	}{
		{"transport", "", "transport_error", true},
		{"broken XML", "<tv><channel></tv>", "parse_error", false},
		{"wrong response", "<html/>", "invalid_response", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Service{client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				if tc.transportFailure {
					return nil, errors.New(private)
				}
				return guideResponse(r, 200, tc.body), nil
			})}}
			var total int64
			_, _, err := s.fetch(withGuideBytes(ctx, &total), &job{url: "https://fixture.example/guide"}, time.Now().Unix(), nil)
			if err == nil || guideFailureClass(err) != tc.kind || total != int64(len(tc.body)) {
				t.Fatalf("class %s bytes %d", guideFailureClass(err), total)
			}
		})
	}
	// Fallbacks share a counter; parsing an error after a partial read retains
	// the bytes already delivered without storing the body or request URL.
	var total int64
	for _, body := range []string{"first", "second"} {
		resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
		countGuideBody(withGuideBytes(ctx, &total), resp)
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	if total != 11 {
		t.Fatalf("counted %d bytes", total)
	}
}

func TestDeferralDoesNotPublishWrappedRequestDetails(t *testing.T) {
	ch := &channelInput{ch: catalog.Channel{ProfileID: "test"}}
	run := refreshRun{in: inputs{channels: map[string]*channelInput{"one": ch}}}
	j := &job{profiles: map[string]bool{"test": true}}
	for _, cause := range []error{errGuideBusy, errGuideChanged} {
		run.recordAttempt(j, fmt.Errorf("sensitive request details: %w", cause))
		if ch.reason != cause.Error() || strings.Contains(strings.Join(ch.issues, " "), "sensitive") {
			t.Fatal("deferred request exposed transport details")
		}
	}
}

func TestGuidePlanRespondsToSubscriptionChanges(t *testing.T) {
	in := inputs{channels: map[string]*channelInput{}, jobs: []*job{{account: 1, url: "https://fixture.example/guide"}}}
	row := catalog.GuideRoster{ChannelID: "a", Account: 1, StreamID: 2, Limit: 1, Station: "a"}
	sign := func(r catalog.GuideRoster) [32]byte { return guidePlan(in, []catalog.GuideRoster{r}, nil) }
	first := sign(row)
	row.Limit = 0
	if sign(row) != first {
		t.Fatal("free slot changed subscription identity")
	}
	row.Account = 2
	if sign(row) == first {
		t.Fatal("replacement account retained old votes")
	}
	row.Account = 1
	row.StreamID = 3
	if sign(row) == first {
		t.Fatal("replacement stream retained old votes")
	}
	row.StreamID = 2
	in.jobs[0].url += "?renewed"
	if sign(row) == first {
		t.Fatal("renewed guide URL retained old votes")
	}
}

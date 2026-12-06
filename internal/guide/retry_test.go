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

func TestAutomaticRefreshReusesHealthyBulkFeed(t *testing.T) {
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
	refresh := func(force bool) {
		t.Helper()
		if err := s.refresh(ctx, force); err != nil {
			t.Fatal(err)
		}
	}
	refresh(false)
	if requests["readable.example"] != 1 || requests["busy.example"] != 1 {
		t.Fatal("initial reads", requests)
	}
	stamp := now.Add(-5 * time.Minute).Unix()
	if _, err := store.DB.Exec("UPDATE guide_channels SET snapshot=json_set(snapshot,'$.last_success',?) WHERE channel_id=?", stamp, ch.ID); err != nil {
		t.Fatal(err)
	}
	refresh(false)
	var reported int64
	if err := store.DB.QueryRow("SELECT json_extract(snapshot,'$.last_success') FROM guide_channels WHERE channel_id=?", ch.ID).Scan(&reported); err != nil || stamp != reported {
		t.Fatal("reused bulk advanced success time", reported, err)
	}
	rows, err := s.Programmes(ctx, "primary")
	if err != nil || len(rows[ch.ID]) != 1 || rows[ch.ID][0].Title != "Next programme" || rows[ch.ID][0].Start <= now.Unix() {
		t.Fatal("external gap or vote lost", rows[ch.ID], err)
	}

	// The other profile's catalogue changes while its guide is busy.
	secondChannel.Aliases = []string{"Additional label"}
	if _, err = store.SaveChannel(secondChannel); err != nil {
		t.Fatal(err)
	}
	busy = false
	refresh(false)
	if requests["readable.example"] != 1 || requests["busy.example"] != 3 {
		t.Fatal("unrelated catalogue change or busy retry fetched a healthy guide", requests)
	}
	rows, err = s.Programmes(ctx, second.ID)
	if err != nil || len(rows[secondChannel.ID]) != 1 || rows[secondChannel.ID][0].Title != "Recovered programme" {
		t.Fatal("recovered listings missing from tuner", rows[secondChannel.ID], err)
	}

	key := bulkIdentity(&job{url: "https://readable.example/guide"})
	entry := s.bulk.entries[key]
	entry.due = time.Now().Add(-time.Second)
	s.bulk.entries[key] = entry
	refresh(false)
	if requests["readable.example"] != 2 || requests["busy.example"] != 3 {
		t.Fatal("only the expired guide should be read again", requests)
	}
	s.requestRefresh(true)
	refresh(false)
	if requests["readable.example"] != 3 || requests["busy.example"] != 4 {
		t.Fatal("explicit refresh skipped source", requests)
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

func TestBulkCacheBackoffBudgetAndIdentity(t *testing.T) {
	ctx := context.Background()
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	requests := 0
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		requests++
		return guideResponse(r, http.StatusNotFound, ""), nil
	})}
	s, err := New(store, client)
	if err != nil {
		t.Fatal(err)
	}
	run := &refreshRun{now: time.Now().Unix()}
	j := &job{url: "https://fixture.example/guide"}
	if _, _, _, err := s.readBulk(ctx, run, j); err == nil {
		t.Fatal("failed read succeeded")
	}
	if _, _, _, err := s.readBulk(ctx, run, j); !errors.Is(err, errGuideBackoff) || requests != 1 {
		t.Fatal("failed feed fetched again", err, requests)
	}
	j.url += "?renewed"
	run.receivedBytes = bulkPassBytes
	if _, _, _, err := s.readBulk(ctx, run, j); !errors.Is(err, errGuideBacklog) || requests != 1 {
		t.Fatal("overspent bulk budget", err, requests)
	}
	run.receivedBytes = 0
	if _, _, _, err := s.readBulk(ctx, run, j); errors.Is(err, errGuideBackoff) || requests != 2 {
		t.Fatal("new URL reused prior failure", err, requests)
	}
}

func TestBulkCacheChecksNewStationSelection(t *testing.T) {
	const fixture = `<tv><channel id="one"><display-name>One</display-name></channel><channel id="two"><display-name>Two</display-name></channel></tv>`
	one := func(_ string, st *station) bool { return st.id == "one" }
	stations, err := parseSelectedSource(strings.NewReader(fixture), time.Now().Unix(), nil, one)
	if err != nil {
		t.Fatal(err)
	}
	r := bulkResult{stations: stations}
	if !bulkMatchesSelection(r, one) || bulkMatchesSelection(r, nil) || bulkMatchesSelection(r, func(_ string, st *station) bool { return st.id == "two" }) {
		t.Fatal("reuse ignored the current station selection")
	}
}

func TestBulkCacheEnforcesRetentionLimit(t *testing.T) {
	now := time.Now()
	var cache bulkCache
	k := bulkKey{account: 1}
	cache.put(k, bulkResult{size: bulkCacheBytes, due: now.Add(time.Minute)}, now)
	cache.put(bulkKey{account: 2}, bulkResult{size: 1, due: now.Add(time.Hour)}, now)
	if len(cache.entries) != 1 || cache.size != bulkCacheBytes {
		t.Fatal("retention limit exceeded")
	}
	cache.prune(now.Add(time.Minute))
	if len(cache.entries) != 0 || cache.size != 0 {
		t.Fatal("expired cache still held listings")
	}
}

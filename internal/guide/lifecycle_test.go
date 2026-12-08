package guide

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"antennarr/internal/ingest"
	"antennarr/internal/moderation"
)

func TestQueuedAccountGuideFollowsSubscriptionLifecycle(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	id, err := store.SaveChannel(catalog.Channel{ID: "lifecycle", ProfileID: "primary", Number: "1220", Name: "Lifecycle news", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.EnableRosters(catalog.RosterPolicy{Target: 3, Preference: "stability", Race: 2}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	expected := "private-old"
	var waitForTune chan struct{}
	now := time.Now().UTC()
	xml := fourDayGuide(now.Add(-time.Minute), "station", "Lifecycle news", "Authorised programme")
	s, _ := New(store, &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/xmltv.php" || r.URL.Query().Get("password") != expected {
			t.Fatal("request used superseded credentials or an unexpected endpoint")
		}
		if waitForTune != nil {
			close(waitForTune)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return guideResponse(r, 200, xml), nil
	})})
	noTraffic := func(step string) {
		t.Helper()
		n := calls
		if err := s.Refresh(ctx); err != nil || calls != n {
			t.Fatalf("%s: calls=%d err=%v", step, calls-n, err)
		}
	}
	noTraffic("fresh")
	submit := func(pass string) {
		t.Helper()
		entry, err := ingest.FromURL("https://fixture.example/live/user/"+pass+"/40.ts", "Lifecycle news", "station")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = store.Import([]ingest.Entry{entry}, "test-list"); err != nil {
			t.Fatal(err)
		}
	}
	submit(expected)
	var aid, sid int64
	if err := store.DB.QueryRow("SELECT id,account_id FROM streams").Scan(&sid, &aid); err != nil {
		t.Fatal(err)
	}
	if err := store.Map(id, sid, true); err != nil {
		t.Fatal(err)
	}
	noTraffic("awaiting validation")
	if err = store.AccountMetadata(aid, 1, now.Add(7*24*time.Hour).Unix(), 0); err != nil {
		t.Fatal(err)
	}
	if err = store.CatalogueChecked(aid, now.Unix()); err != nil {
		t.Fatal(err)
	}
	noTraffic("account checked but stream not validated")
	if err = store.RecordForChannels(sid, catalog.Result{Success: true, Reason: "progressing video and audio", Height: 1080}, map[string]bool{id: true}); err != nil {
		t.Fatal(err)
	}
	in, err := s.inputs(ctx)
	if err != nil || len(in.jobs) != 1 {
		t.Fatalf("validated/rostered plan %d: %v", len(in.jobs), err)
	}
	queued := in.jobs[0]
	if err = s.Refresh(ctx); err != nil || calls != 1 {
		t.Fatal("normal guide", err, calls)
	}
	canReuse := func() bool {
		_, _, reused, err := s.readBulk(ctx, &refreshRun{in: in, now: now.Unix()}, queued)
		return err == nil && reused
	}
	if !canReuse() || calls != 1 {
		t.Fatal("valid subscription did not reuse its cached guide")
	}
	if err = s.SetPin(ctx, "primary", id, stationID("fixture.example", "station")); err != nil {
		t.Fatal(err)
	}
	rejectQueued := func(step string, want error) {
		t.Helper()
		n := calls
		if canReuse() != errors.Is(want, errGuideBusy) {
			t.Fatalf("%s: cached guide did not follow subscription lifecycle", step)
		}
		_, _, err := s.fetch(ctx, queued, now.Unix(), nil)
		if !errors.Is(err, want) || n != calls {
			t.Fatalf("%s: superseded request sent or failed incorrectly, calls=%d", step, calls-n)
		}
	}
	if err = store.AccountMetadata(aid, 1, now.Add(-time.Minute).Unix(), 0); err != nil {
		t.Fatal(err)
	}
	rejectQueued("expired", errGuideChanged)
	noTraffic("expired rerun")
	// New provider access was validated; user edits and established output ID survive renewal.
	expected = "private-renewed"
	submit(expected)
	if err = store.AccountMetadata(aid, 1, now.Add(7*24*time.Hour).Unix(), 0); err != nil {
		t.Fatal(err)
	}
	rejectQueued("old credential after renewal", errGuideChanged)
	if err = s.Refresh(ctx); err != nil || calls != 2 {
		t.Fatal("renewed account", err, calls)
	}
	in, err = s.inputs(ctx)
	if err != nil || len(in.jobs) != 1 {
		t.Fatal("renewed plan", err)
	}
	queued = in.jobs[0]
	if err = store.AccountMetadata(aid, 1, now.Add(time.Hour).Unix(), 1); err != nil {
		t.Fatal(err)
	}
	rejectQueued("no free connection", errGuideBusy)
	if err = store.AccountMetadata(aid, 1, now.Add(time.Hour).Unix(), 0); err != nil {
		t.Fatal(err)
	}
	// Suspend a real running refresh for a live tune, then withdraw the
	// subscription before the guide resumes its unfinished job.
	waitForTune = make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- s.Refresh(ctx) }()
	select {
	case <-waitForTune:
	case <-time.After(3 * time.Second):
		t.Fatal("guide did not begin reading")
	}
	s.Preempt()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("live tune did not release guide", err)
	}
	waitForTune = nil
	if _, err := store.DB.Exec("UPDATE accounts SET state='manually_blocked' WHERE id=?", aid); err != nil {
		t.Fatal(err)
	}
	n := calls
	if err := s.Refresh(ctx); err != nil || calls != n {
		t.Fatal("resumed refresh reused a revoked subscription", err)
	}
	// The source can also expire after the guide reserves a connection
	// but before the transport's configured pacing interval allows the GET.
	if _, err := store.DB.Exec("UPDATE accounts SET state='healthy' WHERE id=?", aid); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReserveCheck("fixture.example", "api", time.Now().UnixMilli(), 250*time.Millisecond, 250*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	admitted := make(chan struct{})
	var reads atomic.Int32
	paced, _ := New(store, &http.Client{Transport: &moderation.Transport{Store: store, Base: s.client.Transport, Settings: func() config.Settings {
		if reads.Add(1) == 2 {
			close(admitted)
		}
		return config.Settings{}
	}}})
	go func() { _, _, err := paced.fetch(ctx, queued, now.Unix(), nil); done <- err }()
	select {
	case <-admitted:
	case <-time.After(3 * time.Second):
		t.Fatal("did not enter provider queue")
	}
	if err := store.AccountMetadata(aid, 1, now.Add(-time.Second).Unix(), 0); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, errGuideChanged) || calls != n {
		t.Fatal("request still sent after expiry while waiting for provider pacing", err)
	}
	if store.ProviderDeferred("fixture.example", time.Now().UnixMilli()) {
		t.Fatal("local withdrawal penalised provider")
	}
	if err := store.AccountMetadata(aid, 1, now.Add(time.Hour).Unix(), 0); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"manually_blocked", "retired"} {
		if _, err = store.DB.Exec("UPDATE accounts SET state=? WHERE id=?", state, aid); err != nil {
			t.Fatal(err)
		}
		submit(expected)
		rejectQueued(state, errGuideChanged)
		noTraffic(state + " after re-import")
	}
	if _, err = store.DB.Exec("DELETE FROM roster WHERE account_id=?", aid); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ClearQueue(nil); err != nil {
		t.Fatal(err)
	}
	rejectQueued("removed", errGuideChanged)
	noTraffic("removed rerun")
	rec := httptest.NewRecorder()
	s.Admin(rec, httptest.NewRequest("GET", "/api/guide/channel?profile_id=primary&id="+id, nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Authorised programme") || !strings.Contains(rec.Body.String(), stationID("fixture.example", "station")) || strings.Contains(rec.Body.String(), "private-") {
		t.Fatal("cached guide or user pin was lost or credentials exposed")
	}
}

func TestGuideOutageMatrixPersistsAndRecovers(t *testing.T) {
	for _, fault := range []string{"401", "403", "429", "timeout", "truncated XMLTV", "oversized XMLTV", "stale XMLTV"} {
		t.Run(fault, func(t *testing.T) {
			path := t.TempDir()
			store, err := catalog.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { store.Close() }()
			ctx := context.Background()
			id, err := store.SaveChannel(catalog.Channel{ID: "g", Name: "News", ProfileID: "primary", Number: "1311", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			xml := func(start, stop time.Time) string {
				return fmt.Sprintf(`<tv><channel id="n"><display-name>News</display-name></channel><programme channel="n" start="%s" stop="%s"><title>Real listing</title></programme></tv>`, start.Format("20060102150405 -0700"), stop.Format("20060102150405 -0700"))
			}
			mode := "ok"
			calls := 0
			var log bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
			defer slog.SetDefault(previous)
			fake := transport(func(r *http.Request) (*http.Response, error) {
				calls++
				switch mode {
				case "401":
					return guideResponse(r, 401, "private-test-token"), nil
				case "403":
					return guideResponse(r, 403, "private-test-token"), nil
				case "429":
					resp := guideResponse(r, 429, "rate limit")
					resp.Header = http.Header{"Retry-After": []string{"7200"}}
					return resp, nil
				case "timeout":
					return nil, context.DeadlineExceeded
				case "truncated XMLTV":
					return guideResponse(r, 200, "<tv><programme>"), nil
				case "oversized XMLTV":
					resp := guideResponse(r, 200, "x")
					resp.ContentLength = maxGuideBytes + 1
					return resp, nil
				case "stale XMLTV":
					return guideResponse(r, 200, xml(now.Add(-3*time.Hour), now.Add(-2*time.Hour))), nil
				default:
					return guideResponse(r, 200, xml(now.Add(-time.Minute), now.Add(time.Hour))), nil
				}
			})
			service := func() *Service {
				c := &http.Client{Transport: &moderation.Transport{Store: store, Base: fake, Settings: func() config.Settings { return config.Settings{} }}}
				s, err := New(store, c)
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			s := service()
			if err = s.SetFeed(ctx, "primary", "https://guide.example/feed?token=private-test-token"); err != nil {
				t.Fatal(err)
			}
			if err = s.Refresh(ctx); err != nil {
				t.Fatal(err)
			}
			pin := stationID("guide.example", "n")
			if err = s.SetPin(ctx, "primary", id, pin); err != nil {
				t.Fatal(err)
			}
			if err = s.Refresh(ctx); err != nil {
				t.Fatal(err)
			}
			mode = fault
			err = s.Refresh(ctx)
			if fault == "stale XMLTV" && err != nil || fault != "stale XMLTV" && err == nil {
				t.Fatalf("failure classification: %v", err)
			}
			var until int64
			if err = store.DB.QueryRow("SELECT blocked_until FROM provider_rates WHERE provider='guide.example'").Scan(&until); err != nil {
				t.Fatal(err)
			}
			if fault == "429" && until < now.Add(119*time.Minute).UnixMilli() {
				t.Fatal("Retry-After lost")
			}
			store.Close()
			store, err = catalog.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			s = service()
			out, err := s.Programmes(ctx, "primary")
			if err != nil || len(out[id]) != 1 || out[id][0].Title != "Real listing" || out[id][0].State != "cached" {
				t.Fatal("reopening lost accepted data or labelled it fresh", out, err)
			}
			if until > time.Now().UnixMilli() {
				n := calls
				_ = s.Refresh(ctx)
				if calls != n {
					t.Fatal("sent a request during persisted provider cooldown")
				}
				// Advance the fixture's persistent cooldown clock.
				if _, err = store.DB.Exec("UPDATE provider_rates SET blocked_until=0"); err != nil {
					t.Fatal(err)
				}
			}
			mode = "ok"
			if err = s.Refresh(ctx); err != nil {
				t.Fatal(err)
			}
			out, err = s.Programmes(ctx, "primary")
			if err != nil || len(out[id]) != 1 || out[id][0].State != "pinned" {
				t.Fatal("did not recover original pin", out, err)
			}
			rec := httptest.NewRecorder()
			s.Admin(rec, httptest.NewRequest("GET", "/api/guide/channel?profile_id=primary&id="+id, nil))
			body, _ := io.ReadAll(rec.Result().Body)
			if strings.Contains(log.String(), "private-test-token") || strings.Contains(string(body), "private-test-token") {
				t.Fatal("guide diagnostics exposed feed credential")
			}
		})
	}
}

func TestGuidePreferenceExcludesFeedAndXMLTV(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := t.Context()
	profile, err := store.Profile("primary")
	if err != nil || profile.GuidesDisabled {
		t.Fatalf("guide should default on: %v", err)
	}
	s, err := New(store, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetFeed(ctx, profile.ID, "https://example.test/guide.xml"); err != nil {
		t.Fatal(err)
	}
	input, err := s.inputs(ctx)
	if err != nil || len(input.jobs) != 1 {
		t.Fatalf("enabled: %d jobs, %v", len(input.jobs), err)
	}
	channel, err := store.SaveChannel(catalog.Channel{ProfileID: profile.ID, Number: "4545", Name: "Guide fixture", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.Exec("INSERT INTO guide_channels(channel_id,pin,snapshot) VALUES(?, 'chosen', ?)", channel, `{"schedule":[]}`); err != nil {
		t.Fatal(err)
	}
	profile.GuidesDisabled = true
	if _, err = store.SaveProfile(profile); err != nil {
		t.Fatal(err)
	}
	input, err = s.inputs(ctx)
	if err != nil || len(input.jobs) != 0 {
		t.Fatalf("disabled: %d jobs, %v", len(input.jobs), err)
	}
	if _, err = s.Programmes(ctx, profile.ID); !errors.Is(err, ErrGuidesDisabled) {
		t.Fatalf("XMLTV should be disabled: %v", err)
	}
	var pin, snapshot string
	if err = store.DB.QueryRow("SELECT pin,snapshot FROM guide_channels WHERE channel_id=?", channel).Scan(&pin, &snapshot); err != nil || pin != "chosen" || snapshot != "{}" {
		t.Fatalf("expected guide data removed and pin preserved: %q %q %v", pin, snapshot, err)
	}
	profile.GuidesDisabled = false
	if _, err = store.SaveProfile(profile); err != nil {
		t.Fatal(err)
	}
	input, err = s.inputs(ctx)
	if err != nil || len(input.jobs) != 1 {
		t.Fatalf("re-enabled: %d jobs, %v", len(input.jobs), err)
	}
}

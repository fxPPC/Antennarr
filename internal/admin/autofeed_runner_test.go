package admin

import (
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAutofeedProviderScheduling(t *testing.T) {
	root := t.TempDir()
	if _, err := config.Load(root); err != nil {
		t.Fatal(err)
	}
	store, err := catalog.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const origin = "https://inventory.example.com"
	const token = "fixture-inventory-token"
	list := config.AutofeedList{ID: "primary", Revision: 1, URL: origin + "/list", Published: time.Now().Add(-time.Hour).UTC()}
	pacing := 1
	state := config.AutofeedModuleState{
		Enabled: true,
		Module: &config.AutofeedModule{SchemaVersion: 2, Name: "Module", Provider: "Provider", Version: "1",
			Feed: &config.AutofeedFeed{URL: origin + "/index", Format: "antennarr-account-list-index-v1", RefillThreshold: 2, PacingSeconds: &pacing}},
		Connection: &config.AutofeedConnection{ID: "fixture", Name: "Fixture", Origin: origin, Token: token, Approved: true},
	}
	if err := config.SaveAutofeedModule(root, state); err != nil {
		t.Fatal(err)
	}
	listCalls, indexCalls := 0, 0
	indexStatus, listStatus := 200, 200
	a := &API{Store: store, DataRoot: root, Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "inventory.example.com" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Fatalf("unapproved provider request: %s", r.URL)
		}
		code, body := indexStatus, ""
		header := http.Header{}
		if r.URL.Path == "/index" {
			indexCalls++
			if code == 200 {
				encoded, err := json.Marshal(map[string][]config.AutofeedList{"lists": {list}})
				if err != nil {
					t.Fatal(err)
				}
				body = string(encoded)
				header.Set("ETag", `"snapshot"`)
			}
			if code == 304 && r.Header.Get("If-None-Match") != `"snapshot"` {
				t.Fatal("missing conditional request header")
			}
		} else {
			listCalls++
			code = listStatus
			body = "https://provider.example/get.php?username=fixture-user&password=fixture-password"
			if code == 429 {
				header.Set("Retry-After", "300")
			}
			if code == 302 {
				header.Set("Location", "https://other.example/redirect")
			}
		}
		return &http.Response{StatusCode: code, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}}
	load := func() config.AutofeedModuleState {
		t.Helper()
		s, err := config.LoadAutofeedModule(root)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	advance := func() {
		t.Helper()
		s := load()
		s.FeedState.Next = time.Time{}
		if err := config.SaveAutofeedModule(root, s); err != nil {
			t.Fatal(err)
		}
	}
	step := func() { a.autofeedTick(context.Background()) }
	checkRevision := func(want, calls int) {
		t.Helper()
		f := load().FeedState
		if f.Completed[list.ID] != want || listCalls != calls {
			t.Fatalf("completed revision %d with %d list requests, want %d and %d (%s)", f.Completed[list.ID], listCalls, want, calls, f.Reason)
		}
	}
	step()
	checkRevision(1, 1)
	if job, err := store.ImportJob(load().FeedState.JobID); err != nil || job.AccountsAdded != 1 {
		t.Fatalf("first import %#v: %v", job, err)
	}
	scoped, err := store.QueuedAutofeedAccounts("Autofeed connection fixture")
	if err != nil || scoped != 1 {
		t.Fatalf("provider queue %d: %v", scoped, err)
	}
	indexStatus = 304
	advance()
	step()
	checkRevision(1, 1)

	indexStatus = 200
	list.Revision = 2
	advance()
	step()
	checkRevision(2, 2)
	if job, err := store.ImportJob(load().FeedState.JobID); err != nil || job.AccountsAdded != 0 || job.AccountsExisting != 1 {
		t.Fatalf("reused URL reconciliation %#v: %v", job, err)
	}
	list.Revision = 3
	list.URL = base64.StdEncoding.EncodeToString([]byte(origin + "/revised"))
	list.Encoding = "base64"
	advance()
	step()
	checkRevision(3, 3)

	// The provider must increment the revision when it changes a descriptor.
	list.URL, list.Encoding = origin+"/conflict", "plain"
	advance()
	step()
	checkRevision(3, 3)

	s := load()
	s.Module.Feed.RefillThreshold = 1
	if err := config.SaveAutofeedModule(root, s); err != nil {
		t.Fatal(err)
	}
	advance()
	before := indexCalls
	step()
	if indexCalls != before || load().FeedState.Reason != "Queue reached the refill threshold" {
		t.Fatal("queue threshold did not pause discovery")
	}
	if _, err := store.DB.Exec("UPDATE accounts SET state='inactive'"); err != nil {
		t.Fatal(err)
	}
	list.Revision, list.Published = 4, time.Now().Add(-11*24*time.Hour)
	step()
	checkRevision(3, 3)

	list.Revision, list.Published, listStatus = 5, time.Now().Add(-time.Hour), 429
	advance()
	step()
	checkRevision(3, 4)
	if time.Until(load().FeedState.Next) < 4*time.Minute {
		t.Fatal("request did not honour Retry-After")
	}
	listStatus = 302
	advance()
	step()
	checkRevision(3, 5)

	listStatus = 403
	advance()
	step()
	checkRevision(3, 6)
	advance()
	step()
	checkRevision(3, 6)
	if !load().FeedState.AuthPaused {
		t.Fatal("provider revocation did not pause future requests")
	}
	resp := httptest.NewRecorder()
	a.autofeedStatus(resp, httptest.NewRequest("GET", "/api/autofeed", nil))
	if strings.Contains(resp.Body.String(), token) || strings.Contains(resp.Body.String(), "/conflict") {
		t.Fatal("status exposed credential or list URL")
	}
}

func TestAutofeedRejectsUnsafeIndexDescriptors(t *testing.T) {
	const origin = "https://inventory.example.com"
	valid := `{"lists":[{"id":"primary","revision":1,"url":"https://inventory.example.com/list","published_at":"2026-12-14T19:00:00Z"}]}`
	now := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
	for _, bad := range []string{
		strings.Replace(valid, origin+"/list", "https://other.example/list", 1),
		strings.Replace(valid, origin+"/list", origin+"/list#", 1),
		strings.Replace(valid, `"revision":1`, `"revision":1,"revision":2`, 1),
		strings.Replace(valid, "19:00:00Z", "20:05:01Z", 1),
		strings.Replace(valid, "primary", "bad list ID", 1),
		valid + " {}",
	} {
		if _, err := decodeAutofeedIndex([]byte(bad), origin, now); err == nil {
			t.Fatalf("accepted invalid index: %s", bad)
		}
	}
}

func TestAutofeedReplacementCancelsAndRecoversAttempt(t *testing.T) {
	root := t.TempDir()
	if _, err := config.Load(root); err != nil {
		t.Fatal(err)
	}
	store, err := catalog.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const origin = "https://inventory.example.com"
	const module = `{"schema_version":2,"name":"Demo","provider":"Example","version":"1","feed":{"url":"https://inventory.example.com/index","format":"antennarr-account-list-index-v1","refill_threshold":100}}`
	list := config.AutofeedList{ID: "primary", Revision: 1, URL: origin + "/list", Published: time.Now().UTC()}
	entered, done := make(chan struct{}), make(chan struct{})
	attempts := 0
	a := &API{Store: store, DataRoot: root, Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := "https://provider.example/get.php?username=fixture-user&password=fixture-password"
		if r.URL.Path == "/index" {
			b, _ := json.Marshal(map[string][]config.AutofeedList{"lists": {list}})
			body = string(b)
		} else {
			attempts++
			if attempts == 1 {
				close(entered)
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}}
	action := func(body string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		a.saveAutofeed(w, httptest.NewRequest("POST", "/api/autofeed", strings.NewReader(body)))
		if w.Code != status || strings.Contains(w.Body.String(), "fixture-token") {
			t.Fatalf("action status %d, want %d: %s", w.Code, status, w.Body.String())
		}
	}
	load := func() config.AutofeedModuleState {
		t.Helper()
		state, err := config.LoadAutofeedModule(root)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	install := `{"action":"install","module":` + module + `}`
	bind := `{"action":"bind","connection":{"name":"Inventory","origin":"https://inventory.example.com","token":"fixture-token"}}`
	enable := `{"action":"enable","enabled":true}`
	action(install, 200)
	action(enable, 400)
	action(strings.Replace(bind, origin, "https://different.example.com", 1), 400)
	action(bind, 200)
	action(enable, 200)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		defer close(done)
		a.autofeedTick(ctx)
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("provider list request did not start")
	}
	action(install, 200)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("replacement did not cancel the provider request")
	}
	s := load()
	job, err := store.LatestImportJobForOrigin("autofeed")
	if err != nil || job.State != "interrupted" || s.Enabled || s.Connection.Approved {
		t.Fatalf("interrupted job: %s, state enabled %t: %v", job.State, s.Enabled, err)
	}
	if count, err := store.QueuedAutofeedAccounts("Autofeed connection " + s.Connection.ID); err != nil || count != 0 {
		t.Fatalf("interrupted attempt committed accounts: %d: %v", count, err)
	}
	previousID := s.Connection.ID
	action(`{"action":"bind","connection":{"name":"Inventory","origin":"https://inventory.example.com"}}`, 200)
	action(enable, 200)
	s = load()
	s.FeedState.Next = time.Time{}
	if err := config.SaveAutofeedModule(root, s); err != nil {
		t.Fatal(err)
	}
	// A new API instance uses only the stored connection and attempt state.
	restarted := &API{Store: store, DataRoot: root, Client: a.Client}
	restarted.autofeedTick(context.Background())
	s = load()
	if s.FeedState.Pending != nil || time.Until(s.FeedState.Next) < 20*time.Second || attempts != 1 {
		t.Fatal("interrupted job did not end and back off before retry")
	}
	s.FeedState.Next = time.Time{}
	if err := config.SaveAutofeedModule(root, s); err != nil {
		t.Fatal(err)
	}
	restarted.autofeedTick(context.Background())
	s = load()
	job, err = store.LatestImportJobForOrigin("autofeed")
	if err != nil || job.State != "imported" || job.AccountsAdded != 1 ||
		s.Connection.ID != previousID || s.FeedState.Completed[list.ID] != 1 || attempts != 2 {
		t.Fatalf("recovery failed: job %s, added %d, revision %d, attempts %d: %v",
			job.State, job.AccountsAdded, s.FeedState.Completed[list.ID], attempts, err)
	}
}

package admin

import (
	"antennarr/internal/catalog"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestImportReceiptsForConcurrentCallers(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var calls atomic.Int64
	const secret = "private-fixture-token"
	a := API{Store: store, Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		status := http.StatusOK
		if r.URL.Path == "/unavailable" {
			status = http.StatusServiceUnavailable
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("https://provider.example/get.php?username=fixture-user&password=" + secret))}, nil
	})}}
	mux := http.NewServeMux()
	a.Register(mux, func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			user, password, ok := r.BasicAuth()
			if !ok || user != "admin" || password != "fixture" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	})
	call := func(method, target, body, key string, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("X-Antennarr-Request", "1")
		if auth {
			r.SetBasicAuth("admin", "fixture")
		}
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), "fixture-user") {
			t.Fatalf("response exposed imported credentials: %s", w.Body.String())
		}
		return w
	}
	body := func(text string) string {
		b, err := json.Marshal(ImportSubmission{Text: text, Authorised: true})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const firstURL = "https://list.example/good?secret=" + secret
	mixed := body(base64.StdEncoding.EncodeToString([]byte(firstURL)) + "\nhttps://list.example/unavailable")
	first := call("POST", "/api/import", mixed, "request-1", true)
	if first.Code != http.StatusAccepted || first.Header().Get("Location") == "" {
		t.Fatalf("first import: %d %s", first.Code, first.Body)
	}
	select {
	case <-entered:
	case <-time.After(time.Second * 5):
		t.Fatal("import worker did not start")
	}
	retry := call("POST", "/api/import", mixed, "request-1", true)
	if retry.Code != http.StatusAccepted || retry.Header().Get("Location") != first.Header().Get("Location") {
		t.Fatalf("retry: %d %s", retry.Code, retry.Body)
	}
	conflict := call("POST", "/api/import", body("https://list.example/other"), "request-1", true)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("reused key: %d %s", conflict.Code, conflict.Body)
	}
	autofeed, err := a.SubmitImport(ImportSubmission{Text: firstURL, Origin: ImportAutofeed, Authorised: true})
	if err != nil || autofeed.State != "queued" {
		t.Fatalf("bundled Autofeed: %#v %v", autofeed, err)
	}
	latest := call("GET", "/api/input/import", "", "", true)
	if latest.Code != http.StatusOK || !strings.Contains(latest.Body.String(), `"state":"running"`) {
		t.Fatalf("legacy status should report queued jobs as busy: %d %s", latest.Code, latest.Body)
	}
	for origin, want := range map[string]string{"manual": first.Header().Get("Location"), "autofeed": fmt.Sprintf("/api/input/import/%d", autofeed.ID)} {
		w := call("GET", "/api/input/import?origin="+origin, "", "", true)
		var result catalog.ImportJob
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || result.Origin != origin || fmt.Sprintf("/api/input/import/%d", result.ID) != want {
			t.Fatalf("latest %s import: %d %s", origin, w.Code, w.Body)
		}
	}
	if w := call("GET", first.Header().Get("Location"), "", "", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("receipt auth: %d", w.Code)
	}
	if w := call("GET", "/api/input/import/history", "", "", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("history auth: %d", w.Code)
	}

	releaseOnce.Do(func() { close(release) })
	waitImport(t, &a)
	finished := call("GET", first.Header().Get("Location"), "", "", true)
	var job catalog.ImportJob
	if err := json.Unmarshal(finished.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	if finished.Code != http.StatusOK || job.State != "imported" || job.Processed != 1 || job.AccountsAdded != 1 || job.FailedItems != 1 || len(job.Warnings) != 1 {
		t.Fatalf("mixed result: %#v", job)
	}
	terminal := call("POST", "/api/import", mixed, "request-1", true)
	if terminal.Code != http.StatusOK || terminal.Header().Get("Location") != first.Header().Get("Location") || calls.Load() != 3 {
		t.Fatalf("terminal retry: %d %s calls=%d", terminal.Code, terminal.Body, calls.Load())
	}
	newJob := call("POST", "/api/import", mixed, "", true)
	if newJob.Code != http.StatusAccepted || newJob.Header().Get("Location") == first.Header().Get("Location") {
		t.Fatalf("new submission: %d %s", newJob.Code, newJob.Body)
	}
	waitImport(t, &a)
	w := call("GET", "/api/input/import/history", "", "", true)
	var history catalog.ImportPage
	if err := json.Unmarshal(w.Body.Bytes(), &history); err != nil {
		t.Fatal(err)
	}
	if history.Total != 3 || len(history.Items) != 3 ||
		history.Items[0].AccountsExisting != 1 || history.Items[1].ID != autofeed.ID ||
		history.Items[1].Origin != "autofeed" || history.Items[2].ID != job.ID {
		t.Fatalf("unexpected history: %#v", history)
	}
	bad := call("POST", "/api/import", body("not a list URL"), "", true)
	if bad.Code != http.StatusAccepted {
		t.Fatalf("malformed import job: %d %s", bad.Code, bad.Body)
	}
	waitImport(t, &a)
	result := call("GET", bad.Header().Get("Location"), "", "", true)
	if err := json.Unmarshal(result.Body.Bytes(), &job); err != nil || job.State != "failed" || job.FailedItems != 1 || job.Processed != 0 {
		t.Fatalf("malformed result: %#v, %v", job, err)
	}
	if missing := call("GET", "/api/input/import/999999", "", "", true); missing.Code != http.StatusNotFound {
		t.Fatalf("missing receipt: %d %s", missing.Code, missing.Body)
	}
}

package admin

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
)

func TestMACSourcesViaListJob(t *testing.T) {
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const listing = "https://lists.example/fixture"
	const portalBase = "Portal: https://subscriber.example/c/\nMAC: 02:00:00:00:00:42"
	const playlist = "\nPlaylist URL: https://subscriber.example/account.m3u?ticket=sample"
	var list atomic.Value
	var downloads atomic.Int64
	var denied atomic.Bool
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Host {
		case "lists.example":
			body = list.Load().(string)
		case "subscriber.example":
			ticket := r.URL.Query().Get("ticket")
			if r.URL.Path != "/account.m3u" || (ticket != "sample" && ticket != "renewed") {
				t.Error("unexpected subscriber endpoint")
			}
			downloads.Add(1)
			if denied.Load() && ticket == "sample" {
				return &http.Response{StatusCode: 403, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			body = "#EXTM3U x-tvg-url=\"https://guide.example/current.xml\"\n#EXTINF:-1 tvg-id=\"one\",One\nhttps://media.example/one.ts"
			if ticket == "renewed" {
				body = strings.Replace(body, "current.xml", "renewed.xml", 1)
			}
		default:
			t.Error("unexpected destination")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	a := API{Store: store, Client: client, PortalBudget: budget.New(3, 2).Reserve, PortalWork: &PortalWork{}}
	mux := http.NewServeMux()
	a.Register(mux, func(h http.HandlerFunc) http.HandlerFunc { return h })
	submit := func(body string) (string, string) {
		t.Helper()
		list.Store(body)
		b, _ := json.Marshal(map[string]any{"text": base64.StdEncoding.EncodeToString([]byte(listing)), "authorised": true})
		req := httptest.NewRequest("POST", "/api/import", strings.NewReader(string(b)))
		req.Header.Set("X-Antennarr-Request", "1")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 202 {
			t.Fatalf("unexpected status %d", w.Code)
		}
		deadline := time.Now().Add(3 * time.Second)
		for a.importing.Load() && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if a.importing.Load() {
			t.Fatal("import did not finish")
		}
		var state, summary string
		if err := store.DB.QueryRow("SELECT state,summary FROM import_jobs ORDER BY id DESC LIMIT 1").Scan(&state, &summary); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(summary, "ticket=") || strings.Contains(summary, "02:00") || strings.Contains(summary, "subscriber.example") {
			t.Fatal("receipt disclosed credentials")
		}
		return state, summary
	}
	if state, summary := submit(portalBase); state != "imported" || !strings.Contains(summary, "Supply an operator playlist") {
		t.Fatal(state, summary)
	}
	page, err := store.InputPage("", 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].State != "needs_playlist" || downloads.Load() != 0 {
		t.Fatal("incomplete device was contacted or missing")
	}
	id := page.Items[0].ID
	setup, err := store.SetupProgress()
	if err != nil || setup.HasSources {
		t.Fatal("pending device unlocked setup")
	}
	if state, summary := submit(portalBase + playlist); state != "imported" || !strings.Contains(summary, `"accounts_existing":1`) {
		t.Fatal(state, summary)
	}
	if state, summary := submit(portalBase); state != "imported" || strings.Contains(summary, "Supply an operator playlist") {
		t.Fatal(state, summary)
	}
	page, err = store.InputPage("", 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != id || page.Items[0].State == "needs_playlist" || page.Items[0].Streams != 1 || downloads.Load() != 1 {
		t.Fatal("upgraded account lost identity or catalogue")
	}
	saved, err := store.PortalAccount(id)
	if err != nil || saved.XMLTV() != "https://guide.example/current.xml" || saved.PlaylistURL == "" {
		t.Fatal("reimport lost guide or subscriber export")
	}
	setup, err = store.SetupProgress()
	if err != nil || !setup.HasSources {
		t.Fatal("playable device did not unlock setup")
	}
	denied.Store(true)
	if state, summary := submit(portalBase + playlist); state != "failed" || !strings.Contains(summary, "denied access") {
		t.Fatal(state, summary)
	}
	saved, err = store.PortalAccount(id)
	if err != nil || saved.XMLTV() != "https://guide.example/current.xml" {
		t.Fatal("failed replacement removed working guide")
	}
	renewed := strings.Replace(playlist, "ticket=sample", "ticket=renewed", 1)
	if state, summary := submit(portalBase + renewed); state != "imported" || !strings.Contains(summary, `"accounts_existing":1`) {
		t.Fatal(state, summary)
	}
	saved, err = store.PortalAccount(id)
	if err != nil || saved.XMLTV() != "https://guide.example/renewed.xml" || !strings.HasSuffix(saved.PlaylistURL, "ticket=renewed") {
		t.Fatal("renewal did not replace the export and its guide on the existing account")
	}
	page, err = store.InputPage("", 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != id || page.Items[0].Streams != 1 {
		t.Fatal("renewal duplicated the account or its station")
	}
	if _, err = store.DB.Exec("UPDATE accounts SET state='manually_blocked' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	before := downloads.Load()
	if state, summary := submit(portalBase + playlist); state != "failed" || !strings.Contains(summary, "blocked") || downloads.Load() != before {
		t.Fatal("blocked account contacted", state, summary)
	}
}

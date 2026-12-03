package tuner

import (
	"antennarr/internal/activity"
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"antennarr/internal/engine"
	"antennarr/internal/stream"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fleetFixture(t *testing.T) (*Fleet, catalog.Profile) {
	t.Helper()
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	p, err := store.AddProfilePreset("uk-london")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.ReplaceProfileChannels(p.ID, ""); err != nil {
		t.Fatal(err)
	}
	for _, c := range []catalog.Channel{{ID: "us-test", ProfileID: "primary", Number: "101", Name: "US fixture", Region: "US", Enabled: true}, {ID: "uk-test", ProfileID: p.ID, Number: "101", Name: "UK fixture", Region: "GB", Enabled: true}} {
		if _, err = store.SaveChannel(c); err != nil {
			t.Fatal(err)
		}
	}
	p.Enabled = true
	if p, err = store.SaveProfile(p); err != nil {
		t.Fatal(err)
	}
	ports, _ := config.ParseTunerPorts("")
	return &Fleet{Store: store, Template: testServer(t), Ports: ports}, p
}
func TestFleetDistinctDevicesAndScopedLineups(t *testing.T) {
	f, p := fleetFixture(t)
	devices := []map[string]any{}
	for offset := 0; offset < 2; offset++ {
		w := httptest.NewRecorder()
		f.Handler(offset).ServeHTTP(w, httptest.NewRequest("GET", "/discover.json", nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var d map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		devices = append(devices, d)
		w = httptest.NewRecorder()
		f.Handler(offset).ServeHTTP(w, httptest.NewRequest("GET", "/lineup.json", nil))
		var rows []map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 {
			t.Fatal(w.Body.String(), err)
		}
		want := "US fixture"
		base := "http://172.17.0.8:9192"
		if offset == 1 {
			want = "UK fixture"
			base = "http://172.17.0.8:9200"
		}
		if rows[0]["GuideName"] != want || rows[0]["URL"] != base+"/auto/v101" {
			t.Fatal(rows)
		}
		for _, path := range []string{"/admin", "/api/profiles", "/api/status"} {
			w = httptest.NewRecorder()
			f.Handler(offset).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			if w.Code != 404 {
				t.Fatalf("extra tuner exposed administration: %d %s", w.Code, path)
			}
		}
	}
	if devices[0]["DeviceID"] == devices[1]["DeviceID"] || devices[0]["BaseURL"] == devices[1]["BaseURL"] {
		t.Fatal(devices)
	}
	if devices[1]["FriendlyName"] != "UK - London" {
		t.Fatal(devices)
	}
	p.Enabled = false
	f.Store.SaveProfile(p)
	w := httptest.NewRecorder()
	f.Handler(1).ServeHTTP(w, httptest.NewRequest("GET", "/auto/v101", nil))
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	if err := f.Store.DeleteProfile(p.ID); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	f.Handler(1).ServeHTTP(w, httptest.NewRequest("GET", "/discover.json", nil))
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
	next, err := f.Store.AddProfilePreset("uk-london")
	if err != nil || next.PortOffset != p.PortOffset || next.DeviceID == p.DeviceID {
		t.Fatal(next, err)
	}
	next.Enabled = true
	if _, err = f.Store.SaveProfile(next); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	f.Handler(p.PortOffset).ServeHTTP(w, httptest.NewRequest("GET", "/discover.json", nil))
	var replacement struct{ DeviceID string }
	if err := json.Unmarshal(w.Body.Bytes(), &replacement); err != nil || w.Code != 200 || replacement.DeviceID != strings.ToUpper(next.DeviceID) {
		t.Fatal("freed listener did not serve the replacement device", w.Code, replacement, err)
	}
}

func TestFleetSharesSameChannelButSeparatesMarketsAndGlobalLimit(t *testing.T) {
	f, p := fleetFixture(t)
	f.Template.Streams.Close()
	var mu sync.Mutex
	starts := map[string]int{}
	manager := stream.New(3, time.Millisecond, func(ctx context.Context, id string, emit func([]byte)) error {
		mu.Lock()
		starts[id]++
		mu.Unlock()
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				emit(make([]byte, 1316))
			}
		}
	})
	defer manager.Close()
	f.Template.Streams = manager
	us := httptest.NewServer(f.Handler(0))
	defer us.Close()
	uk := httptest.NewServer(f.Handler(1))
	defer uk.Close()
	var clients []*http.Response
	defer func() {
		for _, r := range clients {
			r.Body.Close()
		}
	}()
	// A Plex viewer and a Jellyfin viewer of the same channel share the engine.
	list, err := http.Get(us.URL + "/playlist.m3u")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(list.Body)
	list.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	_, path, ok := strings.Cut(string(body), "/stream/")
	if !ok {
		t.Fatal("missing Jellyfin URL", string(body))
	}
	for _, address := range []string{us.URL + "/auto/v101", us.URL + "/stream/" + strings.TrimSpace(path), uk.URL + "/auto/v101"} {
		r, err := http.Get(address)
		if err != nil || r.StatusCode != 200 {
			t.Fatal(r, err)
		}
		clients = append(clients, r)
		b := make([]byte, 1316)
		if _, err = io.ReadFull(r.Body, b); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	actual := map[string]int{}
	for k, v := range starts {
		actual[k] = v
	}
	mu.Unlock()
	if !reflect.DeepEqual(actual, map[string]int{"us-test": 1, "uk-test": 1}) {
		t.Fatal(actual)
	}
	r, err := http.Get(uk.URL + "/auto/v101")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 503 {
		t.Fatal("global viewer cap bypassed", r.StatusCode)
	}
	// Disabling blocks new sessions without tearing down accepted playback.
	p.Enabled = false
	if _, err = f.Store.SaveProfile(p); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1316)
	if _, err = io.ReadFull(clients[2].Body, b); err != nil {
		t.Fatal("disabled tuner interrupted existing viewer", err)
	}
}

// Hold the new upstream in preparation while other viewers request the channel.
type waitingCatalogue struct {
	*catalog.Store
	release chan struct{}
}

func (c waitingCatalogue) Prepare(ctx context.Context, _ string) {
	select {
	case <-ctx.Done():
	case <-c.release:
	}
}

func TestTunePreemptsOnlyForNewUpstream(t *testing.T) {
	f, _ := fleetFixture(t)
	sources := waitingCatalogue{f.Store, make(chan struct{})}
	var preemptions atomic.Int32
	eng := &engine.Engine{Catalogue: sources, Activity: activity.New(), Preempt: func() { preemptions.Add(1) }}
	m := stream.New(2, 0, eng.Run)
	t.Cleanup(m.Close)
	f.Template.Streams = m
	handler := f.Handler(0)
	release := sync.OnceFunc(func() { close(sources.release) })
	t.Cleanup(release)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tune := func() int {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/auto/v101", nil))
		return w.Code
	}
	done := make(chan int, 2)
	for viewers := 1; viewers <= 2; viewers++ {
		go func() { done <- tune() }()
		for m.Status().Viewers != viewers || preemptions.Load() == 0 {
			select {
			case <-ctx.Done():
				t.Fatalf("expected %d admitted viewers, got %+v", viewers, m.Status())
			case <-time.After(time.Millisecond):
			}
		}
		if got := preemptions.Load(); got != 1 {
			t.Errorf("%d viewers on one upstream interrupted background work %d times", viewers, got)
		}
	}
	if code := tune(); code != http.StatusServiceUnavailable || preemptions.Load() != 1 {
		t.Fatalf("viewer limit: HTTP %d, preemptions %d", code, preemptions.Load())
	}
	release()
	for range 2 {
		if code := <-done; code != http.StatusBadGateway {
			t.Fatalf("accepted viewer with empty test catalogue: HTTP %d", code)
		}
	}
}

func TestFleetWithNoTunersKeepsAdministrationAvailable(t *testing.T) {
	f, london := fleetFixture(t)
	for _, id := range []string{"primary", london.ID} {
		if err := f.Store.DeleteProfile(id); err != nil {
			t.Fatal(err)
		}
	}
	for _, offset := range []int{0, london.PortOffset} {
		w := httptest.NewRecorder()
		f.Handler(offset).ServeHTTP(w, httptest.NewRequest("GET", "/discover.json", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("removed listener %d returned %d", offset, w.Code)
		}
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/status", nil)
	req.SetBasicAuth("admin", f.Template.Password)
	f.PrimaryHandler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("admin status returned %d", w.Code)
	}
}

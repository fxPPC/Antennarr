package engine

import (
	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/ingest"
	"antennarr/internal/media"
	"antennarr/internal/stream"
	"antennarr/internal/transfer"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fixtureCatalogue struct {
	mu         sync.Mutex
	events     int
	results    int
	candidates []catalog.Candidate
}

func (c *fixtureCatalogue) Candidates(_ string, _ bool) ([]catalog.Candidate, error) {
	return c.candidates, nil
}
func (c *fixtureCatalogue) Record(_ int64, _ catalog.Result) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.results++
	return nil
}
func (c *fixtureCatalogue) Event(_, _ string, _ int64, _ string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events++
}

type fixtureTransport struct {
	target    *url.URL
	transport http.RoundTripper
}

func (f fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	u := *r.URL
	u.Scheme = f.target.Scheme
	u.Host = f.target.Host
	clone.URL = &u
	return f.transport.RoundTrip(clone)
}
func TestLiveGhostPromotionAndReplenishment(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated fixtures and ffmpeg")
	}
	binary, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Fatal(e)
	}
	// Race both incompatible formats by default. The environment switch is
	// useful for isolating a single decoder when diagnosing a failure.
	incompatible := map[string]string{"/3": "mpeg2", "/4": "hevc576"}
	switch os.Getenv("ANTENNARR_TEST_GHOST_CODEC") {
	case "":
	case "mpeg2":
		delete(incompatible, "/4")
	case "hevc":
		delete(incompatible, "/3")
	default:
		t.Fatal("unsupported test codec")
	}
	faultMode := os.Getenv("ANTENNARR_TEST_FAULT")
	var active, peak atomic.Int32
	var faultAt atomic.Int64
	var checkedMPEG2, checkedHEVC atomic.Bool
	codecsChecked := make(chan struct{})
	var codecOnce sync.Once
	primaryReady, standbyReady, drop := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var primaryOnce, standbyOnce, dropOnce sync.Once
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/account/catalogue" {
			w.Header().Set("Content-Type", "audio/x-mpegurl")
			fmt.Fprintln(w, "#EXTM3U\n#EXTINF:0 tvg-id=\"fixture\",Fixture TV\nhttp://authorised-fixture.example/1")
			return
		}
		n := active.Add(1)
		defer active.Add(-1)
		for {
			old := peak.Load()
			if old >= n || peak.CompareAndSwap(old, n) {
				break
			}
		}
		id := r.URL.Path
		if id == "/live/subscriber/fixture/2.ts" {
			id = "/2"
		}
		// Establish the intended source roles regardless of CPU speed or codec probe time.
		var gate <-chan struct{}
		if id == "/2" || incompatible[id] != "" {
			gate = primaryReady
		} else if id != "/1" {
			gate = standbyReady
		}
		if gate != nil {
			select {
			case <-r.Context().Done():
				return
			case <-gate:
			}
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		if (id == "/1" && faultMode != "ghost") || (id == "/2" && faultMode == "ghost") {
			go func() {
				select {
				case <-ctx.Done():
				case <-drop:
					faultAt.CompareAndSwap(0, time.Now().UnixNano())
					if faultMode != "stall" {
						cancel()
					}
				}
			}()
		}
		fixture := "720"
		if id == "/2" {
			fixture = "480"
		} else if incompatible[id] != "" {
			fixture = incompatible[id]
		}
		w.Header().Set("Content-Type", "video/mp2t")
		_ = stream.FixtureRunner(binary, dir)(ctx, fixture, func(b []byte) {
			if id == "/1" && faultMode == "stall" && faultAt.Load() > 0 {
				return
			}
			if _, e := w.Write(b); e != nil {
				cancel()
				return
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		})
	}))
	defer source.Close()
	target, _ := url.Parse(source.URL)
	client := &http.Client{Transport: fixtureTransport{target, http.DefaultTransport}}
	upstream := transfer.New()
	liveClient := *client
	liveClient.Transport = upstream.Transport(client.Transport, transfer.LiveCandidate)
	g, e := media.NewGateway(&liveClient)
	if e != nil {
		t.Fatal(e)
	}
	defer g.Close()
	cat := &fixtureCatalogue{}
	for i := 1; i <= 5; i++ {
		cat.candidates = append(cat.candidates, catalog.Candidate{StreamID: int64(i), AccountID: int64(i), Provider: fmt.Sprint(i), Limit: 1, URL: fmt.Sprintf("http://authorised-fixture.example/%d", i)})
	}
	// Exercise subscriber-URL renewal and a switch to an Xtream feed through
	// the release media gateway and the existing single-slot account budget.
	store, err := catalog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ch, err := store.SaveChannel(catalog.Channel{Number: "1", Name: "Fixture TV", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	account := ingest.PortalAccount{PortalURL: "https://authorised-fixture.example", MAC: "02:00:00:00:00:01", PlaylistURL: "https://authorised-fixture.example/account/catalogue"}
	channels, err := account.Channels(context.Background(), client)
	if err != nil || len(channels) != 1 {
		t.Fatal("portal export", channels, err)
	}
	if _, err = store.SavePortalCatalogue(account, channels); err != nil {
		t.Fatal(err)
	}
	portal, err := store.Candidates(ch, false)
	if err != nil || len(portal) != 1 {
		t.Fatal("portal candidate", portal, err)
	}
	cat.candidates[0] = portal[0]
	xtream, err := ingest.FromURL("http://authorised-fixture.example/live/subscriber/fixture/2.ts", "Fixture TV", "fixture")
	if err != nil || xtream.Kind != "xtream" {
		t.Fatal("Xtream candidate", err)
	}
	cat.candidates[1].URL = xtream.URL
	limits := budget.New(10, 5)
	eng := &Engine{Catalogue: cat, Budget: limits, Binary: binary, Copy: func(ctx context.Context, u string, emit func([]byte)) error {
		resolved, err := store.ResolvePortalStream(ctx, client, u)
		if err != nil {
			return err
		}
		return g.Copy(ctx, binary, resolved, emit)
	}, Inspect: func(ctx context.Context, b []byte) (media.Info, error) {
		info, err := media.Inspect(ctx, binary, b)
		if err != nil {
			return info, err
		}
		switch info.Codec {
		case "hevc":
			checkedHEVC.Store(true)
		case "mpeg2video":
			checkedMPEG2.Store(true)
		case "h264":
			if info.Height == 480 {
				// Force the mismatches to reach the real engine first, even
				// when the compatible candidate finishes decoding faster.
				select {
				case <-codecsChecked:
				case <-ctx.Done():
					return media.Info{}, ctx.Err()
				}
			}
		}
		return info, nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	out := filepath.Join(t.TempDir(), "failover.ts")
	file, e := os.Create(out)
	if e != nil {
		t.Fatal(e)
	}
	defer file.Close()
	var outputMu sync.Mutex
	var packets atomic.Int64
	var lastOutput time.Time
	var maxGap time.Duration
	done := make(chan error, 1)
	go func() {
		done <- eng.Run(ctx, "test", func(b []byte) {
			outputMu.Lock()
			now := time.Now()
			if !lastOutput.IsZero() && now.Sub(lastOutput) > maxGap {
				maxGap = now.Sub(lastOutput)
			}
			lastOutput = now
			file.Write(b)
			outputMu.Unlock()
			packets.Add(int64(len(b) / 188))
		})
	}()
	deadline := time.Now().Add(38 * time.Second)
	passed := false
	var initialPrimary int64
	ghostWasReady := false
	var switchedAt time.Time
	for time.Now().Before(deadline) {
		statuses := eng.Status()
		if len(statuses) > 0 {
			st := statuses[0]
			if initialPrimary == 0 && st.Primary != 0 {
				initialPrimary = st.Primary
			}
			if st.Primary == 1 {
				primaryOnce.Do(func() { close(primaryReady) })
			}
			if st.CodecSkips >= len(incompatible) {
				codecOnce.Do(func() { close(codecsChecked) })
			}
			if st.Ghost != 0 && st.GhostCodec != "h264" {
				cancel()
				<-done
				t.Fatalf("incompatible standby admitted: %+v", st)
			}
			if st.Ghost == 2 {
				standbyOnce.Do(func() { close(standbyReady) })
				if st.Primary == 1 && packets.Load() >= 1000 {
					dropOnce.Do(func() { close(drop) })
				}
				ghostWasReady = true
			}
			valid := st.Failovers > 0 && st.Primary == 2 && st.Ghost != 0 && st.Ghost != 1
			if faultMode == "ghost" {
				valid = ghostWasReady && st.Primary == 1 && st.Ghost >= 3 && st.Failovers == 0
			}
			if valid {
				switchedAt = time.Now()
				passed = true
				break
			}
		}
		select {
		case err := <-done:
			t.Fatalf("engine exited early: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !passed {
		t.Logf("status before stopping failed test: %+v", eng.Status())
		cancel()
		<-done
		t.Fatalf("no successful ghost promotion/replenishment; status=%+v peak=%d", eng.Status(), peak.Load())
	}
	if initialPrimary != 1 {
		t.Errorf("first responsive source not selected: %d", initialPrimary)
	}
	if checkedMPEG2.Load() != (incompatible["/3"] != "") || checkedHEVC.Load() != (incompatible["/4"] != "") {
		t.Errorf("missing real incompatible video check: MPEG-2=%t HEVC=%t", checkedMPEG2.Load(), checkedHEVC.Load())
	}
	if peak.Load() != 5 {
		t.Errorf("startup race peak=%d", peak.Load())
	}
	postSwitchOffset := packets.Load() * 188
	time.Sleep(3 * time.Second)
	if faultMode != "ghost" {
		states := eng.Status()
		if len(states) != 1 || states[0].MeasuredSwitches == 0 || states[0].FirstOutputMS <= 0 || states[0].SwitchGapMS > 5000 {
			t.Errorf("missing output or excessive switch gap: %+v", states)
		} else {
			v := states[0].LastHandoff
			if v == nil || v.Trigger == "" || v.LastVideoAgeMS < 0 || v.DecisionToPromoteMS < 0 || v.PromoteToSubmitMS < 0 || v.SubmitToNextWriteMS < 0 || v.OutputGapMS != states[0].SwitchGapMS {
				t.Errorf("missing source-to-output phases: %+v", v)
			}
			t.Logf("first output %d ms, last handoff %+v", states[0].FirstOutputMS, v)
		}
	}
	cancel()
	<-done
	outputMu.Lock()
	file.Close()
	outputMu.Unlock()
	reads := upstream.Snapshot().BodyBytes
	for _, bucket := range []string{"live_candidate", "live_primary", "live_standby"} {
		if reads[bucket] == 0 {
			t.Errorf("no upstream bytes attributed to %s: %v", bucket, reads)
		}
	}
	if limits.Snapshot().Total != 0 {
		t.Fatal("upstream reservations leaked")
	}
	if packets.Load() < 1000 {
		t.Fatal("no meaningful output")
	}
	// Decode fresh bytes after the switch. Distinct fixture heights identify the source.
	captured, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	wantHeight := 480
	if faultMode == "ghost" {
		wantHeight = 720
	}
	info, err := media.Inspect(context.Background(), binary, captured[postSwitchOffset:])
	if err != nil || info.Codec != "h264" || info.Height != wantHeight || info.AudioCodec != "aac" {
		t.Fatalf("post-fault output: %+v, want height %d and AAC: %v", info, wantHeight, err)
	}
	t.Logf("post-fault capture decoded: %s %dx%d and %s", info.Codec, info.Width, info.Height, info.AudioCodec)
	checkContinuousHandoff(t, binary, out, wantHeight)
	t.Logf("maximum output gap=%s; fault-to-ready-pair=%s", maxGap, switchedAt.Sub(time.Unix(0, faultAt.Load())))
	t.Logf("ghost promotion/replenishment observed at %s; packet count=%d; incompatible formats checked=%d", switchedAt.Format(time.RFC3339), packets.Load(), len(incompatible))
	if dest := os.Getenv("ANTENNARR_TEST_CAPTURE"); dest != "" {
		b, _ := os.ReadFile(out)
		if e = os.WriteFile(dest, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
}

type multiCatalogue struct{ fixtureCatalogue }

func (c *multiCatalogue) Candidates(channel string, _ bool) ([]catalog.Candidate, error) {
	base := int64(100)
	if channel == "two" {
		base = 200
	}
	if channel == "three" {
		base = 300
	}
	out := []catalog.Candidate{}
	for i := int64(1); i <= 5; i++ {
		out = append(out, catalog.Candidate{StreamID: base + i, AccountID: base + i, Provider: channel, Limit: 1, URL: "720"})
	}
	return out, nil
}
func TestThreeChannelsRespectGlobalRaceBudget(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated fixtures")
	}
	binary, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Fatal(e)
	}
	limits := budget.New(10, 5)
	cat := &multiCatalogue{}
	eng := &Engine{Catalogue: cat, Budget: limits, Binary: binary, Copy: func(ctx context.Context, fixture string, emit func([]byte)) error {
		return stream.FixtureRunner(binary, dir)(ctx, fixture, emit)
	}, Inspect: func(ctx context.Context, b []byte) (media.Info, error) { return media.Inspect(ctx, binary, b) }}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var bytes atomic.Int64
	for _, name := range []string{"one", "two", "three"} {
		wg.Add(1)
		go func(name string) { defer wg.Done(); eng.Run(ctx, name, func(b []byte) { bytes.Add(int64(len(b))) }) }(name)
	}
	ready := false
	peak := 0
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		n := limits.Snapshot().Total
		if n > peak {
			peak = n
		}
		if n > 10 {
			t.Error("global connection budget exceeded")
		}
		status := eng.Status()
		count := 0
		for _, st := range status {
			if st.Primary != 0 && st.Ghost != 0 {
				count++
			}
		}
		if count == 3 && bytes.Load() > 10000 {
			ready = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	wg.Wait()
	if !ready {
		t.Fatal("three primary/ghost pairs not established")
	}
	if limits.Snapshot().Total != 0 {
		t.Fatal("connection leak")
	}
	t.Logf("three concurrent pairs established; peak connections=%d; output bytes=%d", peak, bytes.Load())
}

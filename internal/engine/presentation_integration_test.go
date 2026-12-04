package engine

import (
	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/media"
	"antennarr/internal/stream"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// The normal gateway, clock analyser, decoder check, and output mux must recognise
// a change in an established feed without mistaking normal B-picture reordering for damage.
func TestLivePresentationFaultPromotesDecodableStandby(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated media fixtures")
	}
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	primaryDir := t.TempDir()
	bframes, err := os.ReadFile(filepath.Join(dir, "bframes.ts"))
	if err != nil {
		t.Fatal(err)
	}
	// FixtureRunner already loops and paces the input. Give its primary slot
	// the 180p B-picture fixture; the independent standby actually decodes at 480p.
	if err := os.WriteFile(filepath.Join(primaryDir, "720.ts"), bframes, 0600); err != nil {
		t.Fatal(err)
	}

	allowStandby := make(chan struct{})
	var fault atomic.Bool
	var affected atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixtureDir, fixture := primaryDir, "720"
		switch r.URL.Path {
		case "/primary":
		case "/standby":
			select {
			case <-allowStandby:
			case <-r.Context().Done():
				return
			}
			fixtureDir, fixture = dir, "480"
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp2t")
		flusher := w.(http.Flusher)
		frame := 0
		_ = stream.FixtureRunner(binary, fixtureDir)(r.Context(), fixture, func(b []byte) {
			if fixture == "720" && fault.Load() {
				affected.Add(int64(damagePresentationTimes(b, &frame)))
			}
			if _, err := w.Write(b); err == nil {
				flusher.Flush()
			}
		})
	}))
	defer server.Close()
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	gateway, err := media.NewGateway(&http.Client{Transport: fixtureTransport{target, http.DefaultTransport}})
	if err != nil {
		t.Fatal(err)
	}
	defer gateway.Close()
	cat := &clockCatalogue{fixtureCatalogue: fixtureCatalogue{candidates: []catalog.Candidate{
		{StreamID: 1, AccountID: 1, Limit: 1, URL: "http://fixture.example/primary"},
		{StreamID: 2, AccountID: 2, Limit: 1, URL: "http://fixture.example/standby"},
	}}, strikes: make(chan catalog.Result, 8), reasons: make(chan string, 8)}
	engine := &Engine{Catalogue: cat, Budget: budget.New(4, 4), RaceSize: 2, Binary: binary,
		Copy: func(ctx context.Context, raw string, emit func([]byte)) error {
			return gateway.Copy(ctx, binary, raw, emit)
		},
		Inspect: func(ctx context.Context, b []byte) (media.Info, error) { return media.Inspect(ctx, binary, b) },
	}
	ctx, stop := context.WithTimeout(context.Background(), 65*time.Second)
	var capture bytes.Buffer
	var written atomic.Int64
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = engine.Run(ctx, "presentation", func(b []byte) {
			capture.Write(b)
			written.Add(int64(len(b)))
		})
	}()
	defer func() { stop(); <-done; engine.FlushMetrics(context.Background()) }()

	wait := func(label string, timeout time.Duration, matches func(Status) bool) Status {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			rows := engine.Status()
			if len(rows) == 1 && matches(rows[0]) {
				return rows[0]
			}
			select {
			case <-done:
				t.Fatalf("tuner closed while waiting for %s", label)
			case <-time.After(100 * time.Millisecond):
			}
		}
		t.Fatalf("timed out waiting for %s; changed %d PTS fields; status %+v", label, affected.Load(), engine.Status())
		return Status{}
	}
	wait("B-picture primary", 12*time.Second, func(s Status) bool { return s.Primary == 1 && written.Load() > 0 })
	close(allowStandby)
	wait("ready standby", 12*time.Second, func(s Status) bool { return s.Primary == 1 && s.Ghost == 2 })
	healthyUntil := time.Now().Add(11 * time.Second)
	wait("healthy reordered playback", 13*time.Second, func(s Status) bool {
		if s.Primary != 1 || s.Ghost != 2 || s.Failovers != 0 || s.OutputRestarts != 0 {
			t.Fatalf("valid B pictures disrupted playback: %+v", s)
		}
		return time.Now().After(healthyUntil)
	})

	fault.Store(true)
	wait("presentation-fault failover", 30*time.Second, func(s Status) bool { return s.Primary == 2 && s.Failovers == 1 })
	atSwitch, promoted := written.Load(), time.Now()
	recovered := wait("continuing standby pictures", 6*time.Second, func(s Status) bool {
		return s.Primary == 2 && time.Since(promoted) > 2*time.Second && written.Load()-atSwitch >= 128<<10
	})
	if affected.Load() < 3 || recovered.OutputRestarts != 0 || recovered.Failovers != 1 {
		t.Fatalf("wrong recovery state after %d damaged timestamps: %+v", affected.Load(), recovered)
	}
	stop()
	<-done
	engine.FlushMetrics(context.Background())
	if cat.rejected.Load() != 1 || len(cat.strikes) != 1 {
		t.Fatalf("wrong source rejection: id=%d strikes=%d", cat.rejected.Load(), len(cat.strikes))
	}
	if result := <-cat.strikes; result.Reason != "video presentation timestamps repeatedly move backwards" || result.Stalls != 0 {
		t.Fatalf("wrong failure classification: %+v", result)
	}
	assertPresentationRecovery(t, media.ProbeBinary(binary), capture.Bytes())
}

// All payload, DTS, and audio bytes stay intact. Setting bit 14 in an explicit
// video PTS delays selected pictures by 16,384 / 90,000 s (182 ms). A later
// picture keeps its original PTS, exposing a backwards step in display order.
func damagePresentationTimes(data []byte, frame *int) int {
	changed := 0
	for i := 0; i+188 <= len(data); i += 188 {
		p := data[i : i+188]
		if p[0] != 0x47 || p[1]&0x5f != 0x41 || p[2] != 0 || p[3]&0x10 == 0 {
			continue
		}
		off := 4
		if p[3]&0x20 != 0 {
			off += 1 + int(p[4])
		}
		if off+19 > len(p) || !bytes.Equal(p[off:off+3], []byte{0, 0, 1}) || p[off+7]&0xc0 != 0xc0 || p[off+8] < 10 {
			continue
		}
		*frame++
		if *frame%5 == 0 && p[off+12]&0x80 == 0 {
			p[off+12] |= 0x80
			changed++
		}
	}
	return changed
}

func assertPresentationRecovery(t *testing.T, probe string, data []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probe, "-v", "error", "-threads", "1",
		"-show_frames", "-show_entries", "frame=media_type,height,pts,nb_samples:frame_side_data=", "-of", "json", "-f", "mpegts", "-i", "pipe:0")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Frames []struct {
			Kind    string `json:"media_type"`
			Height  int
			PTS     *int64
			Samples int `json:"nb_samples"`
		}
	}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatal(err)
	}
	var primary, standby, audio int
	var peakPrimary, firstStandby, lastVideo, lastAudio, audioDuration int64
	for _, frame := range result.Frames {
		if frame.Kind != "video" {
			continue
		}
		if frame.PTS == nil {
			t.Fatal("decoded video has no presentation timestamp")
		}
		stamp := *frame.PTS
		switch frame.Height {
		case 180:
			if standby != 0 {
				t.Fatal("retired primary reappeared")
			}
			if primary == 0 || stamp > peakPrimary {
				peakPrimary = stamp
			}
			primary++
		case 480:
			if standby == 0 {
				firstStandby = stamp
				lastVideo = peakPrimary
			}
			if stamp <= lastVideo || stamp-lastVideo > 2*90000 {
				t.Fatalf("discontinuous standby picture: %d -> %d", lastVideo, stamp)
			}
			lastVideo = stamp
			standby++
		}
	}
	// The shared MPEG-TS has a 90 kHz clock. At 48 kHz an AAC sample frame
	// occupies 1,920 ticks; adjacent decoded frames must not overlap.
	for _, frame := range result.Frames {
		if frame.Kind != "audio" || frame.PTS == nil || *frame.PTS < firstStandby {
			continue
		}
		stamp := *frame.PTS
		if audio > 0 && (stamp-lastAudio+1 < audioDuration || stamp-lastAudio > 2*90000) {
			t.Fatalf("discontinuous standby audio: %d -> %d", lastAudio, stamp)
		}
		lastAudio = stamp
		audioDuration = int64(frame.Samples) * 90000 / 48000
		audio++
	}
	if primary < 60 || standby < 15 || audio < 20 {
		t.Fatalf("insufficient decoded primary video / standby video / standby audio frames: %d/%d/%d", primary, standby, audio)
	}
}

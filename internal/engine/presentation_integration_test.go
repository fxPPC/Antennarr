package engine

import (
	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/media"
	"antennarr/internal/stream"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
	src := t.TempDir()
	// The regular five-second loop would trigger the replay detector before
	// we damage a timestamp. Keep the B pictures and their original ordering
	// within closed GOPs while varying the order of the GOPs themselves.
	makeBFrameFixture(t, binary, dir, src)
	makeVariedFixture(t, binary, dir, src, "480")

	var fault atomic.Bool
	var affected atomic.Int64
	servePrimary := func(w http.ResponseWriter, r *http.Request) {
		flusher := w.(http.Flusher)
		frame := 0
		_ = stream.FixtureRunner(binary, src)(r.Context(), "720", func(b []byte) {
			if fault.Load() {
				affected.Add(int64(damagePresentationTimes(b, &frame)))
			}
			if _, err := w.Write(b); err == nil {
				flusher.Flush()
			}
		})
	}
	tuner := startVideoRecoveryTuner(t, binary, src, servePrimary, 65*time.Second)
	tuner.keepHealthy(t, 11*time.Second)
	fault.Store(true)
	tuner.checkRecovery(t, 30*time.Second, 180, "video presentation timestamps repeatedly move backwards")
	if affected.Load() < 3 {
		t.Fatalf("changed only %d PTS fields", affected.Load())
	}
}

func makeBFrameFixture(t *testing.T, binary, dir, dst string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	input := filepath.Join(dir, "bframes.ts")
	split := exec.CommandContext(ctx, binary, "-v", "error", "-i", input, "-map", "0:v:0", "-c", "copy",
		"-f", "segment", "-segment_time", "1", "-reset_timestamps", "1", "-segment_format", "mpegts", filepath.Join(dst, "gop-%d.ts"))
	if out, err := split.CombinedOutput(); err != nil {
		t.Fatalf("splitting B-picture fixture: %v: %s", err, out)
	}
	// Visit 40 distinct triples of the five closed 30-picture GOPs.
	var playlist bytes.Buffer
	i := 0
	for range 5 {
		for _, step := range []int{1, 1, 2, 1, 3, 1, 4, 4} {
			fmt.Fprintf(&playlist, "file gop-%d.ts\nduration 1.001\n", i)
			i = (i + step) % 5
		}
	}
	list := filepath.Join(dst, "input.ffconcat")
	if err := os.WriteFile(list, playlist.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	mux := exec.CommandContext(ctx, binary, "-v", "error", "-f", "concat", "-i", list, "-stream_loop", "8", "-t", "40.04", "-i", input,
		"-map", "0:v:0", "-map", "1:a:0", "-c", "copy", "-shortest", "-muxdelay", "0", "-f", "mpegts", filepath.Join(dst, "720.ts"))
	if out, err := mux.CombinedOutput(); err != nil {
		t.Fatalf("joining B-picture fixture: %v: %s", err, out)
	}
}

type videoRecoveryTuner struct {
	engine    *Engine
	catalogue *clockCatalogue
	binary    string
	capture   bytes.Buffer
	written   atomic.Int64
	stop      context.CancelFunc
	done      chan struct{}
}

// Video fault tests run through the normal source gateway, shared tuner,
// and FFmpeg output. The standby first opens after the primary is on air.
func startVideoRecoveryTuner(t *testing.T, binary, dir string, servePrimary http.HandlerFunc, limit time.Duration) *videoRecoveryTuner {
	t.Helper()
	allowStandby := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp2t")
		switch r.URL.Path {
		case "/primary":
			servePrimary(w, r)
		case "/standby":
			select {
			case <-allowStandby:
			case <-r.Context().Done():
				return
			}
			_ = stream.FixtureRunner(binary, dir)(r.Context(), "480", func(b []byte) {
				if _, err := w.Write(b); err == nil {
					w.(http.Flusher).Flush()
				}
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	gateway, err := media.NewGateway(&http.Client{Transport: fixtureTransport{target, http.DefaultTransport}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gateway.Close() })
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
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	r := &videoRecoveryTuner{engine: engine, catalogue: cat, binary: binary, stop: cancel, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		_ = engine.Run(ctx, "video-test", func(b []byte) { r.capture.Write(b); r.written.Add(int64(len(b))) })
	}()
	t.Cleanup(r.finish)
	r.wait(t, "primary", 12*time.Second, func(s Status) bool { return s.Primary == 1 && r.written.Load() > 0 })
	close(allowStandby)
	r.wait(t, "ready standby", 12*time.Second, func(s Status) bool { return s.Primary == 1 && s.Ghost == 2 })
	return r
}

func (r *videoRecoveryTuner) finish() {
	r.stop()
	<-r.done
	r.engine.FlushMetrics(context.Background())
}

func (r *videoRecoveryTuner) wait(t *testing.T, label string, limit time.Duration, matches func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		rows := r.engine.Status()
		if len(rows) == 1 && matches(rows[0]) {
			return rows[0]
		}
		select {
		case <-r.done:
			t.Fatalf("tuner closed while waiting for %s", label)
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Fatalf("timed out waiting for %s; status %+v", label, r.engine.Status())
	return Status{}
}

func (r *videoRecoveryTuner) keepHealthy(t *testing.T, duration time.Duration) {
	t.Helper()
	until := time.Now().Add(duration)
	r.wait(t, "healthy primary playback", duration+2*time.Second, func(s Status) bool {
		if s.Primary != 1 || s.Ghost != 2 || s.Failovers != 0 || s.OutputRestarts != 0 {
			t.Fatalf("healthy primary or isolated fault disrupted playback: %+v", s)
		}
		return time.Now().After(until)
	})
}

func (r *videoRecoveryTuner) checkRecovery(t *testing.T, limit time.Duration, height int, reason string) ([]byte, int) {
	t.Helper()
	r.wait(t, "source failover", limit, func(s Status) bool { return s.Primary == 2 && s.Failovers == 1 })
	switchBytes, promoted := r.written.Load(), time.Now()
	recovered := r.wait(t, "continuing standby", 6*time.Second, func(s Status) bool {
		return s.Primary == 2 && time.Since(promoted) > 3*time.Second && r.written.Load()-switchBytes >= 128<<10
	})
	if recovered.OutputRestarts != 0 || recovered.Failovers != 1 {
		t.Fatalf("wrong recovery state: %+v", recovered)
	}
	r.finish()
	if r.catalogue.rejected.Load() != 1 || len(r.catalogue.strikes) != 1 {
		t.Fatalf("wrong source rejection: id=%d strikes=%d", r.catalogue.rejected.Load(), len(r.catalogue.strikes))
	}
	if result := <-r.catalogue.strikes; result.Reason != reason || result.Stalls != 0 {
		t.Fatalf("wrong failure classification: %+v", result)
	}
	b := r.capture.Bytes()
	firstStandbyKey := assertPresentationRecovery(t, media.ProbeBinary(r.binary), b, height)
	return b, firstStandbyKey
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

func assertPresentationRecovery(t *testing.T, probe string, data []byte, primaryHeight int) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probe, "-v", "error", "-threads", "1",
		"-show_frames", "-show_entries", "frame=media_type,height,pts,nb_samples,key_frame,pkt_pos:frame_side_data=", "-of", "json", "-f", "mpegts", "-i", "pipe:0")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Frames []struct {
			Kind     string `json:"media_type"`
			Height   int
			PTS      *int64
			Samples  int    `json:"nb_samples"`
			Key      int    `json:"key_frame"`
			Position string `json:"pkt_pos"`
		}
	}
	if err := json.Unmarshal(out, &result); err != nil {
		t.Fatal(err)
	}
	firstStandbyKey := -1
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
		case primaryHeight:
			if standby != 0 {
				t.Fatal("retired primary reappeared")
			}
			if primary == 0 || stamp > peakPrimary {
				peakPrimary = stamp
			}
			primary++
		case 480:
			if frame.Key == 1 && firstStandbyKey < 0 {
				if pos, err := strconv.Atoi(frame.Position); err == nil && pos >= 0 && pos%188 == 0 && pos+188 <= len(data) {
					firstStandbyKey = pos
				}
			}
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
	if firstStandbyKey < 0 {
		t.Fatal("missing byte offset for decoded standby key picture")
	}
	return firstStandbyKey
}

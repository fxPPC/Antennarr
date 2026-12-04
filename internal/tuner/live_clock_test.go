package tuner

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"antennarr/internal/engine"
	"antennarr/internal/media"
	"antennarr/internal/stream"
)

type clockSources struct {
	bad atomic.Int64
}

func (s *clockSources) Candidates(string, bool) ([]catalog.Candidate, error) {
	var out []catalog.Candidate
	for _, c := range []catalog.Candidate{
		{StreamID: 1, AccountID: 1, Provider: "primary", Limit: 1, URL: "https://fixture.example/primary"},
		{StreamID: 2, AccountID: 2, Provider: "backup", Limit: 1, URL: "https://fixture.example/backup"},
	} {
		if s.bad.Load() != c.StreamID {
			out = append(out, c)
		}
	}
	return out, nil
}
func (s *clockSources) Record(id int64, r catalog.Result) error {
	if !r.Success && r.Reason == "source media clock drift" {
		s.bad.Store(id)
	}
	return nil
}
func (*clockSources) Event(string, string, int64, string) {}

type clockHTTP map[string][]byte

func (c clockHTTP) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/backup" {
		select {
		case <-time.After(850 * time.Millisecond):
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(c[r.URL.Path])), Header: http.Header{"Content-Type": {"video/mp2t"}}, Request: r}, nil
}

// Edit only complete AAC timestamp fields. Packet order, video timestamps, and
// encoded payload bytes stay as the provider sent them.
func compressRecordingAudio(data []byte) {
	var start uint64
	for i := 0; i+188 <= len(data); i += 188 {
		p := data[i : i+188]
		if p[1]&0x5f != 0x41 || p[2] != 1 || p[3]&0x10 == 0 {
			continue
		}
		n := 4
		if p[3]&0x20 != 0 {
			n += 1 + int(p[4])
		}
		if n+14 > len(p) {
			continue
		}
		pes := p[n:]
		if pes[7]&0x80 == 0 || pes[8] < 5 || pes[2] != 1 {
			continue
		}
		for pos := 9; pos <= 14; pos += 5 {
			if pos == 14 && (pes[7]&0x40 == 0 || pes[8] < 10 || len(pes) < 19) {
				break
			}
			b := pes[pos : pos+5]
			t := uint64(b[0]&14)<<29 | uint64(b[1])<<22 | uint64(b[2]&254)<<14 | uint64(b[3])<<7 | uint64(b[4]>>1)
			if start == 0 {
				start = t + 8*90000
			}
			if t <= start {
				continue
			}
			t = start + (t-start)/2
			b[0], b[1], b[2], b[3], b[4] = b[0]&0xf1|byte(t>>29)&14, byte(t>>22), 1|byte(t>>14)&254, byte(t>>7), 1|byte(t<<1)
		}
	}
}

// Record one HTTP tuner connection across a source which first plays normally,
// then compresses AAC timestamps without changing its pictures or audio samples.
func TestPublicTunerRecordingKeepsBroadcastTimeOnClockFailover(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated fixtures")
	}
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	fixture := func(name string, breakClock bool) []byte {
		args := []string{"-nostdin", "-v", "error", "-stream_loop", "-1", "-i", filepath.Join(dir, name), "-t", "110", "-map", "0:v:0", "-map", "0:a:0", "-c", "copy"}
		data, err := exec.Command(binary, append(args, "-f", "mpegts", "pipe:1")...).Output()
		if err != nil {
			t.Fatal(err)
		}
		if breakClock {
			compressRecordingAudio(data)
		}
		return data
	}
	sources := clockHTTP{"/primary": fixture("720.ts", true), "/backup": fixture("480.ts", false)}
	g, err := media.NewGateway(&http.Client{Transport: sources})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	cat := &clockSources{}
	e := &engine.Engine{Catalogue: cat, Budget: budget.New(2, 2), RaceSize: 2, Binary: binary,
		Copy: func(ctx context.Context, raw string, emit func([]byte)) error { return g.Copy(ctx, binary, raw, emit) },
		Inspect: func(ctx context.Context, sample []byte) (media.Info, error) {
			return media.Inspect(ctx, binary, sample)
		}}
	streams := stream.NewTransport(1, 0, e.Run)
	defer streams.Close()
	tuner := Server{Streams: streams, Config: config.Config{Channels: []config.Channel{{ID: "clock-fixture", Name: "Clock fixture", Number: "1"}}}}
	server := httptest.NewServer(tuner.TunerHandler())
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/auto/v1", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("tuner response %d", resp.StatusCode)
	}
	start := time.Now()
	stop := time.AfterFunc(45*time.Second, cancel)
	defer stop.Stop()
	var recording bytes.Buffer
	_, err = io.Copy(&recording, resp.Body)
	elapsed := time.Since(start)
	if ctx.Err() == nil || elapsed < 44*time.Second {
		t.Fatalf("tuner disconnected after %v: %v", elapsed, err)
	}
	// Probe the saved response as a DVR would. Give ffprobe a seekable file
	// for track durations and decode every video picture to identify the handoff.
	file := filepath.Join(t.TempDir(), "recording.ts")
	if err = os.WriteFile(file, recording.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	probe := exec.Command("ffprobe", "-v", "error", "-show_frames", "-show_streams", "-show_entries", "frame=height:stream=codec_type,duration", "-of", "json", file)
	data, err := probe.Output()
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Streams []struct {
			Kind     string `json:"codec_type"`
			Duration string
		}
		Frames []struct{ Height int }
	}
	if err = json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	heights := map[int]int{}
	for _, f := range result.Frames {
		if f.Height > 0 {
			heights[f.Height]++
		}
	}
	durations := map[string]float64{}
	for _, s := range result.Streams {
		d, err := strconv.ParseFloat(s.Duration, 64)
		if err != nil {
			t.Fatal(err)
		}
		durations[s.Kind] = d
	}
	t.Logf("wall %.3fs, video %.3fs, audio %.3fs, decoded frames %v; rejected stream %d", elapsed.Seconds(), durations["video"], durations["audio"], heights, cat.bad.Load())
	for _, kind := range []string{"video", "audio"} {
		if delta := durations[kind] - elapsed.Seconds(); delta < -2 || delta > 1.25 {
			t.Errorf("%s track is %.3fs away from elapsed recording time", kind, delta)
		}
	}
	if heights[720] < 25 || heights[480] < 25 || cat.bad.Load() != 1 {
		t.Error("recording did not contain the healthy primary and its clock-triggered replacement")
	}
}

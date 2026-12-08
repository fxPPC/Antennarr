package engine

import (
	"antennarr/internal/avc"
	"antennarr/internal/budget"
	"antennarr/internal/catalog"
	"antennarr/internal/media"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A stream can carry flagged open GOPs before its next genuine IDR (for
// example across an encoder restart). Splice after an interrupted reference
// picture, then check decoded presentation order with the production remux.
func TestH264HandoffPrefersIDROverOpenGOP(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated fixtures")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	normalise := func(name string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-i", filepath.Join(dir, name), "-map", "0:v:0", "-map", "0:a:0", "-c", "copy", "-streamid", "0:256", "-streamid", "1:257", "-mpegts_flags", "+resend_headers+initial_discontinuity", "-f", "mpegts", "pipe:1")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	from := normalise("bframes.ts")
	to := normalise("open-gop.ts")
	position := func(data []byte, index int, key bool) int {
		t.Helper()
		for i := 0; i+188 <= len(data); i += 188 {
			p := data[i : i+188]
			if p[1]&0x5f != 0x41 || p[2] != 0 {
				continue
			}
			if key && (p[3]&0x20 == 0 || p[4] == 0 || p[5]&0x40 == 0) {
				continue
			}
			if index == 0 {
				return i
			}
			index--
		}
		t.Fatal("fixture too short")
		return 0
	}
	var standby feed
	standby.bufferDuration = time.Hour
	standby.info.Codec = "h264"
	buffer := func(b []byte) {
		for len(b) > 0 {
			n := min(1316, len(b))
			standby.buffer(b[:n])
			b = b[n:]
		}
	}
	buffer(to[position(to, 2, true):position(to, 3, true)])
	if _, kind := standby.h264Point(); kind != avc.Recovery {
		t.Fatalf("open-only standby classified as %v", kind)
	}
	buffer(to)
	var output bytes.Buffer
	mux, err := new(media.MuxTimeline).Remux(ctx, "ffmpeg", func(b []byte) { output.Write(b) }, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer mux.Close()
	var clock media.SpliceClock
	if !mux.Send(clock.Rewrite(from[:position(from, 56, false)])) {
		t.Fatal("primary stopped")
	}
	clock.Switch()
	for _, b := range standby.replay() {
		if !mux.Send(clock.Rewrite(b)) {
			t.Fatal("replacement stopped")
		}
	}
	for mux.OutputStats().VideoChanges < 165 {
		if mux.Stopped() || ctx.Err() != nil {
			t.Fatal("replacement did not reach recording")
		}
		time.Sleep(10 * time.Millisecond)
	}
	mux.Close()
	probe := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0", "-show_frames", "-show_entries", "frame=pts", "-of", "json", "pipe:0")
	probe.Stdin = &output
	b, err := probe.Output()
	if err != nil {
		t.Fatal(err)
	}
	var report struct{ Frames []struct{ PTS *int64 } }
	if err = json.Unmarshal(b, &report); err != nil {
		t.Fatal(err)
	}
	var prev int64
	count := 0
	for _, fr := range report.Frames {
		if fr.PTS == nil {
			continue
		}
		if count > 0 && *fr.PTS <= prev {
			t.Fatalf("decoded frame %d regressed %d -> %d", count, prev, *fr.PTS)
		}
		prev = *fr.PTS
		count++
	}
	if count < 160 {
		t.Fatalf("short output: %d decoded frames", count)
	}
	if _, kind := standby.h264Point(); kind != avc.IDR {
		t.Fatalf("missing independent refresh: %v", kind)
	}
	t.Logf("%d decoded frames progressed across the H.264 handoff", count)
}

type handoffCatalogue struct {
	fixtureCatalogue
	switched chan int64
}

func (c *handoffCatalogue) Event(kind, _ string, id int64, _ string) {
	if kind == "failover" {
		c.switched <- id
	}
}

func TestHotH264WaitCommitsOneSourceAndKeepsOutput(t *testing.T) {
	for _, withIDR := range []bool{false, true} {
		name := "only-open-gop"
		if withIDR {
			name = "closed-IDR-arrives"
		}
		t.Run(name, func(t *testing.T) {
			cat := &handoffCatalogue{switched: make(chan int64, 8)}
			cat.candidates = []catalog.Candidate{{StreamID: 1, AccountID: 1, Limit: 1, URL: "primary"}, {StreamID: 2, AccountID: 2, Limit: 1, URL: "open"}}
			if withIDR {
				cat.candidates = append(cat.candidates, catalog.Candidate{StreamID: 3, AccountID: 3, Limit: 1, URL: "closed"})
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			fault := make(chan struct{})
			var active, closed, outputs atomic.Int32
			running := progressingFixture(&active, &closed)
			e := &Engine{Catalogue: cat, RaceSize: 2, Budget: budget.New(2, 2), Inspect: func(context.Context, []byte) (media.Info, error) {
				return media.Info{Codec: "h264", AudioCodec: "aac"}, nil
			},
				NewOutput: func(_ context.Context, emit func([]byte), _ int) (Output, error) {
					outputs.Add(1)
					return &testOutput{emit: emit}, nil
				}}
			e.Copy = func(parent context.Context, url string, emit func([]byte)) error {
				source, stop := context.WithCancel(parent)
				defer stop()
				if url == "primary" {
					select {
					case <-fault:
						return errors.New("fixture primary stopped")
					default:
					}
					go func() {
						select {
						case <-source.Done():
						case <-fault:
							stop()
						}
					}()
				} else {
					select {
					case <-source.Done():
						return source.Err()
					case <-time.After(160 * time.Millisecond):
					}
				}
				return running(source, url, func(b []byte) {
					p := b[:188]
					copy(p[6:], p[4:186])
					p[3] = 0x30
					p[4], p[5] = 1, 0x40
					frame := []byte{0, 0, 1, 0x67, 0x64, 0, 0, 1, 0x68, 0x88, 0, 0, 1, 0x65, 0x88}
					if url == "open" {
						frame = []byte{0, 0, 1, 0x67, 0x64, 0, 0, 1, 0x68, 0x88, 0, 0, 1, 6, 6, 1, 0xc4, 0x80, 0, 0, 1, 0x61, 0x88}
					}
					copy(p[20:], frame)
					emit(b)
				})
			}
			done := make(chan error, 1)
			go func() { done <- e.Run(ctx, "test-open", func([]byte) {}) }()
			defer func() { cancel(); <-done; e.FlushMetrics(context.Background()) }()
			for {
				state := e.Status()
				if len(state) > 0 && state[0].Primary == 1 && state[0].Ghost == 2 {
					break
				}
				if ctx.Err() != nil {
					t.Fatal("pair never ready")
				}
				time.Sleep(10 * time.Millisecond)
			}
			at := time.Now()
			close(fault)
			var actual int64
			select {
			case actual = <-cat.switched:
			case <-ctx.Done():
				t.Fatal("open-GOP join waited indefinitely")
			}
			want := int64(2)
			if withIDR {
				want = 3
			}
			if actual != want {
				t.Fatalf("history committed stream %d, want %d", actual, want)
			}
			for {
				state := e.Status()
				if len(state) > 0 && state[0].Primary == want && state[0].Failovers == 1 && state[0].MeasuredSwitches == 1 {
					if !withIDR && !strings.Contains(state[0].LastIssue, "no buffered IDR") {
						t.Fatalf("missing open-GOP diagnostic: %+v", state[0])
					}
					break
				}
				if ctx.Err() != nil {
					t.Fatalf("missing exactly one observed switch: %+v", state)
				}
				time.Sleep(10 * time.Millisecond)
			}
			if elapsed := time.Since(at); elapsed > 4*time.Second || outputs.Load() != 1 {
				t.Fatalf("output interrupted: %v, %d muxes", elapsed, outputs.Load())
			} else {
				t.Logf("same mux continued after %v", elapsed.Round(time.Millisecond))
			}
			select {
			case id := <-cat.switched:
				t.Fatalf("spurious secondary failover to %d", id)
			default:
			}
		})
	}
}

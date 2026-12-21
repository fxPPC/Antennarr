package engine

import (
	"antennarr/internal/media"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Exercise audio-copy packaging as Plex does, then decode the captured video to verify each splice.
func TestRepeatedSourceSplicesRemainPackageable(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated fixtures")
	}
	binary, e := exec.LookPath("ffmpeg")
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	consumer := exec.CommandContext(ctx, binary, "-nostdin", "-hide_banner", "-v", "warning", "-i", "pipe:0", "-map", "0:v:0", "-map", "0:a:0", "-c", "copy", "-bsf:a", "aac_adtstoasc", "-f", "mp4", "-movflags", "frag_keyframe+empty_moov", "pipe:1")
	input, e := consumer.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	consumer.Stdout = io.Discard
	consumer.Stderr = &stderr
	if e = consumer.Start(); e != nil {
		t.Fatal(e)
	}
	var mu sync.Mutex
	var writeErr error
	var captured bytes.Buffer
	mux, e := media.Remux(ctx, binary, func(b []byte) {
		mu.Lock()
		defer mu.Unlock()
		captured.Write(b)
		if writeErr == nil {
			_, writeErr = input.Write(b)
		}
	})
	if e != nil {
		t.Fatal(e)
	}
	defer mux.Close()
	samples := [][]byte{}
	for _, name := range []string{"720.ts", "480.ts", "bframes-5994.ts", "480.ts"} {
		b, e := os.ReadFile(filepath.Join(dir, name))
		if e != nil {
			t.Fatal(e)
		}
		samples = append(samples, b)
	}
	var clock media.SpliceClock
	for n := 0; n < 32; n++ {
		data := samples[n%len(samples)]
		f := &feed{bufferDuration: time.Hour}
		// Each backup joins at a different packet offset and unrelated clock.
		start := ((n * 113) % 700) * 188
		for i := start; i+1316 <= len(data); i += 1316 {
			f.buffer(data[i : i+1316])
		}
		replay := f.replay()
		if len(replay) == 0 {
			t.Fatal("no keyframe replay")
		}
		// Alternate resolutions and 25/59.94 fps sources. End each span at
		// a different packet inside its 25th to 32nd picture, just as an
		// abrupt upstream interruption can leave an incomplete final PES.
		if n != 0 {
			clock.Switch()
		}
		boundary := h264Boundary{needAccess: n != 0}
		pictures, target := 0, 25+n%8
		for _, b := range replay {
			for i := 0; i+188 <= len(b); i += 188 {
				p := b[i : i+188]
				if p[1]&0x5f == 0x41 && p[2] == 0 && p[3]&0x10 != 0 {
					pictures++
					if pictures == target {
						b = b[:min(len(b), i+188*(1+n%3))]
						break
					}
				}
			}
			b = clock.Rewrite(boundary.push(b))
			// Fixtures arrive many times faster than real-time video. Let the
			// bounded packager drain rather than confusing overload with corruption.
			deadline := time.Now().Add(5 * time.Second)
			for len(b) != 0 && !mux.Send(b) {
				if mux.Stopped() || time.Now().After(deadline) {
					t.Fatal("packager did not drain splice burst")
				}
				time.Sleep(time.Millisecond)
			}
			if pictures >= target {
				break
			}
		}
		if pictures < target {
			t.Fatalf("splice %d had only %d pictures", n, pictures)
		}
	}
	for len(mux.Input) > 0 || mux.LastOutput().IsZero() || time.Since(mux.LastOutput()) < time.Second {
		if mux.Stopped() || ctx.Err() != nil {
			t.Fatal("interrupted spans did not reach the shared output")
		}
		time.Sleep(20 * time.Millisecond)
	}
	mux.Finish()
	input.Close()
	e = consumer.Wait()
	mu.Lock()
	defer mu.Unlock()
	if e != nil || writeErr != nil {
		t.Fatalf("Plex-style audio-copy packaging failed: %v %v\n%s", e, writeErr, stderr.String())
	}
	for _, bad := range []string{"Error parsing ADTS", "AAC bitstream not in ADTS", "Error muxing", "Invalid data found"} {
		if bytes.Contains(stderr.Bytes(), []byte(bad)) {
			t.Fatal(fmt.Sprintf("corrupt splice: %s", stderr.String()))
		}
	}
	probe := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0", "-show_frames", "-show_entries", "frame=height,pts", "-of", "json", "pipe:0")
	probe.Stdin = &captured
	var diagnostics bytes.Buffer
	probe.Stderr = &diagnostics
	raw, err := probe.Output()
	if err != nil {
		t.Fatalf("decode: %v\n%s", err, diagnostics.String())
	}
	if diagnostics.Len() != 0 {
		t.Fatalf("decoder errors at interrupted handoffs:\n%s", diagnostics.String())
	}
	var decoded struct {
		Frames []struct {
			Height int
			PTS    *int64
		}
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	spans, height := 0, 0
	for i, frame := range decoded.Frames {
		if frame.PTS == nil {
			t.Fatalf("decoded frame %d has no presentation timestamp", i)
		}
		if i > 0 && *frame.PTS <= *decoded.Frames[i-1].PTS {
			t.Fatalf("decoded frame %d went from %d to %d", i, *decoded.Frames[i-1].PTS, *frame.PTS)
		}
		if frame.Height != height {
			if want := []int{720, 480, 180, 480}[spans%4]; frame.Height != want {
				t.Fatalf("span %d: got %d lines, want %d", spans, frame.Height, want)
			}
			spans++
			height = frame.Height
		}
	}
	if spans != 32 {
		t.Fatalf("decoded %d of 32 alternating source spans", spans)
	}
	t.Logf("32 interrupted source splices packaged successfully; diagnostics=%s", stderr.String())
}

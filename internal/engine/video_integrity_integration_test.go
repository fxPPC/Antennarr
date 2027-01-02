package engine

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"antennarr/internal/stream"
)

func TestRepeatedVideoDamageReplacesMaturePrimary(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated H.264/AAC fixtures")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	makeVariedFixture(t, ffmpeg, dir, src, "720")
	makeVariedFixture(t, ffmpeg, dir, src, "480")
	const (
		singleLoss   = 1
		periodicLoss = 2
	)
	var mode atomic.Int32
	var lost atomic.Int64
	servePrimary := func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		// An upstream relay receives a lossy transport and repackages it without
		// decoding: the HTTP source has intact PES and continuity counters but
		// can contain incomplete H.264 slices. Audio and timestamps are unmodified.
		relay := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-v", "error",
			"-probesize", "262144", "-analyzeduration", "500000", "-f", "mpegts", "-i", "pipe:0",
			"-map", "0:v:0", "-map", "0:a:0", "-c", "copy", "-muxdelay", "0", "-f", "mpegts", "pipe:1")
		relay.Stdout = w
		input, err := relay.StdinPipe()
		if err != nil {
			t.Error(err)
			return
		}
		if err := relay.Start(); err != nil {
			input.Close()
			t.Error(err)
			return
		}
		frame, packet := -1, 0
		_ = stream.FixtureRunner(ffmpeg, src)(ctx, "720", func(data []byte) {
			out := data[:0]
			for i := 0; i+188 <= len(data); i += 188 {
				p := data[i : i+188]
				if int(p[1]&31)<<8|int(p[2]) == 256 {
					if p[1]&0x40 != 0 {
						frame++
						packet = 0
					} else {
						packet++
					}
					if frame%10 == 8 && packet == 3 && (mode.Load() == periodicLoss || mode.CompareAndSwap(singleLoss, 0)) {
						lost.Add(1)
						continue
					}
				}
				out = append(out, p...)
			}
			if _, err := input.Write(out); err != nil {
				cancel()
			}
		})
		input.Close()
		_ = relay.Wait()
	}

	tuner := startVideoRecoveryTuner(t, ffmpeg, src, servePrimary, 120*time.Second)
	tuner.keepHealthy(t, 5*time.Second)
	mode.Store(singleLoss)
	tuner.wait(t, "one isolated packet erasure", 4*time.Second, func(Status) bool { return lost.Load() == 1 })
	tuner.keepHealthy(t, 14*time.Second)
	if got := lost.Load(); got != 1 {
		t.Fatalf("expected a single isolated erasure, got %d", got)
	}

	mode.Store(periodicLoss)
	recording, keyPosition := tuner.checkRecovery(t, 75*time.Second, 720, "source video repeatedly failed to decode")
	if lost.Load() < 4 {
		t.Fatal("test did not exercise repeated packet erasures")
	}
	assertStrictStandbyDecode(t, ffmpeg, recording, keyPosition)
}

// The clean 480p fixture uses closed GOPs. Start at its first independently
// decodable picture with fresh tables, excluding the intentionally damaged
// primary and the partial picture at the end of our stopped recording.
func assertStrictStandbyDecode(t *testing.T, ffmpeg string, data []byte, keyPosition int) {
	t.Helper()
	// The controller can promote before old bytes have left the output mux.
	// Start at the byte position of the first decoded 480p key picture.
	var pat, pmt []byte
	for i := 0; i < keyPosition; i += 188 {
		p := data[i : i+188]
		switch int(p[1]&31)<<8 | int(p[2]) {
		case 0:
			pat = p
		case 4096:
			pmt = p
		}
	}
	if pat == nil || pmt == nil {
		t.Fatal("missing tables before decoded standby key picture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-v", "error", "-xerror", "-threads", "1", "-f", "mpegts", "-i", "pipe:0", "-map", "0:v:0", "-map", "0:a:0", "-t", "1", "-f", "null", "-")
	cmd.Stdin = io.MultiReader(bytes.NewReader(pat), bytes.NewReader(pmt), bytes.NewReader(data[keyPosition:]))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("replacement failed strict audio/video decode: %v: %s", err, out)
	}
}

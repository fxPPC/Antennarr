package engine

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"antennarr/internal/stream"
)

// The source keeps sending valid H.264 and AAC at normal speed. Only the
// encoded pictures repeat. Neither a static slate nor a single replay of a
// moving clip should cost the viewer their primary feed.
func TestSustainedVideoReplayPromotesDecodableStandby(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated H.264/AAC fixtures")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	slate := replayGOPs(t, ffmpeg, dir, "slate", 6)
	moving := replayGOPs(t, ffmpeg, dir, "720", 8)
	var primary bytes.Buffer
	for range 4 {
		primary.Write(bytes.Join(slate[:3], nil))
	}
	for range 2 {
		primary.Write(bytes.Join(moving[:3], nil))
	}
	primary.Write(bytes.Join(moving[3:5], nil))
	for range 8 {
		primary.Write(bytes.Join(moving[5:], nil))
	}
	muxReplayFixture(t, ffmpeg, dir, src, "720", primary.Bytes())
	makeVariedFixture(t, ffmpeg, dir, src, "480")

	var pictures atomic.Int64
	serve := func(w http.ResponseWriter, r *http.Request) {
		_ = stream.FixtureRunner(ffmpeg, src)(r.Context(), "720", func(data []byte) {
			for i := 0; i+188 <= len(data); i += 188 {
				if data[i+1]&0x5f == 0x41 && data[i+2] == 0 { // video PES start
					pictures.Add(1)
				}
			}
			if _, err := w.Write(data); err == nil {
				w.(http.Flusher).Flush()
			}
		})
	}
	tuner := startVideoRecoveryTuner(t, ffmpeg, src, serve, 55*time.Second)
	// 12 s of slate, 3+3 s of isolated replay, 2 s of new video, then
	// 3 s of moving pictures and their first repeat. Use input frame
	// counts so the assertion is independent of probe and tuner startup.
	before := tuner.wait(t, "second wrap", 35*time.Second, func(s Status) bool {
		if s.Primary != 1 || s.Ghost != 2 || s.Failovers != 0 || s.OutputRestarts != 0 {
			t.Fatalf("premature recovery after %d pictures: %+v", pictures.Load(), s)
		}
		return pictures.Load() >= 26*25
	})
	if before.VideoReplays == 0 {
		t.Fatal("isolated moving replay went unnoticed")
	}
	recording, key := tuner.checkRecovery(t, 11*time.Second, 720, "source video repeatedly looped")
	assertStrictStandbyDecode(t, ffmpeg, recording, key)
}

// The normal eight-second fixtures loop. Rearrange their closed GOPs so
// neither the standby nor a damage-only test feed can be mistaken for a loop.
func makeVariedFixture(t *testing.T, ffmpeg, dir, dst, name string) {
	t.Helper()
	groups := replayGOPs(t, ffmpeg, dir, name, 8)
	// These cyclic strides through the eight GOPs give 120 distinct triples.
	// No pair recurs within the detector's 35-second history.
	steps := []int{7, 6, 4, 1, 5, 3, 2, 4, 6, 3, 5, 2, 1, 7, 5}
	var video bytes.Buffer
	i := 0
	for range 8 {
		for _, step := range steps {
			video.Write(groups[i])
			i = (i + step) % len(groups)
		}
	}
	muxReplayFixture(t, ffmpeg, dir, dst, name, video.Bytes())
}

// The generated H.264 fixtures have one access unit delimiter per picture,
// 25 pictures per second, closed one-second GOPs and no B pictures.
func replayGOPs(t *testing.T, ffmpeg, dir, name string, seconds int) [][]byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-i", filepath.Join(dir, name+".ts"),
		"-map", "0:v:0", "-c", "copy", "-f", "h264", "pipe:1")
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	aud := []byte{0, 0, 0, 1, 9}
	units := bytes.Split(raw, aud)
	if len(units) != 1+seconds*25 || len(units[0]) != 0 {
		t.Fatalf("%s: unexpected H.264 fixture (%d pictures)", name, len(units)-1)
	}
	groups := make([][]byte, seconds)
	for i := range groups {
		groups[i] = append(bytes.Clone(aud), bytes.Join(units[1+i*25:1+(i+1)*25], aud)...)
	}
	return groups
}

func muxReplayFixture(t *testing.T, ffmpeg, dir, dst, name string, video []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// Express each 25 fps timestamp in the filter's actual time base.
	// FFmpeg builds differ here. Assuming 90 kHz can put all the audio
	// ahead of the first picture. Bound the independent AAC input too,
	// since raw H.264 has no declared end time for -shortest.
	seconds := bytes.Count(video, []byte{0, 0, 0, 1, 9}) / 25
	cmd := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-r", "25", "-f", "h264", "-i", "pipe:0",
		"-stream_loop", strconv.Itoa((seconds+7)/8), "-t", strconv.Itoa(seconds), "-i", filepath.Join(dir, name+".ts"), "-map", "0:v:0", "-map", "1:a:0",
		"-c", "copy", "-bsf:v", "setts=pts=N/(25*TB):dts=N/(25*TB):duration=1/(25*TB)",
		"-max_interleave_delta", "0", "-muxdelay", "0", "-f", "mpegts", filepath.Join(dst, name+".ts"))
	cmd.Stdin = bytes.NewReader(video)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("creating %s fixture: %v: %s", name, err, out)
	}
}

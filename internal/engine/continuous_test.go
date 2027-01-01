package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"antennarr/internal/media"
)

// A decoder opened after a codec switch can succeed while a decoder which
// started with the old source has stopped producing pictures. Check the live
// transport and a Plex-style TS recording copied to fragmented MP4.
func checkContinuousHandoff(t *testing.T, binary, capture string, wantHeight int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	run := func(bin string, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, bin, args...)
		var diag bytes.Buffer
		cmd.Stderr = &diag
		body, err := cmd.Output()
		if err != nil || diag.Len() != 0 {
			t.Fatalf("%s %v: %v\n%s", filepath.Base(bin), args, err, diag.String())
		}
		return body
	}
	probe := media.ProbeBinary(binary)
	raw := run(probe, "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", capture)
	seconds, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	if err != nil || seconds < 4 {
		t.Fatalf("invalid handoff duration %q", raw)
	}
	// Capture stops on an arbitrary packet, three seconds after the new
	// pair is ready. Trim that partial tail, never the switch itself.
	end := fmt.Sprintf("%.3f", seconds-1.5)
	dir := t.TempDir()
	ts, mp4 := filepath.Join(dir, "record.ts"), filepath.Join(dir, "player.mp4")
	run(binary, "-nostdin", "-v", "error", "-i", capture, "-t", end, "-map", "0:v:0", "-map", "0:a:0", "-c", "copy", "-f", "mpegts", ts)
	run(binary, "-nostdin", "-v", "error", "-i", ts, "-map", "0:v:0", "-map", "0:a:0", "-c", "copy", "-bsf:a", "aac_adtstoasc", "-f", "mp4", "-movflags", "frag_keyframe+empty_moov", mp4)
	want := []int{720}
	if wantHeight != 720 {
		want = append(want, wantHeight)
	}
	for _, file := range []string{ts, mp4} {
		// Treat decoder diagnostics as failures even on a zero exit.
		run(binary, "-nostdin", "-v", "error", "-xerror", "-threads", "1", "-i", file, "-map", "0:v:0", "-map", "0:a:0", "-fps_mode:v", "passthrough", "-enc_time_base:v", "1:90000", "-f", "null", "-")
		raw := run(probe, "-v", "error", "-threads", "1", "-show_frames", "-show_entries", "frame=media_type,height,best_effort_timestamp_time", "-of", "json", file)
		var frames struct {
			Frames []struct {
				Media  string `json:"media_type"`
				Height int
				Time   string `json:"best_effort_timestamp_time"`
			}
		}
		if err := json.Unmarshal(raw, &frames); err != nil {
			t.Fatal(err)
		}
		start, last := map[string]float64{}, map[string]float64{}
		var heights []int
		for _, f := range frames.Frames {
			at, err := strconv.ParseFloat(f.Time, 64)
			if err != nil {
				t.Fatal("missing frame timestamp", err)
			}
			if prev, ok := last[f.Media]; ok {
				if at <= prev || at-prev > 1 {
					t.Fatalf("%s %s discontinuity %.3f to %.3f", file, f.Media, prev, at)
				}
			} else {
				start[f.Media] = at
			}
			last[f.Media] = at
			if f.Media == "video" && (len(heights) == 0 || f.Height != heights[len(heights)-1]) {
				heights = append(heights, f.Height)
			}
		}
		if !slices.Equal(heights, want) {
			t.Fatalf("%s decoded %v, want %v", file, heights, want)
		}
		for _, track := range []string{"audio", "video"} {
			if span := last[track] - start[track]; span < seconds-2 {
				t.Fatalf("%s %s ended after %.3fs, expected %ss", file, track, span, end)
			}
		}
		t.Logf("%s continuous %ss playback, decoded heights %v and audio", filepath.Base(file), end, heights)
	}
}

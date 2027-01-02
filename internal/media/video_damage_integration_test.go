package media

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestVideoDamageDecoderEvidence(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated H.264 fixtures")
	}
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// Repackage after the loss. Continuity counters and PES lengths are
	// intact, just as they are after a provider relays a damaged feed.
	remux := func(format string, b []byte) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "-nostdin", "-v", "error", "-f", format, "-i", "pipe:0",
			"-map", "0:v:0", "-c:v", "copy", "-f", "mpegts", "pipe:1")
		cmd.Stdin = bytes.NewReader(b)
		ts, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}
	check := func(name string, ts []byte, want error) {
		t.Run(name, func(t *testing.T) {
			for _, mode := range []inspectMode{inspectDamageFrames, inspectClockAndDamage} {
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				info, err := inspectStreams(ctx, binary, ts, mode)
				cancel()
				if info.Codec != "h264" || !errors.Is(err, want) {
					t.Fatalf("mode %d, codec %q: got %v, want %v", mode, info.Codec, err, want)
				}
			}
		})
	}

	// This fixture has a delimiter before every picture and four slices
	// per picture. Dropping a whole slice can leave no error-level message.
	raw := read("slices.h264")
	loseSlice := func(frame int, truncate bool) []byte {
		t.Helper()
		aud, start := []byte{0, 0, 1, 9}, []byte{0, 0, 1}
		pictures := bytes.Split(raw, aud)
		if len(pictures) != 26 {
			t.Fatal("expected 25 delimited pictures")
		}
		parts := bytes.Split(pictures[frame+1], start)
		if len(parts) != 5 || len(parts[2]) < 12 {
			t.Fatal("expected four slices")
		}
		if truncate {
			parts[2] = parts[2][:9]
		} else {
			parts = append(parts[:2], parts[3:]...)
		}
		pictures[frame+1] = bytes.Join(parts, start)
		return bytes.Join(pictures, aud)
	}
	check("clean multi-slice", remux("h264", raw), nil)
	// Include a late loss to exercise a nearly full 128-packet inspection.
	late := append(bytes.Repeat(raw, 4), loseSlice(14, false)...)
	check("concealed slice after 100 pictures", remux("h264", late), errDamagedPicture)
	check("truncated slice", remux("h264", loseSlice(14, true)), errDamagedPicture)
	check("opening loss", remux("h264", loseSlice(2, false)), nil)
	check("tail loss", remux("h264", loseSlice(22, false)), nil)

	reordered := read("bframes.ts")
	var starts []int
	for i := 0; i+188 <= len(reordered); i += 188 {
		if reordered[i+1]&0x5f == 0x41 && reordered[i+2] == 0 {
			starts = append(starts, i)
		}
	}
	if len(starts) < 16 {
		t.Fatal("expected a complete group of reordered pictures")
	}
	// Fixed three-B-frame groups. Removing a reference forces the decoder
	// to use a substitute. Losing a disposable B picture does not.
	losePicture := func(i int) []byte {
		return remux("mpegts", bytes.Join([][]byte{reordered[:starts[i]], reordered[starts[i+1]:]}, nil))
	}
	check("lost reference", losePicture(13), errDamagedPicture)
	check("lost disposable picture", losePicture(15), nil)
	counter := bytes.Clone(reordered)
	counter[starts[13]+3] ^= 1
	check("transport counter alone", counter, nil)
	check("mid group join", reordered[starts[7]:], nil)
	check("open GOP", read("open-gop.ts"), nil)
	check("high frame rate", read("bframes-5994.ts"), nil)
	check("static slate", read("slate.ts"), nil)
}

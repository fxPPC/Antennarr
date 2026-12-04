package media

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A 59.94 Hz stream with one B-picture reorders healthy packet timestamps by
// one frame. A 60 ms PTS error on selected pictures is sufficient to make the
// decoder present frames out of order, without disturbing their DTS or payload.
func TestHighFrameRatePresentationFault(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated 59.94 Hz B-picture fixture")
	}
	clean, err := os.ReadFile(filepath.Join(dir, "bframes-5994.ts"))
	if err != nil {
		t.Fatal(err)
	}
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	damaged := append([]byte(nil), clean...)
	explicitDTS := 0
	for i := 0; i+188 <= len(damaged); i += 188 {
		p := damaged[i : i+188]
		if int(p[1]&31)<<8|int(p[2]) != 256 {
			continue
		}
		pes, _ := clockFields(p)
		if pes == 0 || p[pes+7]&0x40 == 0 {
			continue
		}
		explicitDTS++
		if explicitDTS%5 == 0 {
			shiftPES(p[pes+9:pes+14], 5400)
		}
	}

	for _, tc := range []struct {
		name   string
		sample []byte
		fault  bool
	}{{"normal", clean, false}, {"damaged PTS", damaged, true}} {
		t.Run(tc.name, func(t *testing.T) {
			var a Analyzer
			if err := a.Push(tc.sample); err != nil {
				t.Fatal(err)
			}
			if got := a.Snapshot().VideoReorders >= 3; got != tc.fault {
				t.Fatalf("live packet hint = %t, want %t", got, tc.fault)
			}
			ctx := context.Background()
			if got := PresentationRewinds(ctx, binary, tc.sample); got != tc.fault {
				t.Fatalf("decoded rewinds = %t, want %t", got, tc.fault)
			}
			_, err := Inspect(ctx, binary, tc.sample)
			if tc.fault && !errors.Is(err, ErrVideoPresentation) || !tc.fault && err != nil {
				t.Fatalf("startup inspection returned %v", err)
			}
		})
	}
}

// Once a feed is qualified, clean whole-frame reorderings should not continually
// enqueue decoders. A changed, irregular cadence still gets checked promptly.
func TestLivePresentationHintFrequency(t *testing.T) {
	var hints livePresentationHints
	now := time.Now()
	steps := 0
	for ms := 0; ms < 120000; ms += 100 {
		if hints.observe(94000, 100000, 3000, now.Add(time.Duration(ms)*time.Millisecond)) {
			steps++
		}
	}
	if steps != 6 {
		t.Fatalf("clean 30 fps reorder produced %d hints in two minutes, want two groups of three", steps)
	}
	for range 3 {
		if !hints.observe(93000, 100000, 1502, now.Add(119*time.Second)) {
			t.Fatal("irregular 59.94 Hz reorder delayed by regular-sample cooldown")
		}
		if hints.observe(103003, 100000, 3003, now.Add(119*time.Second)) {
			t.Fatal("monotonically increasing PTS scheduled a decoder")
		}
	}
}

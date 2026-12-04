package media

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDecodedPresentationRequiresRepeatedInteriorRewinds(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start uint64
		bad   int
		key   bool
		want  bool
	}{
		{"steady", 0, 0, true, false}, {"two transients", 0, 2, true, false},
		{"no key picture", 0, 6, false, false}, {"sustained", 0, 6, true, true},
		{"legal timestamp wrap", clockMask - 20000, 0, true, false}, {"sustained across wrap", clockMask - 20000, 6, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var frames []sampledFrame
			for i := 0; i < 48; i++ {
				ts := int64((tc.start + uint64(i)*3003) & clockMask)
				if i >= 6 && i%6 == 0 && tc.bad > 0 {
					ts += 18000
					tc.bad--
				}
				key := 0
				if i == 0 && tc.key {
					key = 1
				}
				frames = append(frames, sampledFrame{Kind: "video", Key: key, PTS: &ts})
			}
			if got := decodedRewinds(frames); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPresentationInspectionIgnoresLegalBFramesAndRejectsDamagedPTS(t *testing.T) {
	dir := os.Getenv("ANTENNARR_TEST_FIXTURES")
	if dir == "" {
		t.Skip("requires generated B-frame fixture")
	}
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	clean, err := os.ReadFile(filepath.Join(dir, "bframes.ts"))
	if err != nil {
		t.Fatal(err)
	}
	damaged := append([]byte(nil), clean...)
	v := 0
	for i := 0; i+188 <= len(damaged); i += 188 {
		p := damaged[i : i+188]
		if p[1]&0x1f != 1 || p[2] != 0 {
			continue
		}
		start, _ := clockFields(p)
		if start == 0 || p[start+7]&0x40 == 0 {
			continue
		}
		v++
		if v%7 == 0 {
			shiftPES(p[start+9:start+14], 21000)
		}
	}
	ctx := context.Background()
	if PresentationRewinds(ctx, binary, clean) {
		t.Fatal("valid B frames rejected")
	}
	if !hasPresentationHint(damaged) || !PresentationRewinds(ctx, binary, damaged) {
		t.Fatal("invalid decoded order was missed")
	}
	if _, err := Inspect(ctx, binary, clean); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(ctx, binary, damaged); !errors.Is(err, ErrVideoPresentation) {
		t.Fatalf("source inspection returned %v", err)
	}
	if kind, _ := (ProbeResult{Reason: ClockVideoPresentation}).FailureDetail(); kind != "clock_drift" {
		t.Fatal(kind)
	}
}

func TestPresentationChecksStayWithinOneClockRun(t *testing.T) {
	p := clockPacket(256, 100000, 99000)
	var data []byte
	for i := 0; i < 4; i++ {
		data = append(data, p...)
		data = append(data, clockPacket(256, 80000, 80000)...)
	}
	if !hasPresentationHint(data) {
		t.Fatal("fixture has no packet reorder hints")
	}
	reset := append([]byte(nil), p...)
	reset[3] = 0x30
	reset[4] = 1
	reset[5] = 0x80
	trailing := clockPacket(256, 100000, 99000)
	data = append(data, reset...)
	data = append(data, trailing...)
	fresh := latestPresentationRun(data)
	if len(fresh) != 2*188 || hasPresentationHint(fresh) {
		t.Fatal("reorder evidence crossed the signalled video discontinuity")
	}
}

func TestPresentationConfirmationIsBounded(t *testing.T) {
	if PresentationRewinds(context.Background(), "ffmpeg", make([]byte, (4<<20)+1)) {
		t.Fatal("oversized sample produced a verdict")
	}
	for i := 0; i < cap(presentationSlots); i++ {
		presentationSlots <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(presentationSlots); i++ {
			<-presentationSlots
		}
	}()
	// The missing binary must never be invoked while the shared slots are occupied.
	if PresentationRewinds(context.Background(), "/nonexistent/ffmpeg", make([]byte, 188)) {
		t.Fatal("busy confirmation produced a verdict")
	}
}

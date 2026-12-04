package media

import (
	"testing"
	"time"
)

func TestClockRateTracksEachSourceAndDirection(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pid   int
		ticks int
		want  string
	}{
		{"fast video", 256, 7200, ClockVideoFast},
		{"slow video", 256, 1800, ClockVideoSlow},
		{"fast audio", 257, 7200, ClockAudioFast},
		{"slow audio", 257, 1800, ClockAudioSlow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a Analyzer
			now := time.Unix(1700000000, 0)
			for frame := 0; frame < 170; frame++ {
				// Audio header bytes have no declared ADTS frames in this fixture.
				p := clockPacket(tc.pid, uint64(frame*tc.ticks), uint64(frame*tc.ticks))
				if err := a.pushAt(p, now.Add(time.Duration(frame)*40*time.Millisecond)); err != nil {
					t.Fatal(err)
				}
			}
			if kind, _ := (ProbeResult{Reason: tc.want}).FailureDetail(); kind != "clock_drift" {
				t.Fatalf("reason %q classified as %q", tc.want, kind)
			}
			if got := a.Snapshot().ClockIssue; got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func clockPacket(pid int, ptsValue, dtsValue uint64) []byte {
	p := make([]byte, 188)
	p[0], p[1], p[2], p[3] = 0x47, 0x40|byte(pid>>8), byte(pid), 0x10
	p[6], p[7] = 1, 0xe0
	p[10], p[11], p[12] = 0x80, 0xc0, 10
	p[13], p[18] = 0x31, 0x11
	shiftFixturePES(p[13:18], ptsValue)
	shiftFixturePES(p[18:23], dtsValue)
	return p
}

func TestClockRateWrapReorderingDiscontinuityAndBursts(t *testing.T) {
	var a Analyzer
	now := time.Unix(1700000000, 0)
	stamp := uint64(clockMask - 180000)
	for frame := 0; frame < 400; frame++ {
		stamp = (stamp + 3600) & clockMask
		if frame == 150 {
			stamp = 50000
		}
		// A short startup burst followed by deliveries grouped every 240 ms.
		tick := max(0, frame-12) / 6 * 6
		at := now.Add(time.Duration(tick) * 40 * time.Millisecond)
		if frame >= 250 {
			at = at.Add(3 * time.Second)
		}
		lead := []uint64{10800, 0, 0}[frame%3]
		if err := a.pushAt(clockPacket(256, (stamp+lead)&clockMask, stamp), at); err != nil {
			t.Fatal(err)
		}
	}
	if s := a.Snapshot(); s.ClockIssue != "" {
		t.Fatal(s.ClockIssue)
	}
}

func TestADTSCountsMultipleFramesAcrossPackets(t *testing.T) {
	// An ADTS frame with two raw data blocks, 48 kHz, 40 bytes.
	b := make([]byte, 40)
	copy(b, []byte{0xff, 0xf1, 0x4c, 0x80, 5, 0x1f, 0xfd})
	data := append(append([]byte{}, b...), b...)
	var c audioCadence
	stamp := uint64(clockMask - 10000)
	for i := 0; i < 80; i++ {
		if got := c.begin(stamp, len(data)); got != "" {
			t.Fatalf("valid multi-frame PES rejected: %s", got)
		}
		for _, end := range []int{3, 6, 39, 44, 80} {
			start := len(data) - c.frames.remaining
			c.frames.push(data[start:end])
		}
		if got := c.frames.ticks; got != 7680 {
			t.Fatalf("counted %d ticks, want 7680", got)
		}
		stamp = (stamp + 7680) & clockMask
	}
	// One corrupt PES and one discontinuity must not taint the next period.
	c.begin(stamp, 7)
	c.frames.push(make([]byte, 7))
	stamp += 810000
	for i := 0; i < 80; i++ {
		if got := c.begin(stamp, len(data)); got != "" {
			t.Fatalf("corruption affected later frames: %s", got)
		}
		c.frames.push(data)
		stamp += 7680
	}
}

func TestClockRateShortBurstIsInconclusive(t *testing.T) {
	var w rateWindow
	start := time.Unix(1700000000, 0)
	for i := 0; i <= 150; i++ {
		// A single double-rate window followed by normal delivery.
		ticks := min(i, 50)*7200 + max(i-50, 0)*3600
		if issue := w.observe(uint64(ticks), start.Add(time.Duration(i)*40*time.Millisecond), ClockVideoFast, ClockVideoSlow); issue != "" {
			t.Fatalf("one short window marked as sustained drift: %s", issue)
		}
	}
}

func shiftFixturePES(b []byte, offset uint64) {
	t := pts(b) + offset
	b[0] = b[0]&0xf1 | byte(t>>29)&0x0e
	b[1] = byte(t >> 22)
	b[2] = byte(t>>14)&0xfe | 1
	b[3] = byte(t >> 7)
	b[4] = byte(t<<1) | 1
}

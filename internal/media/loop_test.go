package media

import (
	"encoding/binary"
	"testing"
)

// The isolated incident had 101 identical pictures, 244 frames apart,
// while the broadcast clock continued to advance at 29.97 frames/s.
func TestVideoLoopsIsolatedReplayAndClockWrap(t *testing.T) {
	var l VideoLoops
	observed := false
	for i := 0; i < 750; i++ {
		key := i
		if i >= 244 && i < 345 {
			key -= 244
		}
		l.picture(uint64(key), (clockMask-150000+uint64(i)*3003)&clockMask, 1600)
		if l.Suspect() {
			observed = true
			if l.PeriodMS() != 8141 || i < 304 || i >= 345 {
				t.Fatalf("unexpected match at %d: %d ms", i, l.PeriodMS())
			}
		}
		if l.Confirmed() {
			t.Fatal("a single replay condemned the feed")
		}
	}
	if !observed {
		t.Fatal("missed isolated 101-picture replay")
	}
}

func TestVideoLoopsRequiresConsecutiveMovingMedia(t *testing.T) {
	for _, test := range []string{"static", "sparse", "slate", "detailed slate", "high bitrate slate", "different", "expired", "clock", "broken", "two pictures"} {
		t.Run(test, func(t *testing.T) {
			var l VideoLoops
			for i := range 10000 {
				key, size, dts := i%75, 1400, uint64(i*3600)
				switch test {
				case "static":
					key = 0
				case "sparse":
					if key > 3 {
						key = 3
					}
				case "slate":
					if key%25 != 0 {
						size = 24
					}
				case "detailed slate":
					if key%5 != 0 {
						size = 33
					}
				case "high bitrate slate":
					if key%25 == 0 {
						size = 150000
					}
				case "different":
					key = i
				case "expired":
					key = i % 950
				case "clock":
					dts = uint64(i % 75 * 3600)
				case "broken":
					if i%48 == 0 {
						key = i + 2000
					}
				case "two pictures":
					key = i % 2
				}
				l.picture(uint64(key), dts, size)
				if l.Suspect() || l.Confirmed() {
					t.Fatalf("false loop at %d", i)
				}
				if len(l.last) > loopHistory {
					t.Fatal("unbounded history")
				}
			}
		})
	}
}

func TestVideoLoopsTransport(t *testing.T) {
	var l VideoLoops
	for i := range 450 {
		key := i % 75
		dts := uint64(3600 * i)
		// Different presentation timestamps and audio, with the only
		// distinguishing bytes of the picture in its final TS packet.
		p := clockPacket(256, dts+uint64(i%3)*3600, dts)
		p[3] |= byte(i*4) & 15
		l.Push(p)
		l.Push(clockPacket(257, dts, dts))
		for j := 1; j < 4; j++ {
			p = make([]byte, 188)
			p[0], p[1], p[3] = 0x47, 1, 0x10|byte(i*4+j)&15
			if j == 3 {
				binary.BigEndian.PutUint32(p[184:], uint32(key))
			}
			l.Push(p)
		}
		if i == 140 && (!l.Suspect() || l.Confirmed()) {
			t.Fatal("expected observation only on first repeat")
		}
		if i == 215 && !l.Confirmed() {
			t.Fatal("missed second wrap")
		}
		if i == 220 {
			l.Push([]byte{0x47, 0x41}) // short input cannot panic
			p[3], p[4], p[5] = 0x20, 183, 0x80
			l.Push(p)
			if l.Suspect() || l.Confirmed() {
				t.Fatal("discontinuity retained loop")
			}
		}
		if i == 300 && l.Suspect() {
			t.Fatal("match spanned a discontinuity")
		}
	}
	if !l.Confirmed() || l.PeriodMS() != 3000 {
		t.Fatal("did not rebuild after reset")
	}
	for _, p := range [][]byte{{0x47, 1, 0, 0x30, 255}, {0x47, 0x41, 0, 0x10}, {0x47, 0x81, 0, 0x10}, {0x47, 0x41, 0, 0x30, 181}} {
		l.Push(append(p, make([]byte, 188-len(p))...))
		if l.Suspect() || l.Confirmed() {
			t.Fatal("malformed media retained loop")
		}
	}
}

func BenchmarkVideoLoops(b *testing.B) {
	var l VideoLoops
	p := clockPacket(256, 0, 0)
	for i := 1; i < 30; i++ {
		part := make([]byte, 188)
		part[0], part[1], part[3] = 0x47, 1, 0x10|byte(i&15)
		p = append(p, part...)
	}
	b.SetBytes(int64(len(p)))
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		shiftPES(p[18:23], 3600)
		binary.BigEndian.PutUint64(p[len(p)-8:], uint64(i))
		for j := range 30 {
			p[188*j+3] = 0x10 | byte((i*30+j)&15)
		}
		l.Push(p)
	}
}

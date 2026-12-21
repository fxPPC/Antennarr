package media

import "time"

// ClockIssue values are safe to display and contain no source or account data.
const (
	ClockVideoFast    = "video timestamps advance faster than real time"
	ClockVideoSlow    = "video timestamps advance slower than real time"
	ClockAudioFast    = "audio timestamps advance faster than real time"
	ClockAudioSlow    = "audio timestamps advance slower than real time"
	ClockAudioCadence = "audio timestamps disagree with encoded frame duration"
)

type rateWindow struct {
	media int64 // 90 kHz ticks
	wall  time.Time
	last  time.Time
	stamp uint64
	bad   int // consecutive fast (positive) or slow (negative) windows
}

func (w *rateWindow) observe(stamp uint64, now time.Time, fast, slow string) string {
	delta := clockDelta(stamp, w.stamp)
	if w.wall.IsZero() || now.Sub(w.last) > 2*time.Second || delta < -90000 || delta > 2*90000 {
		// A seek, isolated discontinuity, or interrupted delivery starts a new
		// measurement. A repeated or slightly reordered PTS stays below the high water mark.
		*w = rateWindow{stamp: stamp, wall: now, last: now}
		return ""
	}
	w.last = now
	if delta <= 0 {
		return ""
	}
	w.stamp = stamp
	w.media += delta
	elapsed := now.Sub(w.wall)
	// A short startup sample cannot distinguish a single buffered burst from
	// source speed. Require two independent two-second windows in one direction.
	if elapsed < 2*time.Second {
		return ""
	}
	wallTicks := elapsed.Microseconds() * 90 / 1000
	switch {
	case w.media*10 > wallTicks*13:
		w.bad = max(0, w.bad) + 1
	case w.media*10 < wallTicks*7:
		w.bad = min(0, w.bad) - 1
	default:
		w.bad = 0
	}
	w.wall, w.media = now, 0
	switch w.bad {
	case 2:
		return fast
	case -2:
		return slow
	default:
		return ""
	}
}

// FFmpeg groups one or more complete ADTS frames per normalised audio PES.
// Count their declared samples across TS packet boundaries without retaining payload.
type adtsFrames struct {
	header    [7]byte
	used      int
	skip      int
	remaining int // bytes in this PES, or -1 for an unspecified length
	ticks     int64
	valid     bool
}

var adtsRates = [...]int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

// The caller has already validated the PES timestamp header. A zero
// packet length leaves the payload open until the next start.
func audioPayload(pes []byte) (payload []byte, remaining int, ok bool) {
	start := 9 + int(pes[8])
	if start > len(pes) {
		return nil, 0, false
	}
	length := int(pes[4])<<8 | int(pes[5])
	if length == 0 {
		return pes[start:], -1, true
	}
	remaining = length - (start - 6)
	return pes[start:], remaining, remaining >= 0
}

func (f *adtsFrames) complete() bool {
	return f.valid && f.used == 0 && f.skip == 0 && f.remaining <= 0 && f.ticks > 0
}

func (f *adtsFrames) push(b []byte) {
	if !f.valid {
		return
	}
	if f.remaining >= 0 {
		n := min(len(b), f.remaining)
		b = b[:n]
		f.remaining -= n
	}
	for len(b) > 0 {
		if f.skip > 0 {
			n := min(len(b), f.skip)
			f.skip -= n
			b = b[n:]
			continue
		}
		n := copy(f.header[f.used:], b)
		b = b[n:]
		f.used += n
		if f.used != len(f.header) {
			continue
		}
		h := f.header
		index := (h[2] >> 2) & 15
		size := int(h[3]&3)<<11 | int(h[4])<<3 | int(h[5]>>5)
		headerSize := 7 + 2*(1-int(h[1]&1))
		if h[0] != 0xff || h[1]&0xf6 != 0xf0 || int(index) >= len(adtsRates) || size < headerSize {
			f.valid = false
			return
		}
		f.ticks += int64(1024*(1+int(h[6]&3))) * 90000 / int64(adtsRates[index])
		f.skip, f.used = size-len(h), 0
	}
}

type audioCadence struct {
	frames   adtsFrames
	lastPTS  uint64
	duration int64 // encoded sample duration since the start of the window
	elapsed  int64 // corresponding PES timestamp interval
	bad      int
}

func (c *audioCadence) begin(stamp uint64, remaining int) string {
	f := &c.frames
	delta := clockDelta(stamp, c.lastPTS)
	c.lastPTS = stamp
	if !f.complete() || delta <= 0 || delta > 2*90000 {
		c.duration, c.elapsed, c.bad = 0, 0, 0
	} else {
		c.duration += f.ticks
		c.elapsed += delta
	}
	*f = adtsFrames{remaining: remaining, valid: true}
	// Allow isolated timestamp irregularities and modest AAC framing variation.
	// Each window covers at least 400 ms of encoded samples, so even a one-second
	// probe can establish a persistent mismatch from intact ADTS frames.
	if c.duration >= 90000*2/5 {
		switch {
		case c.elapsed*4 < c.duration*3:
			c.bad = min(0, c.bad) - 1
		case c.elapsed*3 > c.duration*4:
			c.bad = max(0, c.bad) + 1
		default:
			c.bad = 0
		}
		c.elapsed, c.duration = 0, 0
	}
	if c.bad <= -2 || c.bad >= 2 {
		return ClockAudioCadence
	}
	return ""
}

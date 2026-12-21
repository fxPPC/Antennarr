package media

import "bytes"

const (
	clockMask       = 1<<33 - 1
	clockResetTicks = 90000 / 2 // matches the mux's 0.5 s discontinuity threshold
)

// clockDelta compares 90 kHz MPEG timestamps across their 33-bit wrap.
func clockDelta(a, b uint64) int64 {
	return int64((a-b+1<<32)&clockMask) - 1<<32
}

// SpliceClock joins successive normalised feeds sent to the same output mux.
// At a replacement keyframe, place the new pictures after the last outgoing
// picture in presentation order, even if the decoder has it queued.
// A common offset preserves frame reordering and the relative A/V clock.
// Overlapping AAC samples receive a separate correction before demuxing.
// Callers serialise access in the channel controller.
type SpliceClock struct {
	haveVideo, switching bool
	maxPTS, lastDTS      uint64
	frameTicks           int64
	offset               uint64
	audio                spliceAudio
}

func (c *SpliceClock) Switch() {
	c.switching = c.haveVideo
	c.offset = 0
	// Carry only complete audio across a switch. A replacement cannot
	// extend a previous PES, even if its length was unspecified.
	if c.audio.frames.complete() {
		c.audio.frames.remaining = 0
	} else {
		c.audio = spliceAudio{}
	}
}

// FFmpeg can apply an audio discontinuity to both tracks between a reference
// picture and its B pictures. Correct overlapping ADTS timestamps before
// that happens. The output AAC filter runs too late to protect the video.
type spliceAudio struct {
	frames        adtsFrames
	input, output uint64
}

func (a *spliceAudio) overlap(p []byte, start int, offset uint64) uint64 {
	if start == 0 {
		if p[1]&0x40 != 0 {
			a.frames = adtsFrames{} // a new PES without a usable timestamp
		} else if p[3]&0x10 != 0 {
			pos := 4
			if p[3]&0x20 != 0 {
				pos += 1 + int(p[4])
			}
			if pos <= len(p) {
				a.frames.push(p[pos:])
			}
		}
		return 0
	}
	pes := p[start:]
	payload, remaining, ok := audioPayload(pes)
	prev := a.frames
	a.frames = adtsFrames{valid: ok, remaining: remaining}
	a.frames.push(payload)
	stamp := (pts(pes[9:]) + offset) & clockMask
	var advance uint64
	if prev.complete() && a.frames.valid && a.frames.ticks > 0 {
		// Compare raw clocks for large resets, so repeated small overlaps
		// cannot be mistaken for a new time origin. Preserve forward gaps.
		ticks := uint64(prev.ticks)
		if jump := clockDelta(stamp, a.input+ticks); jump >= -clockResetTicks && jump <= clockResetTicks {
			advance = uint64(max(0, clockDelta(a.output+ticks, stamp)))
		}
	}
	a.input, a.output = stamp, (stamp+advance)&clockMask
	return advance
}

func (c *SpliceClock) video(pts, dts uint64) {
	if c.switching {
		step := max(c.frameTicks, 1)
		outgoingLead := clockDelta(c.maxPTS, c.lastDTS)
		incomingLead := clockDelta(pts, dts)
		c.offset = (c.lastDTS - dts + uint64(step+max(outgoingLead-incomingLead, 0))) & clockMask
		c.switching = false
		c.haveVideo = false
	}
	pts, dts = (pts+c.offset)&clockMask, (dts+c.offset)&clockMask
	delta := clockDelta(dts, c.lastDTS)
	if !c.haveVideo || delta < -clockResetTicks || delta > clockResetTicks {
		// FFmpeg corrects independent in-feed clock discontinuities over 0.5 s.
		c.maxPTS, c.frameTicks = pts, 0
	} else {
		if clockDelta(pts, c.maxPTS) > 0 {
			c.maxPTS = pts
		}
		if delta > 0 {
			c.frameTicks = delta
		}
	}
	c.lastDTS, c.haveVideo = dts, true
}

// Rewrite returns a copy only when a clock field needs to move. The input is
// shared with the standby replay buffer and must stay in its source clock.
func (c *SpliceClock) Rewrite(data []byte) []byte {
	if c.switching {
		data = fromRandomAccess(data)
	}
	out := data
	copied := false
	for i := 0; i+188 <= len(data); i += 188 {
		p := data[i : i+188]
		if p[0] != 0x47 || p[1]&0x80 != 0 {
			continue
		}
		pid := int(p[1]&31)<<8 | int(p[2])
		if pid != 256 && pid != 257 {
			continue
		}
		start, pcr := clockFields(p)
		hasPTS := start != 0
		hasDTS := hasPTS && p[start+7]&0x40 != 0 && p[start+8] >= 10 && start+19 <= 188
		if hasPTS && pid == 256 {
			v := pts(p[start+9:])
			d := v
			if hasDTS {
				d = pts(p[start+14:])
			}
			c.video(v, d)
		}
		offset := c.offset
		if pid == 257 {
			offset += c.audio.overlap(p, start, c.offset)
		}
		if offset == 0 || (!hasPTS && !pcr) {
			continue
		}
		if !copied {
			out = bytes.Clone(data)
			copied = true
		}
		p = out[i : i+188]
		if hasPTS {
			shiftPES(p[start+9:], offset)
			if hasDTS {
				shiftPES(p[start+14:], offset)
			}
		}
		if pcr {
			shiftPCR(p[6:12], c.offset)
		}
	}
	return out
}

// A short standby buffer can end before any keyframe. Pass its programme
// tables while awaiting the first decodable picture. Earlier audio/PCR still
// belongs to the replacement source clock and cannot be sent to this mux.
func fromRandomAccess(data []byte) []byte {
	var tables []byte
	for i := 0; i+188 <= len(data); i += 188 {
		p := data[i : i+188]
		if p[0] != 0x47 || p[1]&0x80 != 0 {
			continue
		}
		pid := int(p[1]&31)<<8 | int(p[2])
		switch pid {
		case 0, 4096:
			tables = append(tables, p...)
		case 256:
			if p[3]&0x20 != 0 && p[4] >= 1 && p[5]&0x40 != 0 {
				if start, _ := clockFields(p); start != 0 {
					if len(tables) == 0 {
						return data[i:]
					}
					return append(tables, data[i:]...)
				}
			}
		}
	}
	return tables
}

// Feed adapters emit complete PES timestamp fields and use video PID 256 for PCR.
func clockFields(p []byte) (pes int, pcr bool) {
	start := 4
	if p[3]&0x20 != 0 {
		start += 1 + int(p[4])
		if start > len(p) {
			return 0, false
		}
		pcr = p[4] >= 7 && p[5]&0x10 != 0
	}
	if p[1]&0x40 == 0 || p[3]&0x10 == 0 || start+14 > len(p) {
		return 0, pcr
	}
	pesHeader := p[start:]
	if pesHeader[0] != 0 || pesHeader[1] != 0 || pesHeader[2] != 1 || pesHeader[7]&0x80 == 0 || pesHeader[8] < 5 {
		return 0, pcr
	}
	return start, pcr
}

func shiftPCR(b []byte, offset uint64) {
	base := uint64(b[0])<<25 | uint64(b[1])<<17 | uint64(b[2])<<9 | uint64(b[3])<<1 | uint64(b[4]>>7)
	base += offset
	b[0], b[1], b[2], b[3] = byte(base>>25), byte(base>>17), byte(base>>9), byte(base>>1)
	b[4] = b[4]&0x7f | byte(base<<7) // retain the reserved bits and 27 MHz extension
}

func shiftPES(b []byte, offset uint64) {
	t := pts(b) + offset
	b[0] = b[0]&0xf1 | byte(t>>29)&0x0e
	b[1] = byte(t >> 22)
	b[2] = byte(t>>14)&0xfe | 1
	b[3] = byte(t >> 7)
	b[4] = byte(t<<1) | 1
}

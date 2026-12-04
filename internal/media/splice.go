package media

import "bytes"

// SpliceClock joins successive normalised feeds sent to the same output mux.
// At a replacement keyframe, place the new pictures after the last outgoing
// picture in presentation order, even if the decoder has it queued.
// A single offset preserves frame reordering and the relative A/V clock.
// Callers serialise access in the channel controller.
type SpliceClock struct {
	haveVideo, switching bool
	maxPTS, lastDTS      uint64
	frameTicks           int64
	offset               uint64
}

func (c *SpliceClock) Switch() {
	c.switching = c.haveVideo
	c.offset = 0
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
	if !c.haveVideo || delta < -45000 || delta > 45000 {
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
		if c.offset == 0 || (!hasPTS && !pcr) {
			continue
		}
		if !copied {
			out = bytes.Clone(data)
			copied = true
		}
		p = out[i : i+188]
		if hasPTS {
			shiftPES(p[start+9:], c.offset)
			if hasDTS {
				shiftPES(p[start+14:], c.offset)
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

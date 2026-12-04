package media

// MuxTimeline keeps one MPEG timestamp origin for the lifetime of a tuner.
// Each FFmpeg output process starts near zero. At a codec change, its first
// audio and video must follow the last pictures and AAC samples already sent.
type MuxTimeline struct {
	offset, next, lastVideoDTS uint64
	have, haveVideo            bool
	videoStep                  int64
}

// Next begins a new output process after the previous one has stopped.
func (c *MuxTimeline) Next() {
	c.offset = c.next
	c.haveVideo = false
}

// Apply operates on the mux reader's private, packet-aligned stdout buffer.
// Each 48 kHz AAC-LC access unit spans 1,920 ticks of the 90 kHz media clock.
func (c *MuxTimeline) Apply(data []byte) {
	for i := 0; i+188 <= len(data); i += 188 {
		p := data[i : i+188]
		if p[0] != 0x47 || p[1]&0x9f != 1 || p[2] > 1 {
			continue
		}
		start, pcr := clockFields(p)
		if pcr && c.offset != 0 {
			shiftPCR(p[6:12], c.offset)
		}
		if start == 0 {
			continue
		}
		pes := p[start:]
		step := int64(1920)
		if p[2] == 0 {
			dts := decodeTimestamp(pes)
			if delta := clockDelta(dts, c.lastVideoDTS); c.haveVideo && delta > 0 && delta <= 45000 {
				c.videoStep = delta
			}
			c.lastVideoDTS, c.haveVideo = dts, true
			step = max(1, c.videoStep)
		}
		if c.offset != 0 {
			shiftPES(pes[9:], c.offset)
			if pes[7]&0x40 != 0 && pes[8] >= 10 && len(pes) >= 19 {
				shiftPES(pes[14:], c.offset)
			}
		}
		end := (pts(pes[9:]) + uint64(step)) & clockMask
		if !c.have || clockDelta(end, c.next) > 0 {
			c.next, c.have = end, true
		}
	}
}

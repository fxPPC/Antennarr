package stream

// A new decoder can enter an open H.264 GOP at exact recovery. B pictures
// decoded after that point can still refer to pictures from before it. Keep
// their audio and tables for new viewers, and the complete GOP for viewers
// whose decoder already has its reference pictures. A nil return means that
// both branches receive the original frame.
func (f *transportFrames) coldFrame(tables []byte) []byte {
	if len(tables) > 0 {
		f.trimLeading, f.skippedVideo = false, false
		if f.recovery {
			f.recoveryPTS, f.trimLeading = videoPTS(f.frame)
		}
		return nil
	}
	if !f.trimLeading {
		return nil
	}
	stamp, ok := videoPTS(f.frame)
	if !ok {
		return nil
	}
	if (stamp-f.recoveryPTS)&(1<<32) != 0 {
		f.skippedVideo = true
		out := make([]byte, 0)
		for i := 0; i+tsPacket <= len(f.frame); i += tsPacket {
			p := f.frame[i : i+tsPacket]
			if p[1]&31 != 1 || p[2] != 0 {
				out = append(out, p...)
			}
		}
		return out
	}
	if !f.skippedVideo {
		return nil
	}
	f.skippedVideo = false
	// Signal the skipped video continuity counters on this viewer's branch.
	if f.frame[3]&0x20 != 0 && f.frame[4] > 0 {
		out := append([]byte(nil), f.frame...)
		out[5] |= 0x80
		return out
	}
	marker := make([]byte, tsPacket, tsPacket+len(f.frame))
	marker[0], marker[1], marker[3], marker[4], marker[5] = 0x47, 1, 0x20|((f.frame[3]-1)&15), 183, 0x80
	for i := 6; i < len(marker); i++ {
		marker[i] = 0xff
	}
	return append(marker, f.frame...)
}

func videoPTS(frame []byte) (uint64, bool) {
	if len(frame) < tsPacket {
		return 0, false
	}
	p := packetPayload(frame[:tsPacket])
	if len(p) < 14 || p[0] != 0 || p[1] != 0 || p[2] != 1 || p[7]&0x80 == 0 || p[8] < 5 {
		return 0, false
	}
	b := p[9:14]
	return uint64(b[0]&14)<<29 | uint64(b[1])<<22 | uint64(b[2]&254)<<14 | uint64(b[3])<<7 | uint64(b[4]>>1), true
}

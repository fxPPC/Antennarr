package media

import "antennarr/internal/avc"

// videoDamageRange identifies complete pictures after a closed H.264 refresh in
// our normalised TS. The caller feeds sample[:end] to FFprobe, preserving the
// original tables and packet offsets, and only trusts decoded frames from start.
// A cut final PES can make FFprobe attach a spurious error to an earlier B frame.
func videoDamageRange(sample []byte) (start, end int, ok bool) {
	if len(sample) > 4<<20 {
		return 0, 0, false
	}
	start, candidate := -1, -1
	var pictures, program int
	var h264 bool
	var prefix []byte
	for i := 0; i+188 <= len(sample); i += 188 {
		p := sample[i : i+188]
		if p[0] != 0x47 || p[1]&0x80 != 0 {
			return 0, 0, false
		}
		pid := int(p[1]&31)<<8 | int(p[2])
		offset := 4
		if p[3]&0x20 != 0 {
			offset += 1 + int(p[4])
		}
		if offset > 188 {
			return 0, 0, false
		}
		// A discontinuity can be carried on an adaptation-only packet.
		if pid == 256 && p[3]&0x20 != 0 && p[4] > 0 && p[5]&0x80 != 0 {
			start, candidate, pictures = -1, -1, 0
		}
		if p[3]&0x10 == 0 || offset == 188 {
			continue
		}
		first := p[1]&0x40 != 0
		if first && (pid == 0 || pid == 4096) {
			section := damageTable(p[offset:])
			if pid == 0 {
				next := damageProgram(section)
				if next != program {
					start, candidate, pictures, h264 = -1, -1, 0, false
				}
				program = next
			} else {
				h264 = damageH264Map(section, program)
				if !h264 {
					start, candidate, pictures = -1, -1, 0
				}
			}
			continue
		}
		if pid != 256 {
			continue
		}
		if first {
			pes, _ := clockFields(p)
			if pes == 0 || p[pes+3]&0xf0 != 0xe0 {
				return 0, 0, false
			}
			offset = pes + 9 + int(p[pes+8])
			if offset > 188 {
				return 0, 0, false
			}
			if candidate >= 0 && avc.Classify(prefix) == avc.IDR {
				start = candidate
			}
			if start >= 0 {
				pictures++
				end = i // the preceding video PES is now complete
			}
			candidate = -1
			if start < 0 && h264 && p[3]&0x20 != 0 && p[4] > 0 && p[5]&0x40 != 0 {
				candidate = i
				prefix = prefix[:0]
			}
		}
		if candidate >= 0 {
			n := min(188-offset, (64<<10)-len(prefix))
			prefix = append(prefix, p[offset:offset+n]...)
		}
	}
	if pictures < 12 {
		return 0, 0, false
	}
	return start, end, true
}

// The single-programme PAT and PMT from our FFmpeg mux fit in one packet.
// Drop their CRC and ignore stuffing when checking the declared streams.
func damageTable(payload []byte) []byte {
	offset := 1 + int(payload[0])
	if offset+8 > len(payload) {
		return nil
	}
	section := payload[offset:]
	length := 3 + (int(section[1]&15) << 8) + int(section[2])
	if section[1]&0x80 == 0 || section[5]&1 == 0 || length < 12 || length > len(section) {
		return nil
	}
	return section[:length-4]
}

func damageProgram(s []byte) int {
	if len(s) < 12 || s[0] != 0 {
		return 0
	}
	for i := 8; i+4 <= len(s); i += 4 {
		if s[i+2]&31 == 16 && s[i+3] == 0 { // PMT PID 4096
			return int(s[i])<<8 | int(s[i+1])
		}
	}
	return 0
}

func damageH264Map(s []byte, program int) bool {
	if program == 0 || len(s) < 12 || s[0] != 2 || int(s[3])<<8|int(s[4]) != program {
		return false
	}
	for i := 12 + (int(s[10]&15) << 8) + int(s[11]); i+5 <= len(s); {
		next := i + 5 + (int(s[i+3]&15) << 8) + int(s[i+4])
		if next > len(s) {
			return false
		}
		if s[i+1]&31 == 1 && s[i+2] == 0 { // video PID 256
			return s[i] == 0x1b
		}
		i = next
	}
	return false
}

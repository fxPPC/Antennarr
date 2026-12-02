package stream

import "bytes"

// Some HEVC feeds send decoder configuration only when the encoder changes.
// Keep the most recent complete VPS/SPS/PPS from this output. A clean IRAP can
// then initialise a new viewer even after the earlier GOP is no longer cached.
func (f *transportFrames) hevcTables() []byte {
	payload := videoPayload(f.frame)
	var parameters []byte
	var seen uint8
	for {
		i := bytes.Index(payload, []byte{0, 0, 1})
		if i < 0 || i+4 >= len(payload) {
			return nil
		}
		payload = payload[i+3:]
		end := bytes.Index(payload, []byte{0, 0, 1})
		if end < 0 {
			end = len(payload)
		}
		unit := payload[:end]
		if len(unit) < 2 {
			payload = payload[end:]
			continue
		}
		n := (unit[0] >> 1) & 63
		if n >= 32 && n <= 34 {
			if len(parameters)+4+len(unit) > 65532 {
				f.hevcConfig = nil
				return nil
			}
			parameters = append(parameters, 0, 0, 0, 1)
			parameters = append(parameters, unit...)
			seen |= 1 << (n - 32)
		}
		if n <= 31 {
			if seen != 0 {
				// Never mix a changed or incomplete set with an older encoder.
				f.hevcConfig = nil
				if seen == 7 {
					f.hevcConfig = parameters
				}
			}
			if n < 16 || n > 21 || len(f.hevcConfig) == 0 {
				return nil
			}
			if seen == 7 {
				return f.tables
			}
			// Only the joining viewer receives this preamble. The continuous
			// stream, including the original picture and its PCR, stays intact.
			return appendConfigPES(f.tables, f.hevcConfig, f.frame[3]&15)
		}
		payload = payload[end:]
	}
}

// A separate PES carries only parameter NALs. Its final continuity counter
// immediately precedes the first original video packet, including at wraparound.
func appendConfigPES(tables, parameters []byte, nextCounter byte) []byte {
	length := len(parameters) + 3
	pes := make([]byte, 9, 9+len(parameters))
	copy(pes, []byte{0, 0, 1, 0xe0, byte(length >> 8), byte(length), 0x80, 0, 0})
	pes = append(pes, parameters...)
	packets := (len(pes) + 183) / 184
	out := make([]byte, len(tables), len(tables)+packets*tsPacket)
	copy(out, tables)
	for n := 0; len(pes) > 0; n++ {
		var p [tsPacket]byte
		p[0], p[1], p[3] = 0x47, 0x01, 0x10|byte((int(nextCounter)-packets+n)&15)
		if n == 0 {
			p[1] |= 0x40
		}
		count := min(len(pes), 184)
		if count < 184 {
			p[3] |= 0x20
			p[4] = byte(183 - count)
			for i := 6; i < tsPacket-count; i++ {
				p[i] = 0xff
			}
		}
		copy(p[tsPacket-count:], pes[:count])
		out = append(out, p[:]...)
		pes = pes[count:]
	}
	return out
}

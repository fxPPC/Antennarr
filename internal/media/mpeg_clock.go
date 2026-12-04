package media

const clockMask = (1 << 33) - 1

// MPEG-TS uses a 33-bit 90 kHz clock. Subtract across an ordinary wrap.
func clockDelta(a, b uint64) int64 {
	return int64((a-b+1<<32)&clockMask) - 1<<32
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

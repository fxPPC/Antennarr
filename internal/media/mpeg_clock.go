package media

const clockMask = (1 << 33) - 1

// MPEG-TS uses a 33-bit 90 kHz clock. Subtract across an ordinary wrap.
func clockDelta(a, b uint64) int64 {
	return int64((a-b+1<<32)&clockMask) - 1<<32
}

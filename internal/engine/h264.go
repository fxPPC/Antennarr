package engine

import "antennarr/internal/avc"

// Each normalised video PES is one access unit. Keep only its prefix, since
// large slices carry no additional entry-point information. The absolute byte
// positions do not retain any media once the ordinary replay ring expires.
type h264Points struct {
	next, candidate, idr, recovery int64
	prefix                         []byte
}

func (a *h264Points) scan(data []byte) {
	const limit = 64 << 10
	for i := 0; i+188 <= len(data); i += 188 {
		p := data[i : i+188]
		a.next += 188
		if p[0] != 0x47 || p[1]&0x9f != 1 || p[2] != 0 || p[3]&0x10 == 0 {
			continue
		}
		start := 4
		if p[3]&0x20 != 0 {
			start += 1 + int(p[4])
		}
		if start >= 188 {
			continue
		}
		if p[1]&0x40 != 0 {
			a.finish()
			if p[3]&0x20 == 0 || p[4] == 0 || p[5]&0x40 == 0 || start+9 > 188 ||
				p[start] != 0 || p[start+1] != 0 || p[start+2] != 1 {
				continue
			}
			start += 9 + int(p[start+8])
			if start > 188 {
				continue
			}
			a.candidate = a.next // byte position directly after the first packet
		}
		if a.candidate != 0 {
			a.prefix = append(a.prefix, p[start:start+min(188-start, limit-len(a.prefix))]...)
			if len(a.prefix) == limit {
				a.finish()
			}
		}
	}
}

func (a *h264Points) finish() {
	if a.candidate == 0 {
		return
	}
	switch avc.Classify(a.prefix) {
	case avc.IDR:
		a.idr = a.candidate
	case avc.Recovery:
		a.recovery = a.candidate
	}
	a.candidate = 0
	a.prefix = a.prefix[:0]
}

func (f *feed) h264Point() (int64, avc.Access) {
	first := f.h264.next - int64(f.ringBytes)
	if f.h264.idr != 0 && f.h264.idr > first {
		return f.h264.idr - first - 188, avc.IDR
	}
	if f.h264.recovery != 0 && f.h264.recovery > first {
		return f.h264.recovery - first - 188, avc.Recovery
	}
	return 0, avc.None
}

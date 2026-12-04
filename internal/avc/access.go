// Package avc identifies decoder entry points in FFmpeg's Annex B H.264 output.
package avc

import "bytes"

type Access byte

const (
	None Access = iota
	Recovery
	IDR
)

// Classify requires in-band SPS and PPS before the first slice. A recovery SEI
// is a cold entry point only when recovery is immediate and exact at an I slice.
// It cannot clear the previous encoder's reference pictures in a running decoder.
func Classify(data []byte) Access {
	// Scan only headers. An oversized user-data SEI before the first slice
	// must not turn an access check into work proportional to the whole frame.
	data = data[:min(len(data), 64<<10)]
	var sps, pps, recovery bool
	for {
		start := bytes.Index(data, []byte{0, 0, 1})
		if start < 0 || start+3 >= len(data) {
			return None
		}
		unit := data[start+3:]
		end := bytes.Index(unit, []byte{0, 0, 1})
		if end >= 0 {
			data = unit[end:]
			unit = unit[:end]
		} else {
			data = nil
		}
		if len(unit) < 2 || unit[0]&0x80 != 0 {
			return None
		}
		switch unit[0] & 31 {
		case 6:
			recovery = recovery || immediateRecovery(unit[1:])
		case 7:
			sps = true
		case 8:
			pps = true
		case 5:
			if sps && pps {
				return IDR
			}
			return None
		case 1, 2, 3, 4:
			if unit[0]&31 == 1 && sps && pps && recovery && intraSlice(unit[1:]) {
				return Recovery
			}
			return None
		}
	}
}

// Unescape only the SEI. All sizes come from the bounded access-unit prefix.
func immediateRecovery(data []byte) bool {
	if bytes.Contains(data, []byte{0, 0, 3}) {
		data = bytes.ReplaceAll(data, []byte{0, 0, 3}, []byte{0, 0})
	}
	for len(data) >= 3 {
		value := func() int {
			n := 0
			for len(data) > 0 {
				b := data[0]
				data = data[1:]
				n += int(b)
				if b != 255 {
					break
				}
			}
			return n
		}
		kind, size := value(), value()
		if size > len(data) {
			return false
		}
		// recovery_frame_cnt=ue(0), exact_match_flag=1.
		if kind == 6 && size > 0 && data[0]&0xc0 == 0xc0 {
			return true
		}
		data = data[size:]
	}
	return false
}

func intraSlice(data []byte) bool {
	// first_mb_in_slice=ue(0) starts the access unit. The next ue(v)
	// is slice_type: 2 and 7 both denote I slices (011 and 0001000).
	return len(data) > 0 && (data[0]&0xf0 == 0xb0 || data[0] == 0x88)
}

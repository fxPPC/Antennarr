package media

import "encoding/binary"

// FFmpeg's stdout reads can split one encoded AAC PES. Keep its tail private
// until complete, so even a killed or timed-out mux cannot leave a recorder
// with the start of a frame that the next mux cannot finish.
type audioPacketBuffer struct {
	remaining int
	pending   []byte
}

func (a *audioPacketBuffer) push(data []byte, emit func([]byte)) bool {
	safe := 0
	for i := 0; i+188 <= len(data); i += 188 {
		p := data[i : i+188]
		if p[0] != 0x47 {
			return false
		}
		if p[1]&0x9f == 1 && p[2] == 1 && p[3]&0x10 != 0 {
			pos := 4
			if p[3]&0x20 != 0 {
				pos += 1 + int(p[4])
			}
			if pos > len(p) {
				return false
			}
			if p[1]&0x40 != 0 {
				if a.remaining != 0 || pos+6 > len(p) {
					return false
				}
				a.remaining = 6 + int(binary.BigEndian.Uint16(p[pos+4:]))
			}
			a.remaining = max(0, a.remaining-(len(p)-pos))
		}
		if a.remaining == 0 {
			safe = i + 188
		}
	}
	if safe > 0 {
		if len(a.pending) == 0 {
			emit(data[:safe])
		} else {
			a.pending = append(a.pending, data[:safe]...)
			emit(a.pending)
			a.pending = a.pending[:0]
		}
	}
	// The PES length is 16 bits. Allow room for TS headers and intervening
	// programme tables, and reject a malformed local encoder output.
	if len(a.pending)+len(data)-safe > 128<<10 {
		return false
	}
	a.pending = append(a.pending, data[safe:]...)
	return true
}

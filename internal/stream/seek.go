package stream

import (
	"bytes"
	"encoding/binary"
)

// A DVR can start a second decoder at any video PES, long after the HTTP
// viewer joined. Keep one *matching*, in-band H.264 configuration per mux.
// A seek still needs the next independent picture for a complete image.
type seekHeaders struct {
	params []byte
	pps    uint
	extra  byte // additional payload packets on the video PID, modulo 16
}

// Read the small unsigned Exp-Golomb fields at the start of an H.264 NAL.
// The identifiers below are at most 255. Truncated fields are never zero IDs.
func readUE(b []byte, bit *int) (uint, bool) {
	n := 0
	for {
		if *bit >= len(b)*8 || n > 8 {
			return 0, false
		}
		one := b[*bit/8]&(128>>(*bit%8)) != 0
		*bit++
		if one {
			break
		}
		n++
	}
	v := uint(1)
	for ; n > 0; n-- {
		if *bit >= len(b)*8 {
			return 0, false
		}
		v = v<<1 | uint((b[*bit/8]>>(7-*bit%8))&1)
		*bit++
	}
	return v - 1, true
}

// Learn a complete SPS/PPS pair from a single access unit. Never combine
// headers from different pictures. A partial update invalidates the cache.
func (s *seekHeaders) prefix(data []byte) (at int, params []byte) {
	var sps, pps []byte
	var firstSEI, changed bool
	pos := 0
	for {
		i := bytes.Index(data[pos:], []byte{0, 0, 1})
		if i < 0 {
			return 0, nil
		}
		i += pos + 3
		if i >= len(data) {
			return 0, nil
		}
		end := bytes.Index(data[i:], []byte{0, 0, 1})
		if end < 0 {
			end = len(data)
		} else {
			end += i
		}
		pos = end
		nal := bytes.TrimRight(data[i:end], "\x00")
		if len(nal) < 2 || nal[0]&128 != 0 {
			s.params = nil
			return 0, nil
		}
		switch nal[0] & 31 {
		case 9: // leave the access unit delimiter first
			at = end
			if at > 0 && data[at-1] == 0 {
				at--
			}
		case 6:
			if sps == nil {
				firstSEI = true
			}
		case 7, 8:
			changed = true
			s.params = nil
			if nal[0]&31 == 7 {
				if sps != nil {
					return 0, nil
				}
				sps = nal
			} else {
				if pps != nil {
					return 0, nil
				}
				pps = nal
			}
		case 1, 5:
			bit := 8
			mb, ok := readUE(nal, &bit)
			if !ok || mb != 0 {
				return 0, nil
			}
			if typ, ok := readUE(nal, &bit); !ok || typ > 9 {
				return 0, nil
			}
			slice, ok := readUE(nal, &bit)
			if !ok || slice > 255 {
				return 0, nil
			}
			if changed {
				if len(sps) < 5 || len(pps) < 2 || len(sps)+len(pps)+8 > 182 {
					return 0, nil
				}
				bit = 32
				seq, ok := readUE(sps, &bit)
				if !ok || seq > 31 {
					return 0, nil
				}
				bit = 8
				pic, ok := readUE(pps, &bit)
				if !ok || pic != slice {
					return 0, nil
				}
				ref, ok := readUE(pps, &bit)
				if !ok || ref != seq {
					return 0, nil
				}
				s.pps = pic
				for _, n := range [][]byte{sps, pps} {
					s.params = append(s.params, 0, 0, 0, 1)
					s.params = append(s.params, n...)
				}
				// Buffering-period SEI may precede the SPS it needs. Supply a copy
				// before that SEI even to an already connected recorder.
				if !firstSEI {
					return 0, nil
				}
			}
			if s.pps == slice {
				return at, s.params
			}
			return 0, nil
		}
	}
}

// Insert inside the *same* PES, preserving its PTS, DTS, PCR, and random
// access flags. Only the displaced tail needs a continuation packet. The
// manager owns this frame and copies it before the next transport read.
func (s *seekHeaders) prepare(frame []byte, random bool) []byte {
	p := frame[:tsPacket]
	b := packetPayload(p)
	if len(b) < 9 || !bytes.HasPrefix(b, []byte{0, 0, 1, 0xe0}) || 9+int(b[8]) > len(b) {
		s.params = nil
		return s.counters(frame)
	}
	header := 9 + int(b[8])
	data := b[header:]
	if random {
		// A replacement never inherits an earlier encoder's parameter sets.
		s.params = nil
		data = collectVideoPayload(frame, 64<<10)
	}
	before := *s
	at, params := s.prefix(data)
	// A leading SEI (for example, caption metadata) can move the slice
	// header into a later packet. Only gather a larger prefix on a miss.
	if !random && len(params) == 0 && len(frame) > tsPacket {
		// A NAL truncated at the packet edge can invalidate a valid pair
		// during the fast path. Reparse from the original state.
		*s = before
		at, params = s.prefix(collectVideoPayload(frame, 64<<10))
	}
	off := header + at
	n := len(params)
	if n == 0 || off > len(b) || len(frame) > maxFrame-tsPacket {
		return s.counters(frame)
	}
	if size := int(binary.BigEndian.Uint16(b[4:6])); size > 0 {
		if size+n > 65535 {
			return s.counters(frame)
		}
		binary.BigEndian.PutUint16(b[4:6], uint16(size+n))
	}
	var tail [tsPacket]byte
	tail[0], tail[1], tail[3] = 0x47, 1, 0x30|(p[3]&15)
	tail[4] = byte(183 - n)
	for j := 6; j < tsPacket-n; j++ {
		tail[j] = 0xff
	}
	// A small P-picture (e.g. a static slate) can be shorter than its
	// parameters. Spill the remaining parameters before the original bytes.
	fit := min(n, len(b)-off)
	copy(tail[tsPacket-n:], params[fit:])
	copy(tail[tsPacket-fit:], b[len(b)-fit:])
	copy(b[off+fit:], b[off:])
	copy(b[off:], params)
	p[3] = (p[3] & 0xf0) | ((p[3] + s.extra) & 15)
	s.extra = (s.extra + 1) & 15
	frame = append(frame, tail[:]...)
	copy(frame[2*tsPacket:], frame[tsPacket:len(frame)-tsPacket])
	copy(frame[tsPacket:], tail[:])
	s.counters(frame[tsPacket:])
	return frame
}

func (s *seekHeaders) counters(frame []byte) []byte {
	if s.extra != 0 {
		for i := 0; i+tsPacket <= len(frame); i += tsPacket {
			p := frame[i:]
			if p[1]&31 == 1 && p[2] == 0 {
				p[3] = (p[3] & 0xf0) | ((p[3] + s.extra) & 15)
			}
		}
	}
	return frame
}

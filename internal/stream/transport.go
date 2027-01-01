// Transport output is produced by our FFmpeg muxers, with one programme, a
// video access unit per PES, video PID 256, and PMT PID 4096. Publish complete
// access units so timer expiry between HTTP writes leaves a complete picture.
package stream

import (
	"antennarr/internal/avc"
	"bytes"
)

const (
	tsPacket  = 188
	maxFrame  = 8 << 20
	maxReplay = 4 << 20
)

type transportFrames struct {
	seek                                seekHeaders
	frame                               []byte
	pat, pmt                            []byte
	tables                              []byte
	hevcConfig                          []byte
	videoType                           byte
	haveVideo, random                   bool
	recovery, trimLeading, skippedVideo bool
	recoveryPTS                         uint64
}

func packetPayload(p []byte) []byte {
	if p[3]&0x10 == 0 {
		return nil
	}
	start := 4
	if p[3]&0x20 != 0 {
		start += 1 + int(p[4])
	}
	if start >= len(p) {
		return nil
	}
	return p[start:]
}

// The local output PMT (one video and one audio stream) fits one TS packet.
func videoTypeInPMT(p []byte) byte {
	b := packetPayload(p)
	if len(b) == 0 || int(b[0])+1 >= len(b) {
		return 0
	}
	b = b[1+int(b[0]):]
	if len(b) < 16 || b[0] != 2 {
		return 0
	}
	end := 3 + int(b[1]&15)*256 + int(b[2]) - 4
	if end > len(b) {
		return 0
	}
	i := 12 + int(b[10]&15)*256 + int(b[11])
	for i+5 <= end {
		if b[i+1]&31 == 1 && b[i+2] == 0 {
			return b[i]
		}
		i += 5 + int(b[i+3]&15)*256 + int(b[i+4])
	}
	return 0
}

func (f *transportFrames) push(data []byte, emit func(frame, tables, cold []byte), reset func()) {
	for len(data) >= tsPacket {
		p := data[:tsPacket]
		data = data[tsPacket:]
		if p[0] != 0x47 || p[1]&0x80 != 0 {
			f.haveVideo = false
			f.frame = f.frame[:0]
			f.hevcConfig = nil
			f.seek = seekHeaders{}
			reset()
			continue
		}
		pid := int(p[1]&31)<<8 | int(p[2])
		first := p[1]&0x40 != 0
		switch {
		case pid == 0 && first:
			f.pat = append(f.pat[:0], p...)
		case pid == 4096 && first:
			codec := videoTypeInPMT(p)
			if f.videoType != 0 && codec != f.videoType {
				f.haveVideo = false
				f.frame = f.frame[:0]
				f.hevcConfig = nil
				f.seek = seekHeaders{}
				reset()
			}
			f.videoType = codec
			f.pmt = append(f.pmt[:0], p...)
		case pid == 256 && first:
			discontinuity := p[3]&0x20 != 0 && p[4] > 0 && p[5]&0x80 != 0
			if discontinuity {
				f.hevcConfig = nil
				f.seek = seekHeaders{}
				reset()
			} else if f.haveVideo {
				var tables []byte
				if f.videoType == 0x1b {
					f.frame = f.seek.prepare(f.frame, f.random)
				}
				if f.random && len(f.tables) > 0 {
					tables = f.startTables()
				}
				emit(f.frame, tables, f.coldFrame(tables))
			}
			f.frame = f.frame[:0]
			f.haveVideo = true
			f.random = p[3]&0x20 != 0 && p[4] > 0 && p[5]&0x40 != 0
			f.tables = f.tables[:0]
			if f.random && len(f.pat) > 0 && len(f.pmt) > 0 {
				f.tables = append(f.tables, f.pat...)
				f.tables = append(f.tables, f.pmt...)
			}
		}
		if !f.haveVideo {
			continue
		}
		if len(f.frame)+tsPacket > maxFrame {
			f.haveVideo = false
			f.frame = nil
			f.hevcConfig = nil
			f.seek = seekHeaders{}
			reset()
			continue
		}
		f.frame = append(f.frame, p...)
	}
}

// A transport random-access flag alone does not establish that the decoder
// headers accompanied the picture. The MPEG-TS muxer copies container-supplied
// parameter sets to IDR pictures. Inspect the resulting Annex B stream across
// packet boundaries, after any MP4-to-Annex-B conversion.
func (f *transportFrames) startTables() []byte {
	f.recovery = false
	if f.videoType == 0x24 {
		return f.hevcTables()
	}
	if f.videoType != 0x1b && f.videoType != 1 && f.videoType != 2 {
		if f.videoType == 0 {
			return nil
		}
		return f.tables
	}
	elementary := videoPayload(f.frame)
	// Recovery metadata must occur before the first H.264 slice. Bound the
	// extra inspection of open GOPs to the same prefix as the input adapter.
	prefix := elementary[:min(len(elementary), 64<<10)]
	var sequence, picture, earlySEI bool
	var parameters []byte
	for {
		i := bytes.Index(elementary, []byte{0, 0, 1})
		if i < 0 || i+3 >= len(elementary) {
			return nil
		}
		elementary = elementary[i+3:]
		if f.videoType == 0x1b {
			switch elementary[0] & 31 {
			case 6:
				// Broadcast encoders can put buffering-period SEI before its
				// SPS. A decoder joining here needs that SPS before the SEI.
				if !sequence {
					earlySEI = true
				}
			case 7, 8:
				if elementary[0]&31 == 7 {
					sequence = true
				} else {
					picture = true
				}
				if earlySEI {
					end := bytes.Index(elementary[1:], []byte{0, 0, 1})
					if end < 0 || len(parameters)+end+5 > 65532 {
						return nil
					}
					parameters = append(parameters, 0, 0, 0, 1)
					parameters = append(parameters, elementary[:end+1]...)
					elementary = elementary[end+1:]
					continue
				}
			case 1:
				if avc.Classify(prefix) != avc.Recovery {
					return nil
				}
				if _, ok := videoPTS(f.frame); !ok {
					return nil
				}
				f.recovery = true
				fallthrough
			case 5:
				if !sequence || !picture {
					return nil
				}
				if earlySEI {
					return appendConfigPES(f.tables, parameters, f.frame[3]&15)
				}
				return f.tables
			}
		} else {
			switch elementary[0] {
			case 0xb3:
				sequence = true
			case 0:
				if sequence && len(elementary) >= 3 && (elementary[2]>>3)&7 == 1 {
					return f.tables
				}
				return nil
			}
		}
		elementary = elementary[1:]
	}
}

func videoPayload(frame []byte) []byte {
	return collectVideoPayload(frame, 0)
}

func videoPrefix(frame []byte) []byte {
	return collectVideoPayload(frame, thumbnailPrefix)
}

func collectVideoPayload(frame []byte, limit int) []byte {
	var elementary []byte
	for i := 0; i+tsPacket <= len(frame); i += tsPacket {
		p := frame[i : i+tsPacket]
		if p[1]&31 != 1 || p[2] != 0 {
			continue
		}
		b := packetPayload(p)
		if p[1]&0x40 != 0 {
			if len(b) < 9 || !bytes.HasPrefix(b, []byte{0, 0, 1}) || 9+int(b[8]) > len(b) {
				return nil
			}
			b = b[9+int(b[8]):]
		}
		if limit > 0 && len(elementary)+len(b) >= limit {
			return append(elementary, b[:limit-len(elementary)]...)
		}
		elementary = append(elementary, b...)
	}
	return elementary
}

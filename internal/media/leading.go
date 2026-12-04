package media

// RecoveryPictures drops only the leading H.264 pictures of the first open GOP
// after a join. Those pictures present before its intra picture and can depend
// on the previous GOP. Audio, tables, and later B-picture ordering are preserved.
type RecoveryPictures struct {
	active, anchored, drop bool
	pts                    uint64
	skipped                byte
}

func (r *RecoveryPictures) Start() { *r = RecoveryPictures{active: true} }

func (r *RecoveryPictures) Filter(data []byte) []byte {
	if !r.active && r.skipped == 0 {
		return data
	}
	var out []byte
	for i := 0; i+188 <= len(data); i += 188 {
		p := data[i : i+188]
		video := p[0] == 0x47 && p[1]&0x9f == 1 && p[2] == 0
		if video && r.active {
			if start, _ := clockFields(p); start != 0 {
				stamp := pts(p[start+9:])
				if !r.anchored {
					r.pts, r.anchored = stamp, true
				} else {
					r.drop = clockDelta(stamp, r.pts) < 0
					if !r.drop {
						r.active = false
					}
				}
			}
		}
		if video && (r.drop || r.skipped != 0) {
			if out == nil {
				out = make([]byte, 0, len(data))
				out = append(out, data[:i]...)
			}
			if r.drop {
				if p[3]&0x10 != 0 {
					r.skipped = (r.skipped + 1) & 15
				}
				continue
			}
			out = append(out, p...)
			j := len(out) - 188 + 3
			out[j] = p[3]&0xf0 | (p[3]-r.skipped)&15
		} else if out != nil {
			out = append(out, p...)
		}
	}
	if out == nil {
		return data
	}
	return out
}

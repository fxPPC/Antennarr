package engine

import (
	"antennarr/internal/media"
	"time"
)

// FFmpeg emits one normalised video PES per picture. A read can end midway
// through a slice, and the PES length for video is usually unspecified. Keep
// one picture until the next video start proves the previous one is complete.
// Reset the buffer on every handoff, before advancing the shared splice clock.
type h264Boundary struct {
	pending    []byte
	leading    media.RecoveryPictures
	needAccess bool
	waitSince  time.Time
}

const maxH264Picture = 4 << 20 // same bound as the standby replay ring

// A feed can keep sending data without ever supplying a usable picture.
// Give it the ordinary output-stall window before trying another source.
func (b *h264Boundary) expired(now time.Time) bool {
	if b.waitSince.IsZero() {
		b.waitSince = now
	}
	return now.Sub(b.waitSince) >= 5*time.Second
}

func (b *h264Boundary) push(data []byte) []byte {
	var out []byte
	for i := 0; i+188 <= len(data); i += 188 {
		p := data[i : i+188]
		video := p[0] == 0x47 && p[1]&0x9f == 1 && p[2] == 0
		start := video && p[1]&0x40 != 0 && p[3]&0x10 != 0
		if start && len(b.pending) != 0 {
			if b.needAccess {
				// A transport random-access flag alone does not guarantee
				// that the new encoder supplied its parameter sets.
				var points h264Points
				points.scan(b.pending)
				points.finish()
				b.needAccess = points.idr == 0 && points.recovery == 0
				if !b.needAccess {
					b.waitSince = time.Time{}
					// The first usable entry point may arrive after replay.
					// Anchor the filter to the picture we actually accept.
					if points.recovery != 0 {
						b.leading.Start()
					}
				}
			}
			if !b.needAccess {
				// Send owns its input asynchronously. Never reuse its bytes.
				out = append(out, b.leading.Filter(b.pending)...)
			}
			b.pending = b.pending[:0]
		}
		if !start && len(b.pending) == 0 {
			// Let the demuxer see the replay's programme tables. Ignore
			// orphaned video continuations before the first picture.
			if !video {
				out = append(out, p...)
			}
			continue
		}
		if len(b.pending)+188 > maxH264Picture {
			// Do not grow without limit or resume on dependent pictures.
			b.pending = nil
			b.leading = media.RecoveryPictures{}
			b.needAccess = true
			continue
		}
		// Preserve packet order, including interleaved audio and tables.
		b.pending = append(b.pending, p...)
	}
	return out
}

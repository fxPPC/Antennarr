package media

import (
	"context"
	"errors"
	"time"
)

// The input adapter paces demuxed packets, but a source with different audio
// and video clock rates can still run fast after the mux encodes audio. Pace
// the final transport stream against both outgoing tracks, independent of fps
// and bitrate. A small, fixed burst lets clients acquire the first frames.
const outputBurst = 500 * time.Millisecond

type outputPacer struct {
	video, audio outputTrack
	timer        *time.Timer
}

type outputTrack struct {
	stamp uint64
	due   time.Time
}

// deadline returns the earliest safe delivery time for a chunk. FFmpeg writes
// video on PID 256 and audio on 257. Prefer decode time for reordered video.
func (p *outputPacer) deadline(data []byte, now time.Time) (time.Time, bool) {
	due := now
	for i := 0; i+188 <= len(data); i += 188 {
		packet := data[i : i+188]
		if packet[0] != 0x47 || packet[1]&0x9f != 1 {
			continue
		}
		var track *outputTrack
		switch packet[2] {
		case 0:
			track = &p.video
		case 1:
			track = &p.audio
		default:
			continue
		}
		pos := timedPES(packet)
		if pos == 0 {
			continue
		}
		stamp := decodeTimestamp(packet[pos:])
		if track.due.IsZero() {
			track.stamp, track.due = stamp, now.Add(-outputBurst)
			continue
		}
		delta := clockDelta(stamp, track.stamp)
		// A few earlier PTS are normal on tracks without explicit DTS.
		// A large reversal, or a jump far into the future, cannot be
		// released to the DVR or allowed to block its tuner indefinitely.
		if delta < -2*90000 {
			return time.Time{}, false
		}
		if delta <= 0 {
			continue
		}
		track.stamp = stamp
		track.due = track.due.Add(time.Duration(delta) * time.Second / 90000)
		if floor := now.Add(-outputBurst); track.due.Before(floor) {
			track.due = floor
		}
		if track.due.Sub(now) > 2*time.Second {
			return time.Time{}, false
		}
		if due.Before(track.due) {
			due = track.due
		}
	}
	return due, true
}

func (p *outputPacer) wait(ctx context.Context, data []byte) error {
	due, valid := p.deadline(data, time.Now())
	if !valid {
		return errors.New("output media clock discontinuity")
	}
	delay := time.Until(due)
	if delay <= 0 {
		return ctx.Err()
	}
	if p.timer == nil {
		p.timer = time.NewTimer(delay)
	} else {
		p.timer.Reset(delay)
	}
	select {
	case <-p.timer.C:
		return nil
	case <-ctx.Done():
		p.timer.Stop()
		return ctx.Err()
	}
}

// timedPES locates the timestamp header in a complete 188-byte packet.
func timedPES(p []byte) int {
	start := 4
	if p[3]&0x20 != 0 {
		start += 1 + int(p[4])
	}
	if p[1]&0x40 == 0 || p[3]&0x10 == 0 || start+14 > len(p) {
		return 0
	}
	pes := p[start:]
	if pes[0] != 0 || pes[1] != 0 || pes[2] != 1 || pes[7]&0x80 == 0 || pes[8] < 5 {
		return 0
	}
	return start
}

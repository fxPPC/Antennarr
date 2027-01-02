package engine

import (
	"bytes"
	"math/rand/v2"
	"sync"
	"time"

	"antennarr/internal/avc"
	"antennarr/internal/media"
)

type videoWindow struct{ start, end int64 }

type videoDamageHistory struct {
	next         time.Time
	first        time.Time
	firstEnd     int64
	pendingUntil time.Time
}

// Two scans of the same rolling buffer can report the same lost picture.
// Use disjoint byte ranges from this feed's counter to establish recurrence.
func (d *videoDamageHistory) confirm(w videoWindow, now time.Time) bool {
	if !d.first.IsZero() && now.Sub(d.first) < 5*time.Minute {
		return w.start >= d.firstEnd
	}
	d.first, d.firstEnd = now, w.end
	d.next = now.Add(6*time.Second + rand.N(4*time.Second))
	return false
}

// Vary the sampling phase so the tuner does not continually inspect the same
// part of a periodic broadcast or GOP. Runs without a confirmed IDR can still
// be inconclusive. A single affected sample earns more frequent observation.
func (d *videoDamageHistory) schedule(now time.Time) {
	if !d.first.IsZero() && now.Sub(d.first) < 5*time.Minute {
		d.next = now.Add(6*time.Second + rand.N(4*time.Second))
		return
	}
	d.first = time.Time{}
	d.next = now.Add(18*time.Second + rand.N(12*time.Second))
}

func (e *Engine) checkVideo(f *feed, now time.Time, workers *sync.WaitGroup, events chan<- event, hasStandby bool) {
	if !f.ready || f.info.Codec != "h264" || e.Binary == "" || f.ringBytes > 4<<20 {
		return
	}
	if hasStandby && f.videoDamage.next.IsZero() {
		f.videoDamage.next = now.Add(5*time.Second + rand.N(3*time.Second))
	}
	damage := hasStandby && !now.Before(f.videoDamage.next)
	clockDue := !now.Before(f.nextPresentationCheck)
	if !clockDue && !damage {
		return
	}
	reorders := f.analyzer.Snapshot().VideoReorders
	clock := clockDue && reorders-f.checkedReorders >= 3
	if !clock && !damage {
		return
	}
	check := media.TryLiveVideoCheck(clock, damage)
	if check == nil {
		// Preserve any pending evidence until a decoder admits this feed.
		if clock {
			f.nextPresentationCheck = now.Add(250 * time.Millisecond)
		}
		if damage {
			f.videoDamage.next = now.Add(250 * time.Millisecond)
		}
		return
	}
	if clock {
		f.checkedReorders = reorders
		f.nextPresentationCheck = now.Add(10 * time.Second)
	}
	if damage {
		f.videoDamage.schedule(now)
	}
	// The replay ring owns immutable chunks. The worker copies and decodes
	// them outside the output loop. Use feed-local, absolute byte positions.
	chunks := make([][]byte, len(f.ring))
	for i, c := range f.ring {
		chunks[i] = c.data
	}
	window := videoWindow{start: f.h264.next - int64(f.ringBytes), end: f.h264.next}
	workers.Go(func() {
		var sample []byte
		if f.ctx.Err() == nil {
			sample = bytes.Join(chunks, nil)
		}
		result := event{f: f}
		switch check(f.ctx, e.Binary, sample) {
		case media.VideoRewind:
			result.presentationFault = true
		case media.VideoDamaged:
			result.damagedWindow = window
		default:
			return
		}
		// Release the decoder before queuing the event. Cancellation of a
		// retired source also releases a reporter waiting on this tuner.
		select {
		case events <- result:
		case <-f.ctx.Done():
		}
	})
}

// Do not abandon a working connection for a standby repeating its own
// pictures. Loss of transport still follows the normal stall recovery path.
func videoAlternate(f *feed, now time.Time) bool {
	if f == nil || !f.ready || f.loops.Suspect() || f.unhealthy(now) {
		return false
	}
	_, kind := f.h264Point()
	return f.info.Codec != "h264" || kind != avc.None
}

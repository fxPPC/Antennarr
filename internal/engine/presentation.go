package engine

import (
	"bytes"
	"sync"
	"time"

	"antennarr/internal/media"
)

func (e *Engine) checkPresentation(f *feed, now time.Time, workers *sync.WaitGroup, events chan<- event) {
	if !f.ready || f.info.Codec != "h264" || e.Binary == "" || now.Before(f.nextPresentationCheck) || f.ringBytes > 4<<20 {
		return
	}
	reorders := f.analyzer.Snapshot().VideoReorders
	if reorders-f.checkedReorders < 3 {
		return
	}
	check := media.TryLivePresentationCheck()
	if check == nil {
		// Preserve the hints until a decoder actually admits this feed.
		f.nextPresentationCheck = now.Add(250 * time.Millisecond)
		return
	}
	f.checkedReorders = reorders
	f.nextPresentationCheck = now.Add(10 * time.Second)
	// The replay ring owns immutable chunks. The worker takes a bounded snapshot
	// without copying or decoding media on the channel's output loop.
	chunks := make([][]byte, len(f.ring))
	for i, c := range f.ring {
		chunks[i] = c.data
	}
	workers.Go(func() {
		var sample []byte
		if f.ctx.Err() == nil {
			sample = bytes.Join(chunks, nil)
		}
		if check(f.ctx, e.Binary, sample) {
			// The decoder is free before reporting to a possibly busy tuner.
			// Cancelling the retired feed also releases a blocked reporter.
			select {
			case events <- event{f: f, presentationFault: true}:
			case <-f.ctx.Done():
			}
		}
	})
}

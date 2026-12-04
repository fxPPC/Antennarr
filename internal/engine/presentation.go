package engine

import (
	"bytes"
	"sync"
	"time"

	"antennarr/internal/media"
)

func (e *Engine) checkPresentation(f *feed, now time.Time, workers *sync.WaitGroup, send func(event)) {
	if !f.ready || f.info.Codec != "h264" || e.Binary == "" || now.Before(f.nextPresentationCheck) || f.ringBytes > 4<<20 {
		return
	}
	reorders := f.analyzer.Snapshot().VideoReorders
	if reorders-f.checkedReorders < 3 || !e.presentationBusy.CompareAndSwap(false, true) {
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
		defer e.presentationBusy.Store(false)
		if f.ctx.Err() == nil && media.PresentationRewinds(f.ctx, e.Binary, bytes.Join(chunks, nil)) {
			send(event{f: f, presentationFault: true})
		}
	})
}

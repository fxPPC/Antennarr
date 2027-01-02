package stream

import (
	"sync"
	"time"
)

// Connection is one active HTTP response. Successful flushes describe the
// server boundary, not playback on a device. No client or upstream identity
// is retained. Negative timing values indicate no successful flush yet.
type Connection struct {
	ViewerID         uint64 `json:"viewer_id"`
	Join             string `json:"join"`
	AdmissionWaitMS  int64  `json:"admission_wait_ms"`
	DurationMS       int64  `json:"duration_ms"`
	FirstByteMS      int64  `json:"first_byte_ms"`
	BytesFlushed     int64  `json:"bytes_flushed"`
	LastFlushAgeMS   int64  `json:"last_flush_age_ms"`
	MaxFlushGapMS    int64  `json:"max_flush_gap_ms"`
	QueuedBytes      int    `json:"queued_bytes"`
	QueuedChunks     int    `json:"queued_chunks"`
	PeakQueuedBytes  int    `json:"peak_queued_bytes"`
	PeakQueuedChunks int    `json:"peak_queued_chunks"`
}

type delivery struct {
	mu                    sync.Mutex // HTTP writes never need the manager lock.
	started, last         time.Time
	join                  string
	waited                time.Duration
	firstMS, sent, gapMS  int64
	peakBytes, peakChunks int
}

// RecordFlush publishes the HTTP writer's counters after a successful flush.
func (s *Subscription) RecordFlush(last time.Time, firstMS, sent int64, gap time.Duration) {
	if d := s.delivery; d != nil {
		d.mu.Lock()
		d.last, d.firstMS, d.sent, d.gapMS = last, firstMS, sent, gap.Milliseconds()
		d.mu.Unlock()
	}
}

func (d *delivery) finishQueue(peakBytes, peakChunks int) {
	d.mu.Lock()
	d.peakBytes, d.peakChunks = peakBytes, peakChunks
	d.mu.Unlock()
}

// QueuePeaks returns the final queue high-water marks after Release.
func (s *Subscription) QueuePeaks() (int, int) {
	if d := s.delivery; d != nil {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.peakBytes, d.peakChunks
	}
	return 0, 0
}

// Called with m.mu held. offer accounts for reads only on the next packet.
// During a stall calculate bytes from the chunks still in the channel.
func (v *viewer) connection(pending int) Connection {
	var queued int
	for _, size := range v.sizes[len(v.sizes)-pending:] {
		queued += size
	}
	d := &v.delivery
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	out := Connection{ViewerID: v.id, Join: d.join, AdmissionWaitMS: d.waited.Milliseconds(),
		DurationMS: now.Sub(d.started).Milliseconds(), FirstByteMS: -1, LastFlushAgeMS: -1,
		BytesFlushed: d.sent, MaxFlushGapMS: d.gapMS,
		QueuedBytes: queued, QueuedChunks: pending, PeakQueuedBytes: v.peakBytes, PeakQueuedChunks: v.peakChunks}
	if !d.last.IsZero() {
		out.FirstByteMS = d.firstMS
		out.LastFlushAgeMS = now.Sub(d.last).Milliseconds()
	}
	return out
}

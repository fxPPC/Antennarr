package stream

import (
	"sync"
	"time"
)

// ViewerEvent describes a completed HTTP response or a refused tune. It never
// stores request metadata, account information, URLs, or raw errors.
type ViewerEvent struct {
	At               time.Time `json:"at"`
	Kind             string    `json:"kind"`
	Channel          string    `json:"channel_id"`
	ViewerID         uint64    `json:"viewer_id"`
	Route            string    `json:"route"`
	Join             string    `json:"join"`
	Reason           string    `json:"reason"`
	StreamReason     string    `json:"stream_reason,omitempty"`
	AdmissionWaitMS  int64     `json:"admission_wait_ms"`
	DurationMS       int64     `json:"duration_ms"`
	FirstByteMS      int64     `json:"first_byte_ms"`
	BytesFlushed     int64     `json:"bytes_flushed"`
	LastFlushAgeMS   int64     `json:"last_flush_age_ms"`
	MaxFlushGapMS    int64     `json:"max_flush_gap_ms"`
	PeakQueuedBytes  int       `json:"peak_queued_bytes"`
	PeakQueuedChunks int       `json:"peak_queued_chunks"`
}

type viewerHistory struct {
	mu          sync.Mutex
	events      [32]ViewerEvent
	next, count int
}

func viewerReason(reason string) string {
	switch reason {
	case "request_cancelled", "channel_closed", "startup_timeout", "viewer_buffer_full",
		"channel_stopped", "cancelled", "unexpected_end", "video_codec_change", "no_eligible_sources",
		"output_backpressure", "pipeline_error", "tuner_unavailable", "admission_paused",
		"write_deadline_failed", "write_deadline_timeout", "write_failed", "write_timeout",
		"flush_failed", "flush_timeout", "clear_deadline_failed", "clear_deadline_timeout":
		return reason
	}
	return "unknown"
}

func (h *viewerHistory) add(e ViewerEvent) {
	e.Channel = LogChannelID(e.Channel)
	if e.Route != "hdhr" && e.Route != "m3u" {
		e.Route = "unknown"
	}
	switch e.Join {
	case "", "fresh", "shared", "retune", "reconnect":
	default:
		e.Join = "unknown"
	}
	e.Reason = viewerReason(e.Reason)
	if e.StreamReason != "" {
		e.StreamReason = viewerReason(e.StreamReason)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	e.At = time.Now().UTC()
	h.events[h.next] = e
	h.next = (h.next + 1) % len(h.events)
	h.count = min(h.count+1, len(h.events))
}

// RecentViewers copies the last 32 events newest first. The monitor requests
// this separately so frequent Status calls never copy or lock the history.
func (m *Manager) RecentViewers() []ViewerEvent {
	h := &m.history
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]ViewerEvent, h.count)
	for i := range out {
		out[i] = h.events[(h.next+len(h.events)-1-i)%len(h.events)]
	}
	return out
}

func (m *Manager) RecordRejection(channel, route, reason string, elapsed time.Duration) {
	m.history.add(ViewerEvent{Kind: "rejected", Channel: channel, Route: route, Reason: reason,
		AdmissionWaitMS: elapsed.Milliseconds(), FirstByteMS: -1, LastFlushAgeMS: -1})
}

// RecordEnd runs after Release so a blocked HTTP writer can report its own
// final outcome even if cancellation freed the viewer slot much earlier.
func (s *Subscription) RecordEnd(e ViewerEvent) {
	if s.history == nil {
		return
	}
	e.Kind, e.ViewerID, e.Join = "ended", s.ID, s.Join
	e.AdmissionWaitMS = s.AdmissionWait.Milliseconds()
	s.history.add(e)
}

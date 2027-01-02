package engine

import (
	"sync"
	"time"

	"antennarr/internal/media"
)

// HandoffTiming describes the most recent switch observed at the shared output.
// Ages are taken at the primary-loss decision. An unavailable age is -1.
type HandoffTiming struct {
	Trigger             string `json:"trigger"`
	SourceChecks        int    `json:"source_checks"`
	LastPacketAgeMS     int64  `json:"last_packet_age_ms"`
	LastVideoAgeMS      int64  `json:"last_video_age_ms"`
	LastAudioAgeMS      int64  `json:"last_audio_age_ms"`
	LastOutputAgeMS     int64  `json:"last_output_age_ms"`
	DecisionToPromoteMS int64  `json:"decision_to_promote_ms"`
	PromoteToSubmitMS   int64  `json:"promote_to_submit_ms"`
	SubmitToNextWriteMS int64  `json:"submit_to_next_write_ms"`
	OutputGapMS         int64  `json:"output_gap_ms"`
}

type handoffTrace struct {
	mu                  sync.Mutex
	mux                 uint64
	lastOutput          time.Time
	decision, promotion time.Time
	submit, write       time.Time
	accepted            bool
	current             HandoffTiming
	count               int64
	latest              *HandoffTiming
}

func elapsedMS(first, last time.Time) int64 {
	if first.IsZero() {
		return -1
	}
	return max(0, last.Sub(first).Milliseconds())
}

func (h *handoffTrace) start(at time.Time, stats media.Stats, trigger string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.decision, h.promotion = at, time.Time{}
	h.submit, h.write, h.accepted = time.Time{}, time.Time{}, false
	h.current = HandoffTiming{Trigger: trigger, LastPacketAgeMS: elapsedMS(stats.LastPacket, at),
		LastVideoAgeMS: elapsedMS(stats.LastVideo, at), LastAudioAgeMS: elapsedMS(stats.LastAudio, at), LastOutputAgeMS: elapsedMS(h.lastOutput, at)}
}

func (h *handoffTrace) promote(at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.promotion = at
	h.submit, h.write, h.accepted = time.Time{}, time.Time{}, false
}

// Count recruitment passes, not individual streams or upstream connections.
// A standby that was ready when the old primary failed needs no search.
func (h *handoffTrace) sourceCheck() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.current.SourceChecks++
}

func (h *handoffTrace) newMux() uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.mux++
	h.submit, h.write, h.accepted = time.Time{}, time.Time{}, false
	return h.mux
}

// A synchronous output may deliver before Send returns. Keep that write
// provisional until Send confirms the replacement packet was accepted.
func (h *handoffTrace) submitting(at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.submit, h.write, h.accepted = at, time.Time{}, false
}

func (h *handoffTrace) submitted(ok bool) *HandoffTiming {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.accepted = ok
	if !ok {
		h.submit, h.write = time.Time{}, time.Time{}
	}
	return h.finish()
}

func (h *handoffTrace) output(mux uint64, at time.Time) (bool, *HandoffTiming) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if mux != h.mux {
		return false, nil
	}
	previous := h.lastOutput
	h.lastOutput = at
	if previous.IsZero() && !h.submit.IsZero() && !at.Before(h.submit) {
		// A primary can fail before it ever produces output. Its replacement
		// starts the channel; there is no inter-write gap to measure.
		h.submit = time.Time{}
	}
	if h.submit.IsZero() || at.Before(h.submit) || !h.write.IsZero() {
		return previous.IsZero(), nil
	}
	h.write = at
	h.current.OutputGapMS = elapsedMS(previous, at)
	return false, h.finish()
}

// Call with mu held. Published snapshots are immutable.
func (h *handoffTrace) finish() *HandoffTiming {
	if !h.accepted || h.write.IsZero() {
		return nil
	}
	h.current.DecisionToPromoteMS = elapsedMS(h.decision, h.promotion)
	h.current.PromoteToSubmitMS = elapsedMS(h.promotion, h.submit)
	h.current.SubmitToNextWriteMS = elapsedMS(h.submit, h.write)
	completed := h.current
	h.latest, h.count = &completed, h.count+1
	h.decision, h.promotion, h.submit, h.write, h.accepted = time.Time{}, time.Time{}, time.Time{}, time.Time{}, false
	return &completed
}

func (h *handoffTrace) snapshot() (*HandoffTiming, int64, time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.latest, h.count, h.lastOutput
}

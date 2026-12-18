package engine

import (
	"strings"
	"sync"
	"time"
)

// PlaybackTotals counts events across all shared channel pipelines since
// server startup. The meter never stores source details or identifiers.
type PlaybackTotals struct {
	Since             int64  `json:"since"`
	Starts            uint64 `json:"starts"`
	Failovers         uint64 `json:"failovers"`
	SourceFailures    uint64 `json:"source_failures"`
	PrimaryFailures   uint64 `json:"primary_failures"`
	StandbyFailures   uint64 `json:"standby_failures"`
	CandidateFailures uint64 `json:"candidate_failures"`
	SourceReleases    uint64 `json:"source_releases"`
	OutputRecoveries  uint64 `json:"output_recoveries"`
}

// Count before queueing history. The queue can drop events under pressure,
// and source pruning can remove details from the catalogue afterwards.
type PlaybackMeter struct {
	mu     sync.Mutex
	totals PlaybackTotals
}

func NewPlaybackMeter() *PlaybackMeter {
	return &PlaybackMeter{totals: PlaybackTotals{Since: time.Now().Unix()}}
}

func (m *PlaybackMeter) record(kind, reason string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch kind {
	case "playback_started":
		m.totals.Starts++
	case "failover":
		m.totals.Failovers++
	case "source_failure":
		m.totals.SourceFailures++
		role, _, _ := strings.Cut(reason, ": ")
		switch role {
		case "primary":
			m.totals.PrimaryFailures++
		case "standby":
			m.totals.StandbyFailures++
		case "startup candidate", "primary replacement candidate", "standby candidate":
			m.totals.CandidateFailures++
		}
	case "source_released":
		m.totals.SourceReleases++
	case "output_recovery":
		m.totals.OutputRecoveries++
	}
}

func (m *PlaybackMeter) Snapshot() PlaybackTotals {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.totals
}

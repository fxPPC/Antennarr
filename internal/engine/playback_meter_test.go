package engine

import (
	"encoding/json"
	"sync"
	"testing"
	"time"
)

func TestPlaybackMeterCountsEventsWithoutDetails(t *testing.T) {
	before := time.Now().Unix()
	meter := NewPlaybackMeter()
	start := meter.Snapshot()
	if start.Since < before || start.Since > time.Now().Unix() {
		t.Fatal("invalid start time", start)
	}
	const workers = 8
	var group sync.WaitGroup
	for range workers {
		group.Go(func() {
			for range 25 {
				meter.record("playback_started", "")
				meter.record("source_released", "standby candidate: released")
				meter.record("source_pool", "waiting")
				for _, role := range []string{"primary", "standby", "startup candidate", "standby candidate", "primary replacement candidate"} {
					meter.record("source_failure", role+": fixture.invalid/private")
				}
				meter.record("failover", "replacement source ready")
				meter.record("output_recovery", "retrying")
				s := meter.Snapshot()
				if s.SourceFailures != s.PrimaryFailures+s.StandbyFailures+s.CandidateFailures {
					t.Errorf("partial failure count: %+v", s)
					return
				}
			}
		})
	}
	group.Wait()
	const count = workers * 25
	want := PlaybackTotals{Since: start.Since, Starts: count, Failovers: count, SourceFailures: 5 * count, PrimaryFailures: count, StandbyFailures: count, CandidateFailures: 3 * count, SourceReleases: count, OutputRecoveries: count}
	if got := meter.Snapshot(); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	// No identifiers or free-form strings in the public counters.
	encoded, err := json.Marshal(meter.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var scalars map[string]uint64
	if err = json.Unmarshal(encoded, &scalars); err != nil || len(scalars) != 9 || scalars["source_failures"] != 5*count || scalars["starts"] != count {
		t.Fatal("unexpected playback totals", string(encoded), err)
	}
	if reset := NewPlaybackMeter().Snapshot(); reset != (PlaybackTotals{Since: reset.Since}) {
		t.Fatalf("new server inherited counts: %+v", reset)
	}
}

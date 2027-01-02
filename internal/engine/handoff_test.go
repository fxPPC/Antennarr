package engine

import (
	"testing"
	"time"

	"antennarr/internal/media"
)

func TestHandoffPhasesKeepTheLossAndReplacementSeparate(t *testing.T) {
	origin := time.Now()
	at := func(milliseconds int) time.Time { return origin.Add(time.Duration(milliseconds) * time.Millisecond) }
	var trace handoffTrace
	mux := trace.newMux()
	trace.output(mux, at(0))
	trace.start(at(1600), media.Stats{LastPacket: at(10), LastVideo: at(0), LastAudio: at(20)}, "replacement_selected")
	trace.promote(at(1700))
	trace.output(mux, at(1800)) // buffered old output while waiting for a picture
	trace.submitting(at(2500))
	if _, done := trace.output(mux, at(2513)); done != nil {
		t.Fatal("completed before synchronous Send confirmed the packet")
	}
	v := trace.submitted(true)
	if v == nil || v.Trigger != "replacement_selected" || v.SourceChecks != 0 || v.LastPacketAgeMS != 1590 || v.LastVideoAgeMS != 1600 || v.LastAudioAgeMS != 1580 || v.LastOutputAgeMS != 1600 || v.DecisionToPromoteMS != 100 || v.PromoteToSubmitMS != 800 || v.SubmitToNextWriteMS != 13 || v.OutputGapMS != 713 {
		t.Fatalf("misattributed phase: %+v", v)
	}
	if _, done := trace.output(mux, at(2520)); done != nil {
		t.Fatal("duplicate switch measurement")
	}
	if current, count, last := trace.snapshot(); current != v || count != 1 || !last.Equal(at(2520)) {
		t.Fatalf("unexpected status: %+v, %d", current, count)
	}
}

func TestHandoffDiscardedSendAndRetiredMuxCannotCompleteNextSwitch(t *testing.T) {
	origin := time.Now()
	at := func(milliseconds int) time.Time { return origin.Add(time.Duration(milliseconds) * time.Millisecond) }
	var trace handoffTrace
	old := trace.newMux()
	trace.output(old, at(0))
	trace.start(at(4), media.Stats{}, "primary_unavailable")
	trace.sourceCheck()
	trace.promote(at(8))
	trace.submitting(at(10))
	trace.output(old, at(11))
	if trace.submitted(false) != nil {
		t.Fatal("recorded backpressured input")
	}
	trace.submitting(at(12))
	trace.submitted(true)
	trace.start(at(20), media.Stats{}, "replacement_selected") // second source failed before any output arrived
	trace.promote(at(25))
	newMux := trace.newMux()
	trace.submitting(at(30))
	trace.submitted(true)
	if _, v := trace.output(old, at(32)); v != nil {
		t.Fatal("retired mux ended a new source's handoff")
	}
	_, v := trace.output(newMux, at(42))
	if v == nil || v.Trigger != "replacement_selected" || v.SourceChecks != 0 || v.LastAudioAgeMS != -1 || v.LastOutputAgeMS != 9 || v.DecisionToPromoteMS != 5 || v.PromoteToSubmitMS != 5 || v.SubmitToNextWriteMS != 12 || v.OutputGapMS != 31 {
		t.Fatalf("unexpected replacement epoch: %+v", v)
	}
	if _, count, last := trace.snapshot(); count != 1 || !last.Equal(at(42)) {
		t.Fatalf("counted %d handoffs", count)
	}
}

func TestHandoffBeforeFirstOutputHasNoGap(t *testing.T) {
	var trace handoffTrace
	mux := trace.newMux()
	now := time.Now()
	if _, _, last := trace.snapshot(); elapsedMS(last, now) != -1 {
		t.Fatal("reported output age before the first write")
	}
	trace.start(now, media.Stats{}, "primary_unavailable")
	trace.promote(now)
	trace.submitting(now)
	trace.submitted(true)
	if first, v := trace.output(mux, now); !first || v != nil {
		t.Fatal("initial output was counted as a switch")
	}
	if _, v := trace.output(mux, now.Add(time.Millisecond)); v != nil {
		t.Fatal("ordinary packet completed a switch without a preceding primary write")
	}
}

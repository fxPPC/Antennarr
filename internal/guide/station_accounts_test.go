package guide

import (
	"errors"
	"testing"

	"antennarr/internal/catalog"
)

func TestStationAccountEvidenceAndRotation(t *testing.T) {
	const now = 1000
	const station = "station.us"
	rows := []catalog.GuideRoster{
		{Account: 1, StreamID: 11, Provider: "one.example", Station: station, Limit: 1},
		{Account: 2, StreamID: 22, Provider: "two.example", Station: station, Limit: 1},
		{Account: 3, StreamID: 33, Provider: "three.example", Station: station, Limit: 1},
		{Account: 4, StreamID: 44, Provider: "four.example", Station: station, Limit: 1},
	}
	airing := &Programme{Start: now - 10, Stop: now + 20, Title: "A programme"}
	c := &channelInput{ch: catalog.Channel{ID: "c", ProfileID: "p"}, short: rows}
	c.old.Candidates = []Candidate{
		{Source: "one.example", Station: "other station", Now: airing},
		{Source: "another.example", Station: station, Now: airing},
		{Source: "two.example", Station: station, Now: &Programme{Start: 1, Stop: 900, Title: "Expired"}},
		{Source: "three.example", Station: "STATION.US", Now: airing},
	}
	run := &refreshRun{now: now, in: inputs{channels: map[string]*channelInput{"c": c}},
		origins: map[string]string{"four.example": "upstream.example"},
		choices: map[string]map[string]Candidate{"c": {"latest": {Source: "upstream.example", Station: station, Now: airing}}}}
	s := new(Service)
	pick := func() *job {
		t.Helper()
		run.in.jobs = nil
		run.index = 0
		s.addShortJobs(run)
		if len(run.in.jobs) != 1 {
			t.Fatalf("jobs: %d", len(run.in.jobs))
		}
		return run.in.jobs[0]
	}
	for _, want := range []int64{33, 44, 11, 22, 33} {
		j := pick()
		if j.short.StreamID != want {
			t.Fatalf("chose %d; want %d", j.short.StreamID, want)
		}
		run.recordAttempt(j, errors.New("empty station schedule"))
		run.now += 901
		airing.Stop = run.now + 20
	}
	// A temporarily occupied account does not consume its turn.
	before := len(c.old.TriedStreams)
	run.recordAttempt(pick(), errGuideBusy)
	if len(c.old.TriedStreams) != before {
		t.Fatal("busy lookup consumed a turn")
	}
}

func TestStationAccountKeepsPendingPairAndDropsFormerRoster(t *testing.T) {
	c := &channelInput{short: []catalog.GuideRoster{
		{StreamID: 19, Provider: "host.example", Station: "station1"},
		{StreamID: 27, Provider: "alternate.example", Station: "station2"},
	}, old: snapshot{ExtendedPending: true, LastStream: 27, TriedStreams: []int64{99, 27}}}
	run := &refreshRun{now: 100}
	c.old.Candidates = []Candidate{{Source: "host.example", Station: "station1", Now: &Programme{Start: 90, Stop: 150}}}
	ordered := run.stationAccounts(c)
	if ordered[0].StreamID != 27 || len(c.old.TriedStreams) != 1 || c.old.TriedStreams[0] != 27 {
		t.Fatalf("pending or retired choice: %v, %v", ordered, c.old.TriedStreams)
	}
}

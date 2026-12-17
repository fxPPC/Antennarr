package guide

import (
	"math/rand"
	"testing"
)

func TestCorroboratedProgrammeTimesSurviveSkewAndTurnover(t *testing.T) {
	show := func(title string, start, stop int64) Programme {
		return Programme{Title: title, Start: start, Stop: stop}
	}
	guide := func(origin string, rows ...Programme) Candidate { return Candidate{Source: origin, programmes: rows} }
	a := show("News", 1000, 2800)
	b := show("Film", 2800, 6400)
	skew := show("News", 980, 2830)
	for _, tc := range []struct {
		name    string
		sources []Candidate
	}{
		{"minority timing", []Candidate{guide("A", skew), guide("B", a, b), guide("C", a, b)}},
		{"credible slots share a boundary", []Candidate{guide("A", skew), guide("B", a, b), guide("C", b)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for seed := int64(0); seed < 32; seed++ {
				rand.New(rand.NewSource(seed)).Shuffle(len(tc.sources), func(i, j int) { tc.sources[i], tc.sources[j] = tc.sources[j], tc.sources[i] })
				got, conflict := resolve(tc.sources, nil, "", 999)
				if conflict || len(got) != 2 || got[0].Start != a.Start || got[0].Stop != a.Stop || got[1].Start != b.Start || got[1].Stop != b.Stop {
					t.Fatalf("seed %d: received %+v, conflict %v", seed, got, conflict)
				}
			}
		})
	}
}

func TestAdjacentConfirmedProgrammesCanDisagreeOnTheirSeam(t *testing.T) {
	first := Programme{Title: "News", Start: 1000, Stop: 2830}
	last := Programme{Title: "Drama", Start: 2800, Stop: 6400}
	source := func(origin string, p Programme) Candidate {
		return Candidate{Source: origin, programmes: []Programme{p}}
	}
	for _, d := range []int64{1, 30, 90, 91} {
		first.Stop = last.Start + d
		cs := []Candidate{source("A", first), source("B", first), source("C", last), source("D", last)}
		for seed := int64(0); seed < 16; seed++ {
			rand.New(rand.NewSource(seed)).Shuffle(len(cs), func(i, j int) { cs[i], cs[j] = cs[j], cs[i] })
			got, _ := resolve(cs, nil, "", 999)
			if d > broadcastTolerance {
				if len(got) > 1 {
					t.Fatalf("artificially reconciled a %ds disagreement: %+v", d, got)
				}
			} else if len(got) != 2 || got[0].Title != first.Title || got[1].Title != last.Title || got[0].Stop != got[1].Start || got[0].Start != first.Start || got[1].Stop != last.Stop {
				t.Fatalf("lost a corroborated programme for %ds disagreement: %+v", d, got)
			}
		}
	}
}

func TestPartialRefreshKeepsCoverageAcrossTimingChanges(t *testing.T) {
	// Two sources extend the first show into a four-hour broadcast, but
	// their version of the following programme is missing.
	c := &channelInput{}
	c.old.Schedule = []Programme{
		{Title: "Ended", Start: 0, Stop: 100},
		{Title: "Bulletin", Start: 100, Stop: 1900},
		{Title: "Match", Start: 1900, Stop: 16300, State: "confirmed", Origins: 41},
		{Title: "Next", Start: 16300, Stop: 19900},
	}
	rows := []Programme{
		{Title: "Bulletin", Start: 100, Stop: 5500},
		{Title: "Updated", Start: 16300, Stop: 19900},
		{Title: "New", Start: 19900, Stop: 23500},
	}
	sources := []Candidate{{ID: "1", Source: "A", programmes: rows}, {ID: "2", Source: "B", programmes: rows}}
	for _, run := range []*refreshRun{{bulkNeed: unknownBulkBytes}, {in: inputs{jobs: []*job{{}}}}} {
		got, conflict := run.resolveSchedule(t.Context(), sources, c, 100)
		if !conflict || len(got) != 4 || got[0].Stop != 1900 || got[1].Title != "Match" || got[1].State != "cached" || got[1].Origins != 0 ||
			got[2].Title != "Updated" || got[3].Title != "New" || continuousDepth(got, 100) != 23400 {
			t.Fatal("partial timing correction broke coverage or lost an unrelated update", got)
		}
	}
	complete := &refreshRun{}
	if got, _ := complete.resolveSchedule(t.Context(), sources, c, 100); got[0].Stop != 5500 {
		t.Fatal("a complete pass should allow a correction", got)
	}
	c.pin = "1"
	partial := &refreshRun{bulkNeed: unknownBulkBytes}
	if got, _ := partial.resolveSchedule(t.Context(), sources, c, 100); got[0].Stop != 5500 || got[0].State != "pinned" {
		t.Fatal("pin was overridden", got)
	}
}

func TestPartialRefreshAcceptsCompleteReplacement(t *testing.T) {
	old := []Programme{{Start: 100, Stop: 1800}, {Start: 1800, Stop: 3600}}
	next := []Programme{{Start: 120, Stop: 2400}, {Start: 2400, Stop: 4100}}
	if _, kept := retainCoverage(old, next, 150); kept {
		t.Fatal("past gap blocked a complete correction")
	}
	next[1].Start++
	if got, kept := retainCoverage(old, next, 150); !kept || len(got) != 2 || got[0].Stop != got[1].Start {
		t.Fatal("gap within a group was missed", got)
	}
}

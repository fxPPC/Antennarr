package guide

import (
	"encoding/json"
	"testing"
)

func TestAiringFlagsDoNotSplitProviderVotes(t *testing.T) {
	for _, tc := range []struct{ title, marked string }{
		{"Road Wars", "Road Wars  ᴺᵉʷ"},
		{"WWE NXT", "WWE NXT  ᴸᶦᵛᵉ"},
		{"Saturday Night Live", "Saturday Night Live\u00a0ᴺᵉʷ ᴸᶦᵛᵉ "},
	} {
		t.Run(tc.title, func(t *testing.T) {
			row := Programme{Start: 100, Stop: 200, Title: tc.title, Description: "Episode description", Subtitle: "Episode title"}
			a, b := station{programmes: []Programme{row}}, station{programmes: []Programme{row}}
			b.programmes[0].Title = tc.marked
			for _, st := range []*station{&a, &b} {
				if err := normaliseStation(st, 100); err != nil {
					t.Fatal(err)
				}
			}
			out, conflict := resolve([]Candidate{{Source: "a", programmes: a.programmes}, {Source: "b", programmes: b.programmes}}, nil, "", 100)
			row.State, row.Origins = "confirmed", 2
			if conflict || len(out) != 1 || out[0] != row {
				t.Fatalf("got %+v, conflict=%v; want %+v", out, conflict, row)
			}
		})
	}
}

func TestAiringFlagCannotDisguiseBillingNotice(t *testing.T) {
	row := Programme{Start: 100, Stop: 200, Title: "Your subscription expired. Please renew!  ᴺᵉʷ"}
	st := station{programmes: []Programme{row}}
	if err := normaliseStation(&st, 100); err != nil || !st.skippedNotice || len(st.programmes) != 0 {
		t.Fatalf("fresh station: %+v, err=%v", st, err)
	}
	if c := currentCandidate(Candidate{Now: &row}, 100); c.Now != nil {
		t.Fatal("cached billing notice reached the guide")
	}
}

func TestCachedAiringFlags(t *testing.T) {
	now := Programme{Start: 100, Stop: 200, Title: "WWE NXT  ᴸᶦᵛᵉ", State: "pinned", Origins: 1}
	next := Programme{Start: 200, Stop: 300, Title: "Road Wars  ᴺᵉʷ", Episode: "2.5.", EpisodeSystem: "xmltv_ns"}
	c := Candidate{ID: "station", Now: &now, Next: &next}
	raw, err := json.Marshal(snapshot{Schedule: []Programme{now, next}, Candidates: []Candidate{c}})
	if err != nil {
		t.Fatal(err)
	}
	var saved snapshot
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	wantNow, wantNext := now, next
	wantNow.Title, wantNext.Title = "WWE NXT", "Road Wars"
	if len(saved.Schedule) != 2 || saved.Schedule[0] != wantNow || saved.Schedule[1] != wantNext {
		t.Errorf("cached schedule: %+v", saved.Schedule)
	}
	for _, sample := range []Candidate{saved.Candidates[0], currentCandidate(c, 100)} {
		if sample.Now == nil || *sample.Now != wantNow || sample.Next == nil || *sample.Next != wantNext {
			t.Errorf("cached station: now=%+v next=%+v", sample.Now, sample.Next)
		}
	}
}

func TestAiringFlagsPreserveProgrammeNames(t *testing.T) {
	for _, title := range []string{"Saturday Night Live", "Brand New", "Live", "ᴸᶦᵛᵉ", "Oneᴺᵉʷ", "The ᴺᵉʷ Generation", "News (Live)", "News [New]"} {
		row := Programme{Start: 100, Stop: 200, Title: title}
		st := station{programmes: []Programme{row}}
		if err := normaliseStation(&st, 100); err != nil || len(st.programmes) != 1 || st.programmes[0] != row {
			t.Errorf("title %q: %+v, err=%v", title, st.programmes, err)
		}
	}
}

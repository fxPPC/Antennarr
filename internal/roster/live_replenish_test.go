package roster

import (
	"antennarr/internal/activity"
	"antennarr/internal/catalog"
	"antennarr/internal/config"
	"antennarr/internal/ingest"
	"antennarr/internal/media"
	"antennarr/internal/moderation"
	"context"
	"net/http"
	"testing"
	"time"
)

func TestLiveReplenishmentOnlyAuditionsPlayingVacancies(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "enabled"}[enabled], func(t *testing.T) {
			s, ch, cs, p, tr := fixture(t)
			s.Store.Record(cs[0].StreamID, catalog.Result{Success: true})
			idle, err := s.Store.SaveChannel(catalog.Channel{Number: "2", Name: "CNN", Region: "US", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			e, _ := ingest.FromURL("https://idle.example/2.ts", "CNN", "")
			s.Store.Import([]ingest.Entry{e}, "fixture")
			// The same source may map to two outputs; active recruitment must not
			// silently fill the idle output as a side effect of a successful probe.
			s.Store.Map(idle, cs[1].StreamID, true)
			s.Store.Map(idle, cs[2].StreamID, true)
			s.Store.Map(idle, cs[3].StreamID, true)
			s.Live = func() bool { return true }
			s.ActiveChannels = func() map[string]bool { return map[string]bool{ch: true} }
			s.Settings = func() config.Settings {
				v := config.Settings{}
				v.Defaults()
				v.ReplenishWhilePlaying = enabled
				return v
			}
			release, ok := s.Budget.Reserve(cs[0].AccountID, cs[0].Provider, 1, true)
			if !ok {
				t.Fatal("live reservation failed")
			}
			defer release()
			s.step(context.Background())
			rows, _ := s.Store.RosterMembers(ch)
			other, _ := s.Store.RosterMembers(idle)
			expected := int32(0)
			count := 1
			if enabled {
				expected = 1
				count = 2
			}
			if p.calls.Load() != expected || len(rows) != count || len(other) != 0 || tr.calls.Load() != 0 {
				t.Fatal("live scope violated", p.calls.Load(), len(rows), len(other), tr.calls.Load())
			}
			s.Store.DB.Exec("UPDATE provider_rates SET next_probe=0,next_api=0")
			s.step(context.Background())
			if p.calls.Load() != expected {
				t.Fatal("full playing roster received a routine check")
			}
		})
	}
}

func TestTemporarilyFullRostersDoNotBlockQueuedPlaybackReserves(t *testing.T) {
	s, ch, cs, _, _ := fixture(t)
	for _, c := range cs[:2] {
		s.Store.Record(c.StreamID, catalog.Result{Success: true})
		s.Store.AccountMetadata(c.AccountID, 1, 0, 1)
	}
	members, _ := s.Store.RosterMembers(ch)
	if len(members) != 2 {
		t.Fatal(members)
	}
	playable, err := s.Candidates(ch, false)
	if err != nil || len(playable) != 2 {
		t.Fatal("queue fallback blocked by full roster", playable, err)
	}
	for _, v := range playable {
		if v.StreamID == cs[0].StreamID || v.StreamID == cs[1].StreamID {
			t.Fatal("selected full account")
		}
	}
	members, _ = s.Store.RosterMembers(ch)
	if len(members) != 2 {
		t.Fatal("selection removed verified memberships")
	}
}

func TestReadyLivePairStopsEmergencyMetadataWork(t *testing.T) {
	s, ch, cs, p, tr := fixture(t)
	for _, c := range cs[:2] {
		s.Store.Record(c.StreamID, catalog.Result{Success: true})
		s.Store.AccountMetadata(c.AccountID, 1, 0, 1)
	}
	s.RequestDiscovery(ch)
	s.Live = func() bool { return true }
	s.ActiveChannels = func() map[string]bool { return map[string]bool{ch: true} }
	s.LivePairReady = func(string) bool { return true }
	s.step(context.Background())
	if tr.calls.Load() != 0 || p.calls.Load() != 0 {
		t.Fatal("routine work continued after backup recovery", tr.calls.Load(), p.calls.Load())
	}
}

func TestLiveRecruitmentWaitsBeforeStartingProbe(t *testing.T) {
	s, ch, cs, probe, _ := fixture(t)
	s.Activity = activity.New()
	s.Live = func() bool { return true }
	s.ActiveChannels = func() map[string]bool { return map[string]bool{ch: true} }
	s.Settings = func() config.Settings {
		v := config.Settings{}
		v.Defaults()
		v.ReplenishWhilePlaying = true
		return v
	}
	if err := s.Store.Record(cs[0].StreamID, catalog.Result{Success: true}); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Minute).UnixMilli()
	if _, err := s.Store.DB.Exec("INSERT INTO provider_rates(provider,next_probe) VALUES('*',?)", until); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		s.step(context.Background())
	}
	state := s.CheckerState()
	if probe.calls.Load() != 0 || state.State != "probe_cooldown" || state.Next != (until+999)/1000 || len(s.Activity.Snapshot().Recent) != 0 {
		t.Fatalf("repeated live probes during wait: state %+v, recent %+v", state, s.Activity.Snapshot().Recent)
	}
	if _, err := s.Store.DB.Exec("UPDATE provider_rates SET next_probe=0 WHERE provider='*'"); err != nil {
		t.Fatal(err)
	}
	s.step(context.Background())
	if probe.calls.Load() != 1 {
		t.Fatal("eligible reserve check failed to resume")
	}
}

type redirectedProbe struct{ http.RoundTripper }

func (p redirectedProbe) Probe(ctx context.Context, _ string, _ string, _ time.Duration) media.ProbeResult {
	r, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://busy-cdn.example/stream", nil)
	resp, _ := p.RoundTrip(r)
	if resp != nil {
		resp.Body.Close()
	}
	return media.ProbeResult{}
}

func TestRedirectedProbeDeferralIsSavedWithoutStrikingStream(t *testing.T) {
	s, ch, streams, _, upstream := fixture(t)
	s.Activity = activity.New()
	s.Gateway = redirectedProbe{&moderation.Transport{Base: upstream, Store: s.Store, ObserveOnly: true}}
	until := time.Now().Add(time.Hour).UnixMilli()
	if err := s.Store.ProviderTrouble("busy-cdn.example", time.Now().UnixMilli(), until, false); err != nil {
		t.Fatal(err)
	}
	c := streams[0]
	s.probe(context.Background(), c, s.settings())
	got := s.Activity.Snapshot().Recent
	if len(got) != 1 || got[0].Outcome != "deferred" || got[0].FailureKind != "provider_cooldown" || got[0].RetryAtMS != until || upstream.calls.Load() != 0 {
		t.Fatalf("redirect wait: %+v", got)
	}
	var strikes int
	if err := s.Store.DB.QueryRow("SELECT failures FROM streams WHERE id=?", c.StreamID).Scan(&strikes); err != nil || strikes != 0 {
		t.Fatal(strikes, err)
	}
	if _, err := s.Store.DB.Exec("UPDATE provider_rates SET next_probe=0"); err != nil {
		t.Fatal(err)
	}
	pool, err := s.Store.QueueCandidates(ch, 10)
	if err != nil || len(pool) != len(streams)-1 {
		t.Fatal(pool, err)
	}
	for _, row := range pool {
		if row.StreamID == c.StreamID {
			t.Fatal("deferred stream selected again")
		}
	}
}

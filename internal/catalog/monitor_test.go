package catalog

import (
	"antennarr/internal/ingest"
	"context"
	"testing"
	"time"
)

func TestMonitorStagesCoverageAndPersistence(t *testing.T) {
	root := t.TempDir()
	s, e := Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ch, e := s.SaveChannel(Channel{Number: "1", Name: "CNN", Region: "US", Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	for _, host := range []string{"one", "two", "three"} {
		v, _ := ingest.FromURL("https://"+host+".example/live/u/p/1.ts", "CNN", "")
		s.Import([]ingest.Entry{v}, "fixture")
	}
	s.EnableRosters(RosterPolicy{2, "stability", 5})
	now := time.Now().Unix()
	rows, _ := s.Candidates(ch, false)
	s.AccountMetadata(rows[0].AccountID, 2, 0, 0)
	s.CatalogueChecked(rows[0].AccountID, now)
	s.Record(rows[0].StreamID, Result{Success: true})
	s.DB.Exec("UPDATE accounts SET last_check=?,catalogue_checked=0 WHERE id=?", now, rows[1].AccountID)
	got, e := s.MonitorSummary(context.Background(), now)
	if e != nil {
		t.Fatal(e)
	}
	if got.Coverage.Single != 1 || got.Queue.InRosters != 1 || got.Queue.Discovery != 1 || got.Queue.Access != 1 || got.Progress.Successful != 1 {
		t.Fatalf("%+v", got)
	}
	if !got.EligibleMedia {
		t.Fatal("vacant channel candidates not recognised")
	}
	if got.Progress.LastSuccess == 0 || got.Progress.LastDiscovery == 0 {
		t.Fatal("saved progress missing")
	}
	// A read snapshot must not wait for a writer in WAL mode.
	tx, e := s.DB.Begin()
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, e = s.MonitorSummary(ctx, now); e != nil {
		t.Fatal("status blocked behind writer", e)
	}
}
func TestProfileMembershipFollowsExistingChannelEdits(t *testing.T) {
	s, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	id, e := s.SaveChannel(Channel{Number: "101", Name: "CNN", Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.SaveChannel(Channel{ID: id, Number: "078", Name: "CNN US", Enabled: true})
	if e != nil {
		t.Fatal(e)
	}
	var n, name string
	if e = s.DB.QueryRow("SELECT number,name FROM channels WHERE profile_id='primary' AND id=?", id).Scan(&n, &name); e != nil || n != "078" || name != "CNN US" {
		t.Fatal(n, name, e)
	}
	var fk int
	s.DB.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&fk)
	if fk != 0 {
		t.Fatal("broken foreign keys")
	}
}

func TestFullRostersDoNotAdvertiseQueuedAccountsAsRunnableWork(t *testing.T) {
	s, ch, cs := rosterFixture(t, 2)
	s.EnableRosters(RosterPolicy{2, "stability", 5})
	for _, v := range cs {
		s.Record(v.StreamID, Result{Success: true})
	}
	s.Import([]ingest.Entry{{Kind: "xtream", Endpoint: "https://queued.invalid", Username: "fixture", Password: "fixture"}}, "fixture")
	now := time.Now().Unix()
	s.EnsureRosterPass(now)
	for _, v := range cs {
		if err := s.ProviderTrouble(v.Provider, now*1000, (now+600)*1000, true); err != nil {
			t.Fatal(err)
		}
	}
	v, err := s.MonitorSummary(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if v.Coverage.Vacancies != 0 || v.EligibleDiscovery != 0 || v.EligibleMedia || v.Queue.Access != 1 {
		t.Fatal("false eligible-work alert", v)
	}
	at, err := s.NextRosterCheckAt(now)
	if err != nil || at < now+600 {
		t.Fatal("missing provider retry time", at, err)
	}
	_ = ch
}
func TestCoverageVacanciesArePerChannelNotNetSurplus(t *testing.T) {
	s, _, cs := rosterFixture(t, 3)
	s.EnableRosters(RosterPolicy{3, "stability", 5})
	for _, v := range cs {
		s.Record(v.StreamID, Result{Success: true})
	}
	other, err := s.SaveChannel(Channel{Name: "CNN", Number: "2", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	s.EnableRosters(RosterPolicy{2, "stability", 5})
	s.Map(other, cs[0].StreamID, true)
	s.Record(cs[0].StreamID, Result{Success: true})
	v, err := s.MonitorSummary(context.Background(), time.Now().Unix())
	if err != nil || v.Coverage.Vacancies != 1 || v.Coverage.Verified != 4 || v.Coverage.Target != 4 {
		t.Fatal("surplus hid an unfilled channel", v, err)
	}
}

func TestMonitorDistinguishesProviderCooldownAndAccountCapacity(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, src := range []string{"shared.example/live/one/p/1.ts", "shared.example/live/two/p/2.ts", "busy.example/live/three/p/3.ts", "paced.example/live/four/p/4.ts"} {
		v, err := ingest.FromURL("https://"+src, "Fixture", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.Import([]ingest.Entry{v}, "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Unix()
	for _, q := range []string{
		"UPDATE accounts SET last_check=?,last_failure_kind='full_connections' WHERE provider='busy.example'",
		"INSERT INTO provider_rates(provider,blocked_until) VALUES('shared.example',(?+60)*1000)",
		"INSERT INTO provider_rates(provider,next_api) VALUES('paced.example',(?+60)*1000)",
	} {
		if _, err = s.DB.Exec(q, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		at                                int64
		accounts, providers, busy, access int
		retry                             int64
	}{
		{now, 2, 1, 1, 1, (now + 60) * 1000}, {now + 60, 0, 0, 1, 3, 0}, {now + 3600, 0, 0, 0, 3, 0},
	} {
		m, err := s.MonitorSummary(context.Background(), tc.at)
		if err != nil {
			t.Fatal(err)
		}
		q := m.Queue
		if q.Resting != tc.accounts || q.RestingProviders != tc.providers || q.CapacityWait != tc.busy || q.Access != tc.access || q.NextProviderRetry != tc.retry {
			t.Fatalf("at %d: %+v", tc.at-now, q)
		}
	}
}

func TestMonitorVerificationAgesFollowEnabledRosterPlaces(t *testing.T) {
	s, ch, cs := rosterFixtureProviders(t, 5, 5)
	if err := s.EnableRosters(RosterPolicy{5, "stability", 5}); err != nil {
		t.Fatal(err)
	}
	const now = int64(2000000000)
	read := func() CoverageSnapshot {
		t.Helper()
		got, err := s.MonitorSummary(context.Background(), now)
		if err != nil {
			t.Fatal(err)
		}
		return got.Coverage
	}
	if c := read(); c.OldestAgeSeconds != nil || c.NewestAgeSeconds != nil || c.UnknownVerification != 0 || c.Overdue != 0 || c.OverdueAfterSeconds != 86400 {
		t.Fatalf("empty roster: %+v", c)
	}
	// The due column used to drive scheduling. Deliberately disagree with it.
	for i, stamp := range []int64{now - 86400, now - 86399, now, 0, now + 30} {
		stream := cs[i].StreamID
		if err := s.Record(stream, Result{Success: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.Exec("UPDATE roster SET verified=?,due=? WHERE stream_id=?", stamp, now+600, stream); err != nil {
			t.Fatal(err)
		}
	}
	other, err := s.SaveChannel(Channel{Name: "Second output", Number: "2", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	// The same stream can hold places verified at different times.
	if _, err = s.DB.Exec(`INSERT INTO roster(channel_id,stream_id,account_id,admitted,verified,due)
        SELECT ?,stream_id,account_id,admitted,?,0 FROM roster WHERE channel_id=? AND stream_id=?`, other, now-90000, ch, cs[0].StreamID); err != nil {
		t.Fatal(err)
	}
	if c := read(); c.Verified != 6 || c.Overdue != 2 || c.UnknownVerification != 2 ||
		c.OldestAgeSeconds == nil || *c.OldestAgeSeconds != 90000 || c.NewestAgeSeconds == nil || *c.NewestAgeSeconds != 0 {
		t.Fatalf("wrong verification ages: %+v", c)
	}
	if _, err := s.DB.Exec("UPDATE channels SET enabled=0 WHERE id=?", other); err != nil {
		t.Fatal(err)
	}
	if c := read(); c.Overdue != 1 || c.OldestAgeSeconds == nil || *c.OldestAgeSeconds != 86400 {
		t.Fatalf("included a disabled channel: %+v", c)
	}
	if _, err := s.DB.Exec("UPDATE roster SET verified=0"); err != nil {
		t.Fatal(err)
	}
	if c := read(); c.UnknownVerification != 5 || c.Overdue != 0 || c.OldestAgeSeconds != nil || c.NewestAgeSeconds != nil {
		t.Fatalf("unknown verification time counted as an age: %+v", c)
	}
	if _, err := s.DB.Exec("UPDATE output_profiles SET enabled=0"); err != nil {
		t.Fatal(err)
	}
	if c := read(); c.Total != 0 || c.Verified != 0 || c.UnknownVerification != 0 {
		t.Fatalf("included a disabled tuner: %+v", c)
	}
}

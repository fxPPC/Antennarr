package roster

import (
	"antennarr/internal/catalog"
	"antennarr/internal/ingest"
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// Two independent verified sources, two further saved candidates and a third
// roster place to fill. Four known catalogues are old enough for a refresh.
func waitingRoster(t *testing.T) (*Service, *discoveryTransport, string) {
	t.Helper()
	s, ch, cs, _, _ := fixture(t)
	if err := s.Store.SaveChannelPolicy(ch, catalog.RosterPolicy{Target: 3}); err != nil {
		t.Fatal(err)
	}
	for _, c := range cs[:2] {
		if err := s.Store.Record(c.StreamID, catalog.Result{Success: true}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 4; i++ {
		e, err := ingest.FromURL(fmt.Sprintf("https://list%d.example/live/user/pass/1.ts", i), "MTV", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.Store.Import([]ingest.Entry{e}, "fixture"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Store.DB.Exec("UPDATE accounts SET catalogue_checked=1,last_check=1,state='healthy' WHERE kind='xtream'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.DB.Exec("INSERT INTO provider_rates(provider,next_probe) VALUES('*',?)", time.Now().Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	tr := &discoveryTransport{mode: "success"}
	s.Client = &http.Client{Transport: tr}
	return s, tr, ch
}

func TestIdleProbeWaitDoesNotStartSpeculativeRefreshes(t *testing.T) {
	s, tr, ch := waitingRoster(t)
	for range 4 {
		s.step(context.Background())
	}
	t.Logf("During probe wait: %d logins and %d catalogue requests", tr.auth, tr.lists)
	if tr.auth != 0 || tr.lists != 0 {
		t.Fatal("old catalogues refreshed during a probe wait")
	}
	if _, err := s.Store.DB.Exec("UPDATE provider_rates SET next_probe=0"); err != nil {
		t.Fatal(err)
	}
	s.step(context.Background())
	rows, err := s.Store.RosterMembers(ch)
	if err != nil || len(rows) != 3 {
		t.Fatalf("saved alternatives did not fill the roster: %d, %v", len(rows), err)
	}
}

func TestDiscoveryStillRunsDuringProbeWait(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		lists       int
	}{
		{"unexamined", "UPDATE accounts SET catalogue_checked=0,last_check=0,state='unverified' WHERE kind='xtream'", 1},
		{"invalidated", "UPDATE accounts SET catalogue_checked=0 WHERE kind='xtream'", 1},
		{"failed", "UPDATE accounts SET failures=1,state='suspect' WHERE kind='xtream'", 1},
		{"due capacity retry", "UPDATE accounts SET catalogue_checked=unixepoch(),last_failure_kind='full_connections',last_check=unixepoch()-3601,external_connections=connection_limit WHERE kind='xtream'", 0},
		{"single provider", "UPDATE accounts SET rate_key='shared.example' WHERE kind!='xtream'", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, tr, _ := waitingRoster(t)
			if _, err := s.Store.DB.Exec(tc.query); err != nil {
				t.Fatal(err)
			}
			s.step(context.Background())
			if tr.auth != 1 || tr.lists != tc.lists {
				t.Fatalf("logins=%d lists=%d", tr.auth, tr.lists)
			}
		})
	}
}

func TestPersistentVacancyAllowsRoutineDiscovery(t *testing.T) {
	s, tr, ch := waitingRoster(t)
	summary, err := s.Store.RosterState()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for _, tc := range []struct {
		elapsed time.Duration
		mode    discoveryMode
	}{
		{0, pendingDiscovery}, {59 * time.Second, pendingDiscovery}, {time.Minute, routineDiscovery},
		{61 * time.Second, pendingDiscovery}, {2 * time.Minute, routineDiscovery},
	} {
		if got := s.cooldownDiscovery(summary.Channels, start.Add(tc.elapsed)); got != tc.mode {
			t.Fatalf("mode at %v = %d, want %d", tc.elapsed, got, tc.mode)
		}
	}
	// Remove all local alternatives. At the first open probe slot, ordinary
	// discovery should run even though the periodic fallback is not due.
	if _, err = s.Store.DB.Exec("UPDATE mappings SET enabled=0 WHERE channel_id=? AND stream_id NOT IN (SELECT stream_id FROM roster)", ch); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Store.DB.Exec("UPDATE provider_rates SET next_probe=0"); err != nil {
		t.Fatal(err)
	}
	s.lastCleanup = time.Now().Unix()
	s.step(context.Background())
	if tr.auth != 1 || tr.lists != 1 {
		t.Fatalf("no fallback when local candidates exhausted: %+v", tr)
	}
}

func TestOverdueRefreshGetsATurnDespiteContinuousRecruitment(t *testing.T) {
	s, tr, ch := waitingRoster(t)
	s.step(context.Background())
	if s.refreshAfter.IsZero() {
		t.Fatal("no scheduled opportunity for a routine discovery")
	}
	s.refreshAfter = time.Now().Add(-time.Second)
	if _, err := s.Store.DB.Exec("UPDATE provider_rates SET next_probe=0"); err != nil {
		t.Fatal(err)
	}
	s.step(context.Background())
	if tr.auth != 1 || tr.lists != 1 {
		t.Fatalf("recruitment starved an overdue refresh: %+v", tr)
	}
	s.step(context.Background())
	rows, err := s.Store.RosterMembers(ch)
	if err != nil || len(rows) != 3 {
		t.Fatalf("ordinary recruitment did not resume: %d, %v", len(rows), err)
	}
}

func TestPendingDiscoveryHonoursCapacityAndProviderWaits(t *testing.T) {
	s, tr, _ := waitingRoster(t)
	for _, sql := range []string{
		"UPDATE accounts SET catalogue_checked=0,last_failure_kind='full_connections',next_check=unixepoch()+3600 WHERE kind='xtream'",
		"UPDATE accounts SET last_failure_kind='',next_check=0 WHERE kind='xtream'; INSERT INTO provider_rates(provider,blocked_until) SELECT rate_key, (unixepoch()+3600)*1000 FROM accounts WHERE kind='xtream'",
	} {
		if _, err := s.Store.DB.Exec(sql); err != nil {
			t.Fatal(err)
		}
		s.step(context.Background())
		if tr.auth != 0 || tr.lists != 0 {
			t.Fatal("pending work bypassed upstream pacing")
		}
	}
}

package catalog

import (
	"context"
	"sync"
	"testing"
	"time"

	"antennarr/internal/ingest"
)

func TestDashboardSourceReadsDoNotReserveTheWriterSlot(t *testing.T) {
	s, err := OpenWithDefaults(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, _ := capacityFixture(t, s)
	writer, err := s.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err = writer.Exec("UPDATE accounts SET capacity_strikes=2 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	page, err := s.FilteredInputPage(ctx, "", "", 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].CapacityStrikes != 0 {
		t.Fatalf("account list must read committed state during a write: %+v, %v", page, err)
	}
	detail, err := s.InputAccount(ctx, id, 0)
	if err != nil || detail.Account.CapacityStrikes != 0 {
		t.Fatalf("account detail must read committed state during a write: %+v, %v", detail, err)
	}
	one := 1
	impact, err := s.PolicyImpact(ctx, RemovalPolicyPatch{AccountCapacity: &one})
	if err != nil || impact.AccountCapacity != 0 {
		t.Fatalf("strike preview must read committed state during a write: %+v, %v", impact, err)
	}
}

func capacityFixture(t *testing.T, s *Store) (int64, ingest.Entry) {
	t.Helper()
	entry, err := ingest.FromURL("https://fixture.invalid/live/test/test/1.ts", "CNN", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Import([]ingest.Entry{entry}, "fixture"); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err = s.DB.QueryRow("SELECT id FROM accounts WHERE provider='fixture.invalid'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id, entry
}

func checkCapacity(t *testing.T, s *Store, id int64, count int, state string) {
	t.Helper()
	var got int
	var gotState string
	if err := s.DB.QueryRow("SELECT capacity_strikes,state FROM accounts WHERE id=?", id).Scan(&got, &gotState); err != nil || got != count || gotState != state {
		t.Fatalf("capacity/state = %d/%s, want %d/%s (err %v)", got, gotState, count, state, err)
	}
}

func TestProviderOccupancyPreservesLocalSchedulingCapacity(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	channel, err := s.SaveChannel(Channel{Number: "52", Name: "CNN", Region: "US", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := capacityFixture(t, s)
	now := time.Now()
	for index, tc := range []struct {
		name                              string
		limit, reported, owned, available int
		known                             bool
		outcome                           AccountAccess
		strikes                           int
	}{
		{"below local cap", 4, 2, 0, 2, true, AccessFree, 0},
		{"at local cap", 20, 19, 0, 1, true, AccessFree, 0},
		{"above cap with few external connections", 40, 5, 0, 20, true, AccessFree, 0},
		{"above cap with many external connections", 40, 25, 0, 15, true, AccessFree, 0},
		{"partial occupancy information leaves the budget intact", 1, 0, 0, 15, false, AccessUnknown, 0},
		{"local reservations are not external occupancy", 40, 26, 1, 15, true, AccessFree, 0},
		{"local reservation uses the last provider slot", 40, 40, 1, 1, true, AccessLocal, 0},
		{"all provider slots are used externally", 40, 40, 0, 0, true, AccessFull, 1},
		{"provider reports over capacity", 40, 42, 0, 0, true, AccessFull, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			when := now.Add(time.Duration(index) * time.Second)
			outcome, err := s.observeAccountAccessAt(id, tc.limit, 0, tc.reported, tc.owned, tc.known, when, when)
			if err != nil || outcome != tc.outcome {
				t.Fatalf("access outcome: %s, %v; want %s", outcome, err, tc.outcome)
			}
			var strikes int
			if err = s.DB.QueryRow("SELECT capacity_strikes FROM accounts WHERE id=?", id).Scan(&strikes); err != nil || strikes != tc.strikes {
				t.Fatalf("capacity strikes: %d, %v; want %d", strikes, err, tc.strikes)
			}
			candidates, err := s.Candidates(channel, false)
			if err != nil || len(candidates) != 1 || candidates[0].Limit != tc.available {
				t.Fatalf("playback candidates: %+v, %v; want one with limit %d", candidates, err, tc.available)
			}
			queued, err := s.QueueCandidates(channel, 1)
			if err != nil || tc.available == 0 && len(queued) != 0 || tc.available > 0 && (len(queued) != 1 || queued[0].Limit != tc.available) {
				t.Fatalf("roster candidates: %+v, %v; want limit %d", queued, err, tc.available)
			}
		})
	}
}

func TestCapacityStrikeTimingPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenWithDefaults(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	id, _ := capacityFixture(t, s)
	start := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	if err = s.accountFullAt(id, start); err != nil {
		t.Fatal(err)
	}
	if err = s.accountFullAt(id, start.Add(5*time.Hour+59*time.Minute)); err != nil {
		t.Fatal(err)
	}
	checkCapacity(t, s, id, 1, "suspect")
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenWithDefaults(dir)
	if err != nil {
		t.Fatal(err)
	}
	for n := 2; n <= 5; n++ {
		if err = s.accountFullAt(id, start.Add(time.Duration(n-1)*capacityStrikeInterval)); err != nil {
			t.Fatal(err)
		}
		expected := "suspect"
		if n == 5 {
			expected = "retired"
		}
		checkCapacity(t, s, id, n, expected)
	}
	var failures int
	if err = s.DB.QueryRow("SELECT failures FROM accounts WHERE id=?", id).Scan(&failures); err != nil || failures != 0 {
		t.Fatal(failures, err)
	}
}

func TestCapacityEvidenceAndIndependentFailureRules(t *testing.T) {
	s, err := OpenWithDefaults(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, _ := capacityFixture(t, s)
	start := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		minute, reported, owned, wantStrikes int
		known                                bool
		outcome                              AccountAccess
	}{
		{1, 1, 0, 1, true, AccessFull},
		{2, 1, 1, 1, true, AccessLocal},
		{3, 0, 0, 1, false, AccessDeferred},
		{4, 0, 0, 0, true, AccessFree},
		{3, 1, 0, 0, true, AccessDeferred}, // A slow check predates the confirmed free slot.
		{5, 2, 1, 1, true, AccessFull},     // Still full after excluding our reservation.
	} {
		when := start.Add(time.Duration(tc.minute) * time.Minute)
		outcome, err := s.observeAccountAccessAt(id, 1, 0, tc.reported, tc.owned, tc.known, when, when)
		if outcome != tc.outcome || err != nil {
			t.Fatalf("observation %+v: outcome %s, %v", tc, outcome, err)
		}
		var got int
		if err = s.DB.QueryRow("SELECT capacity_strikes FROM accounts WHERE id=?", id).Scan(&got); err != nil || got != tc.wantStrikes {
			t.Fatalf("want %d strikes, got %d (%v)", tc.wantStrikes, got, err)
		}
	}
	if err = s.DiscoveryFailedReason(id, true, "invalid_credentials", "access", 401); err != nil {
		t.Fatal(err)
	}
	var capacity, ordinary int
	if err = s.DB.QueryRow("SELECT capacity_strikes,failures FROM accounts WHERE id=?", id).Scan(&capacity, &ordinary); err != nil || capacity != 1 || ordinary != 1 {
		t.Fatal(capacity, ordinary, err)
	}
}

func TestConcurrentCapacityChecksAndReimportDuringProtectedRetirement(t *testing.T) {
	s, err := OpenWithDefaults(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, entry := capacityFixture(t, s)
	start := time.Now().Add(-6 * time.Hour)
	var pending sync.WaitGroup
	for i := 0; i < 8; i++ {
		pending.Go(func() {
			if err := s.accountFullAt(id, start); err != nil {
				t.Error(err)
			}
		})
	}
	pending.Wait()
	checkCapacity(t, s, id, 1, "suspect")
	_, counts, err := s.ImportWithCounts([]ingest.Entry{entry}, "new submission")
	if err != nil || counts.Existing != 1 {
		t.Fatal(counts, err)
	}
	checkCapacity(t, s, id, 1, "suspect")

	disabled := 0
	if err = s.PatchRemovalPolicy(RemovalPolicyPatch{AccountCapacity: &disabled}); err != nil {
		t.Fatal(err)
	}
	if err = s.accountFullAt(id, start.Add(6*time.Hour)); err != nil {
		t.Fatal(err)
	}
	checkCapacity(t, s, id, 2, "suspect")
	one := 1
	preview, err := s.PolicyImpact(t.Context(), RemovalPolicyPatch{AccountCapacity: &one})
	if err != nil || preview.AccountCapacity != 1 {
		t.Fatal(preview, err)
	}
	if err = s.PatchRemovalPolicy(RemovalPolicyPatch{AccountCapacity: &one}); err != nil {
		t.Fatal(err)
	}
	checkCapacity(t, s, id, 2, "suspect")
	if err = s.accountFullAt(id, start.Add(7*time.Hour)); err != nil {
		t.Fatal(err)
	}
	checkCapacity(t, s, id, 2, "suspect")
	if err = s.accountFullAt(id, start.Add(12*time.Hour)); err != nil {
		t.Fatal(err)
	}
	checkCapacity(t, s, id, 3, "retired")
	if removed, err := s.PruneCatalogue([]int64{id}); err != nil || removed.Accounts != 0 {
		t.Fatal(removed, err)
	}
	if _, err = s.ImportDiscoveredCatalogue([]ingest.Entry{entry}); err != nil {
		t.Fatal(err)
	}
	checkCapacity(t, s, id, 3, "retired")
	_, counts, err = s.ImportWithCounts([]ingest.Entry{entry}, "new submission")
	if err != nil || counts.Added != 1 {
		t.Fatal(counts, err)
	}
	checkCapacity(t, s, id, 0, "unverified")
	if removed, err := s.PruneCatalogue(nil); err != nil || removed.Accounts != 0 {
		t.Fatal(removed, err)
	}
	if err = s.accountFullAt(id, start.Add(18*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if removed, err := s.PruneCatalogue(nil); err != nil || removed.Accounts != 1 {
		t.Fatal(removed, err)
	}
	if nextID, _ := capacityFixture(t, s); nextID == id {
		t.Fatal("existing account ID reused", id)
	} else {
		checkCapacity(t, s, nextID, 0, "unverified")
	}
}

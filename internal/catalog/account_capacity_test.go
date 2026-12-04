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

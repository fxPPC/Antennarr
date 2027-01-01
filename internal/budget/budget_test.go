package budget

import (
	"sync"
	"testing"
	"time"
)

func TestLimitsPriorityAndRelease(t *testing.T) {
	b := New(10, 5)
	r, ok := b.Reserve(1, "p", 1, true)
	if !ok {
		t.Fatal("live denied")
	}
	if _, ok = b.Reserve(1, "p", 1, true); ok {
		t.Fatal("account cap ignored")
	}
	if _, ok = b.Reserve(2, "q", 1, false); ok {
		t.Fatal("background competed with live")
	}
	r()
	r()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if release, ok := b.Reserve(int64(i), "p", 1, true); ok {
				if b.Snapshot().Total > 5 {
					t.Error("provider cap ignored")
				}
				release()
			}
		}(i)
	}
	wg.Wait()
	if b.Snapshot().Total != 0 {
		t.Fatal("leaked budget")
	}
}

func TestGuidePlanningMatchesAdmissionWithoutTakingCapacity(t *testing.T) {
	b := New(3, 2)
	check := func(account int64, provider string, limit int, want bool) {
		t.Helper()
		before := b.Snapshot()
		if got := b.CanReserveGuide(account, provider, limit); got != want || b.Snapshot() != before {
			t.Fatalf("planning %d/%s = %t, want %t with unchanged capacity", account, provider, got, want)
		}
		release, ok := b.ReserveGuide(account, provider, limit)
		if ok {
			release()
		}
		if ok != want || b.Snapshot() != before {
			t.Fatalf("admission %d/%s = %t, want %t", account, provider, ok, want)
		}
	}
	hold := func(account int64, host string) func() {
		t.Helper()
		release, ok := b.ReserveGuide(account, host, 1)
		if !ok {
			t.Fatal("could not occupy fixture slot")
		}
		t.Cleanup(release)
		return release
	}
	check(1, "one", 0, false)
	hold(1, "one")
	check(1, "one", 1, false)
	check(-1, "one", 1, false)
	hold(2, "one")
	check(3, "one", 1, false)
	check(3, "two", 1, true)
	release := hold(-1, "external")
	check(3, "external", 1, false)
	check(3, "two", 1, false)
	release()
	check(3, "two", 1, true)
}

// Cleanup holds the budget lock before taking the database write lock.
// Artwork admission already has the write lock and must yield immediately.
func TestLogoYieldsToProtectedAccounts(t *testing.T) {
	b := New(3, 1)
	done := make(chan bool, 1)
	err := b.WithProtectedAccounts(func(_ []int64) error {
		go func() {
			release, ok := b.ReserveLogo("art.example")
			if ok {
				release()
			}
			done <- ok
		}()
		select {
		case ok := <-done:
			if ok {
				t.Error("acquired a slot during catalogue cleanup")
			}
		case <-time.After(time.Second):
			t.Error("logo admission waited for the cleanup lock")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	release, ok := b.ReserveLogo("art.example")
	if !ok {
		t.Fatal("no slot after cleanup")
	}
	release()
}

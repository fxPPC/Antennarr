package budget

import (
	"sync"
)

type Budget struct {
	mu                    sync.Mutex
	total, live           int
	global, providerLimit int
	accounts              map[int64]int
	providers             map[string]int
	exclusiveProviders    map[string]bool
}
type Snapshot struct {
	Total int `json:"upstream_connections"`
	Live  int `json:"live_connections"`
	Limit int `json:"global_limit"`
}

func New(global, provider int) *Budget {
	return &Budget{global: global, providerLimit: provider, accounts: map[int64]int{}, providers: map[string]int{}, exclusiveProviders: map[string]bool{}}
}
func (b *Budget) SetLimits(global, provider int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.global = global
	b.providerLimit = provider
}
func (b *Budget) Reserve(account int64, provider string, limit int, live bool) (func(), bool) {
	return b.reserve(account, provider, limit, live, false, false)
}

// Logo hosts may also serve subscriptions. Use an exclusive background
// slot because an image URL does not identify a trusted account.
func (b *Budget) CanReserveLogo(provider string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.live == 0 && b.hasCapacityLocked(-2, provider, 1, true)
}

func (b *Budget) ReserveLogo(provider string) (func(), bool) {
	// Catalogue cleanup holds this lock before opening a write transaction.
	// Logo admission already holds that transaction, so it must never wait.
	if !b.mu.TryLock() {
		return nil, false
	}
	defer b.mu.Unlock()
	return b.reserveLocked(-2, provider, 1, false, false, true)
}

// Replenishment is background traffic, but may coexist with live playback.
// All account, provider, and global ceilings still apply.
func (b *Budget) ReserveReplenishment(account int64, provider string, limit int) (func(), bool) {
	return b.reserve(account, provider, limit, false, true, false)
}

// ReserveGuide permits guide metadata to refresh during long recordings on
// other subscriptions. External guide URLs have no trusted account identity;
// exclude all concurrent usage of their host when acquiring that reservation.
func (b *Budget) ReserveGuide(account int64, provider string, limit int) (func(), bool) {
	return b.reserve(account, provider, limit, false, true, account < 0)
}

// CanReserveGuide checks current capacity without taking a slot. The guide
// worker still reserves before each request because capacity can change.
func (b *Budget) CanReserveGuide(account int64, provider string, limit int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hasCapacityLocked(account, provider, limit, account < 0)
}

func (b *Budget) hasCapacityLocked(account int64, provider string, limit int, exclusiveProvider bool) bool {
	return !b.exclusiveProviders[provider] && (!exclusiveProvider || b.providers[provider] == 0) &&
		limit > 0 && b.total < b.global && b.accounts[account] < limit && b.providers[provider] < b.providerLimit
}

func (b *Budget) reserve(account int64, provider string, limit int, live, replenishment, exclusiveProvider bool) (func(), bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reserveLocked(account, provider, limit, live, replenishment, exclusiveProvider)
}

func (b *Budget) reserveLocked(account int64, provider string, limit int, live, replenishment, exclusiveProvider bool) (func(), bool) {
	if !b.hasCapacityLocked(account, provider, limit, exclusiveProvider) || (!live && !replenishment && b.live > 0) {
		return nil, false
	}
	if exclusiveProvider {
		b.exclusiveProviders[provider] = true
	}
	b.total++
	b.accounts[account]++
	b.providers[provider]++
	if live {
		b.live++
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			if exclusiveProvider {
				delete(b.exclusiveProviders, provider)
			}
			b.total--
			b.accounts[account]--
			if b.accounts[account] == 0 {
				delete(b.accounts, account)
			}
			b.providers[provider]--
			if b.providers[provider] == 0 {
				delete(b.providers, provider)
			}
			if live {
				b.live--
			}
		})
	}, true
}
func (b *Budget) Snapshot() Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Snapshot{b.total, b.live, b.global}
}

// WithProtectedAccounts excludes new reservations while a short queue-deletion
// transaction protects every account currently supplying playback.
func (b *Budget) WithProtectedAccounts(fn func([]int64) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := []int64{}
	for id, n := range b.accounts {
		if n > 0 {
			ids = append(ids, id)
		}
	}
	return fn(ids)
}

// AccountUsage is a snapshot, not a reservation. The serial checker subtracts
// its own metadata reservation before comparing provider-reported occupancy.
func (b *Budget) AccountUsage(id int64) int { b.mu.Lock(); defer b.mu.Unlock(); return b.accounts[id] }

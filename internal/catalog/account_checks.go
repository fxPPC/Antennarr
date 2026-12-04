package catalog

import (
	"database/sql"
	"fmt"
	"time"
)

const capacityStrikeInterval = 6 * time.Hour

type AccountAccess string

const (
	AccessUnknown  AccountAccess = "unknown"
	AccessFree     AccountAccess = "free"
	AccessLocal    AccountAccess = "local"
	AccessFull     AccountAccess = "full"
	AccessDeferred AccountAccess = "deferred"
)

type accountCheckState struct {
	state, previousKind                string
	failures, capacity                 int
	lastCapacityStrike, lastObservedNS int64
}

func accountCheckStateIn(tx *sql.Tx, id int64) (accountCheckState, error) {
	var v accountCheckState
	err := tx.QueryRow("SELECT state,last_failure_kind,failures,capacity_strikes,last_capacity_strike,capacity_observed_ns FROM accounts WHERE id=?", id).Scan(&v.state, &v.previousKind, &v.failures, &v.capacity, &v.lastCapacityStrike, &v.lastObservedNS)
	return v, err
}

func (v accountCheckState) unavailable() bool {
	return v.state == "retired" || v.state == "manually_blocked"
}

func accountEvent(tx *sql.Tx, id int64, now time.Time, kind, reason string, strikes int) error {
	_, err := tx.Exec("INSERT INTO events(happened,kind,reason,account_id,capacity_strikes) VALUES(?,?,?,?,?)", now.Unix(), kind, reason, id, strikes)
	return err
}

// Scheduling subtracts external_connections from the local connection_limit.
// Calculate the provider's spare capacity before applying the local cap.
func accountSchedulingCapacity(providerLimit, external int) (limit, occupied int) {
	providerLimit = max(1, providerLimit)
	limit = min(20, providerLimit)
	available := min(limit, max(0, providerLimit-max(0, external)))
	return limit, limit - available
}

// AccountMetadata records authenticated metadata without making a failed
// catalogue look healthy. Account access checks should use ObserveAccountAccess.
func (s *Store) AccountMetadata(id int64, providerLimit int, expires int64, connections int) error {
	limit, occupied := accountSchedulingCapacity(providerLimit, connections)
	hasSpare := limit > occupied
	_, e := s.DB.Exec(`UPDATE accounts SET connection_limit=?,expires=?,external_connections=?,next_check=CASE WHEN last_failure_kind='full_connections' AND ? THEN 0 ELSE next_check END,last_failure_kind=CASE WHEN last_failure_kind='full_connections' AND ? THEN '' ELSE last_failure_kind END,last_check=?,state=CASE WHEN state='unverified' THEN 'healthy' ELSE state END WHERE id=? AND state NOT IN('retired','manually_blocked')`, limit, expires, occupied, hasSpare, hasSpare, time.Now().Unix(), id)
	return e
}

// ObserveAccountAccess writes capacity evidence and its consequences together.
// observed is when the provider request started, so a slower response cannot
// replace newer evidence from a parallel check.
func (s *Store) ObserveAccountAccess(id int64, providerLimit int, expires int64, reported, owned int, known bool, observed time.Time) (AccountAccess, error) {
	return s.observeAccountAccessAt(id, providerLimit, expires, reported, owned, known, observed, time.Now())
}

func (s *Store) observeAccountAccessAt(id int64, providerLimit int, expires int64, reported, owned int, known bool, observed, now time.Time) (AccountAccess, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return AccessUnknown, err
	}
	defer tx.Rollback()
	cur, err := accountCheckStateIn(tx, id)
	if err != nil {
		return AccessUnknown, err
	}
	if cur.unavailable() {
		return AccessDeferred, nil
	}
	providerLimit = max(1, providerLimit)
	external := max(0, reported-owned)
	result := AccessUnknown
	if known {
		switch {
		case external >= providerLimit:
			result = AccessFull
		case owned > 0 && reported >= providerLimit:
			result = AccessLocal
		default:
			result = AccessFree
		}
	}
	if observed.UnixNano() <= cur.lastObservedNS {
		// Let the fresher result determine whether checks may resume.
		return AccessDeferred, nil
	}

	limit, occupied := accountSchedulingCapacity(providerLimit, external)
	// The persisted scheduling fields form a pair. Leave both at their last
	// known values when the provider does not report valid capacity data.
	if _, err = tx.Exec(`UPDATE accounts SET connection_limit=CASE WHEN ? THEN ? ELSE connection_limit END,expires=?,
	 external_connections=CASE WHEN ? THEN ? ELSE external_connections END,
	 next_check=CASE WHEN last_failure_kind='full_connections' AND ? THEN max(next_check,?) ELSE next_check END,
	 last_check=?,state=CASE WHEN state='unverified' THEN 'healthy' ELSE state END WHERE id=?`,
		known, limit, expires, known, occupied, result == AccessLocal || result == AccessUnknown, now.Add(time.Hour).Unix(), now.Unix(), id); err != nil {
		return result, err
	}
	switch result {
	case AccessFull:
		err = recordFullAccount(tx, id, cur, now, observed)
	case AccessFree:
		_, err = tx.Exec(`UPDATE accounts SET capacity_strikes=0,last_capacity_strike=0,capacity_observed_ns=?,
		 next_check=CASE WHEN last_failure_kind='full_connections' THEN 0 ELSE next_check END,
		 last_failure_kind=CASE WHEN last_failure_kind='full_connections' THEN '' ELSE last_failure_kind END WHERE id=?`, observed.UnixNano(), id)
		if err == nil && cur.capacity > 0 {
			err = accountEvent(tx, id, now, "account_capacity_cleared", "Free connection slot found; capacity strikes reset", 0)
		} else if err == nil {
			err = accountEvent(tx, id, now, "account_checked", "Free connection slot found", 0)
		}
	case AccessLocal:
		err = accountEvent(tx, id, now, "account_checked", "Capacity check deferred; Antennarr is using a connection", cur.capacity)
	default:
		err = accountEvent(tx, id, now, "account_checked", "Login succeeded; provider capacity unknown", cur.capacity)
		if cur.previousKind == "full_connections" {
			result = AccessDeferred
		}
	}
	if err != nil {
		return result, err
	}
	return result, tx.Commit()
}

func (s *Store) DiscoveryFailed(id int64, inactive bool, catalogue ...bool) error {
	return s.DiscoveryFailedReason(id, inactive, "unspecified", "access", 0, catalogue...)
}

// AccountFull is used when capacity has already been confirmed without metadata.
func (s *Store) AccountFull(id int64) error {
	return s.accountFullAt(id, time.Now())
}

func (s *Store) accountFullAt(id int64, now time.Time) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cur, err := accountCheckStateIn(tx, id)
	if err != nil {
		return err
	}
	if cur.unavailable() || now.UnixNano() < cur.lastObservedNS {
		return nil
	}
	if err = recordFullAccount(tx, id, cur, now, now); err != nil {
		return err
	}
	return tx.Commit()
}

func recordFullAccount(tx *sql.Tx, id int64, cur accountCheckState, now, observed time.Time) error {
	state := "suspect"
	kind := "account_full"
	reason := "Account is full; last capacity strike was less than six hours ago"
	delay := time.Hour
	if cur.previousKind == "full_connections" {
		delay = capacityStrikeInterval
	}
	nextCheck := now.Add(delay).Unix()
	if cur.capacity == 0 || now.UnixNano()-cur.lastCapacityStrike >= capacityStrikeInterval.Nanoseconds() {
		cur.capacity++
		cur.lastCapacityStrike = now.UnixNano()
		kind = "account_capacity_strike"
		reason = fmt.Sprintf("Account is full; capacity strike %d", cur.capacity)
		threshold := policyIn(tx).AccountCapacity
		if threshold > 0 && cur.capacity >= threshold {
			state, nextCheck = "retired", 0
			kind = "account_retired"
			reason = fmt.Sprintf("Account retired after %d consecutive full checks", cur.capacity)
		}
	}
	if _, err := tx.Exec(`UPDATE accounts SET state=?,capacity_strikes=?,last_capacity_strike=?,capacity_observed_ns=?,external_connections=max(external_connections,connection_limit),
	 next_check=?,last_check=?,last_failure_kind='full_connections',last_failure_phase='access',last_failure_status=0 WHERE id=?`,
		state, cur.capacity, cur.lastCapacityStrike, observed.UnixNano(), nextCheck, now.Unix(), id); err != nil {
		return err
	}
	if err := accountEvent(tx, id, now, kind, reason, cur.capacity); err != nil {
		return err
	}
	// A cached quality-mode roster must wait for a fresh media audition.
	if _, err := tx.Exec("INSERT INTO work_leases(kind,resource,until) SELECT 'quality_invalid',id,? FROM streams WHERE account_id=? ON CONFLICT(kind,resource) DO UPDATE SET until=max(until,excluded.until)", now.Add(time.Hour).Unix(), id); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE queue_positions SET position=random() & 9223372036854775807 WHERE kind='stream' AND source_id IN(SELECT id FROM streams WHERE account_id=?)", id); err != nil {
		return err
	}
	return releaseAccountRoster(tx, id, now, reason)
}

func releaseAccountRoster(tx *sql.Tx, id int64, now time.Time, reason string) error {
	for _, q := range []struct {
		text string
		args []any
	}{
		{"UPDATE roster_pass_work SET status=2 WHERE status=0 AND stream_id IN(SELECT id FROM streams WHERE account_id=?)", []any{id}},
		{"DELETE FROM roster_pass_accounts WHERE account_id=?", []any{id}},
		{"INSERT INTO events(happened,kind,channel_id,source_id,reason,account_id) SELECT ?,'roster_removed',channel_id,stream_id,?,account_id FROM roster WHERE account_id=?", []any{now.Unix(), reason, id}},
		{"DELETE FROM roster WHERE account_id=?", []any{id}},
		{"UPDATE queue_positions SET position=random() & 9223372036854775807 WHERE kind='account' AND source_id=?", []any{id}},
	} {
		if _, err := tx.Exec(q.text, q.args...); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DiscoveryFailedReason(id int64, inactive bool, kind, phase string, status int, catalogue ...bool) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cur, err := accountCheckStateIn(tx, id)
	if err != nil {
		return err
	}
	if cur.unavailable() {
		return nil
	}
	cur.failures++
	p := policyIn(tx)
	state := HealthState(cur.failures)
	if inactive && p.AccountFailures == 0 {
		state = "inactive"
	}
	if p.AccountFailures > 0 && cur.failures >= p.AccountFailures {
		state = "retired"
	}
	now := time.Now()
	if _, err = tx.Exec(`UPDATE accounts SET failures=?,state=?,next_check=0,last_check=?,
	 last_failure_kind=?,last_failure_phase=?,last_failure_status=?,
	 catalogue_checked=CASE WHEN ? THEN 0 ELSE catalogue_checked END WHERE id=?`,
		cur.failures, state, now.Unix(), kind, phase, status, len(catalogue) > 0 && catalogue[0], id); err != nil {
		return err
	}
	if err = accountEvent(tx, id, now, "account_check_failed", fmt.Sprintf("Account %s check failed (%s)", phase, kind), cur.capacity); err != nil {
		return err
	}
	if err = releaseAccountRoster(tx, id, now, "Account unavailable; recruiting replacement"); err != nil {
		return err
	}
	return tx.Commit()
}

// A complete access check can reset failures only when a usable catalogue is
// already saved. Catalogue failures clear that marker until discovery succeeds.
func (s *Store) AccountUsable(id int64) error {
	_, e := s.DB.Exec("UPDATE accounts SET failures=0,last_failure_kind='',last_failure_phase='',last_failure_status=0,state='healthy',next_check=0,check_successes=check_successes+1 WHERE id=? AND catalogue_checked>0 AND state NOT IN('retired','manually_blocked') AND last_failure_kind!='full_connections'", id)
	return e
}

func reviveCapacityRetirement(tx *sql.Tx, id int64, now time.Time) (bool, error) {
	result, err := tx.Exec(`UPDATE accounts SET state='unverified',failures=0,capacity_strikes=0,
	 last_capacity_strike=0,capacity_observed_ns=?,next_check=0,last_check=0,catalogue_checked=0,
	 last_failure_kind='',last_failure_phase='',last_failure_status=0,external_connections=0
	 WHERE id=? AND state='retired' AND last_failure_kind='full_connections'`, now.UnixNano(), id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	return true, accountEvent(tx, id, now, "account_reimported", "Retired account imported again with zero strikes", 0)
}

// A local catalogue bound is not evidence that the provider account is invalid.
func (s *Store) DeferCatalogue(id int64, kind string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cur, err := accountCheckStateIn(tx, id)
	if err != nil {
		return err
	}
	if cur.unavailable() {
		return nil
	}
	now := time.Now()
	if _, err = tx.Exec("UPDATE accounts SET state='suspect',next_check=0,last_check=?,last_failure_kind=?,last_failure_phase='catalogue',last_failure_status=0 WHERE id=?", now.Unix(), kind, id); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM roster_pass_accounts WHERE account_id=?", id); err != nil {
		return err
	}
	if err = accountEvent(tx, id, now, "account_deferred", fmt.Sprintf("Catalogue check deferred (%s); verified rosters retained", kind), cur.capacity); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE queue_positions SET position=random() & 9223372036854775807 WHERE kind='account' AND source_id=?", id); err != nil {
		return err
	}
	return tx.Commit()
}

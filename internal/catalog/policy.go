package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

type RemovalPolicy struct {
	AccountFailures int `json:"account_failures"`
	StreamFailures  int `json:"stream_failures"`
	AccountCapacity int `json:"account_capacity"`
}

const defaultAccountCapacity = 5

var ErrInvalidRemovalPolicy = errors.New("strike thresholds must be between 0 and 100")

func (s *Store) RemovalPolicy() (RemovalPolicy, error) {
	return readRemovalPolicy(context.Background(), s.DB)
}

func readRemovalPolicy(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (RemovalPolicy, error) {
	p := RemovalPolicy{AccountCapacity: defaultAccountCapacity}
	var raw string
	e := db.QueryRowContext(ctx, "SELECT value FROM settings WHERE name='removal_policy'").Scan(&raw)
	if e == sql.ErrNoRows {
		return p, nil
	}
	if e != nil {
		return p, e
	}
	e = json.Unmarshal([]byte(raw), &p)
	return p, e
}

func (s *Store) SaveRemovalPolicy(p RemovalPolicy) error {
	return s.PatchRemovalPolicy(RemovalPolicyPatch{&p.AccountFailures, &p.StreamFailures, &p.AccountCapacity})
}

func policyIn(tx *sql.Tx) RemovalPolicy {
	p, _ := readRemovalPolicy(context.Background(), tx)
	return p
}

type RemovalPolicyPatch struct {
	AccountFailures *int `json:"account_failures"`
	StreamFailures  *int `json:"stream_failures"`
	AccountCapacity *int `json:"account_capacity"`
}

func (patch RemovalPolicyPatch) apply(p RemovalPolicy) (RemovalPolicy, error) {
	if patch.AccountFailures != nil {
		p.AccountFailures = *patch.AccountFailures
	}
	if patch.StreamFailures != nil {
		p.StreamFailures = *patch.StreamFailures
	}
	if patch.AccountCapacity != nil {
		p.AccountCapacity = *patch.AccountCapacity
	}
	for _, n := range []int{p.AccountFailures, p.StreamFailures, p.AccountCapacity} {
		if n < 0 || n > 100 {
			return p, ErrInvalidRemovalPolicy
		}
	}
	return p, nil
}

func (s *Store) PatchRemovalPolicy(patch RemovalPolicyPatch) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := readRemovalPolicy(context.Background(), tx)
	if err != nil {
		return err
	}
	proposed, err := patch.apply(current)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(proposed)
	if _, err = tx.Exec("INSERT INTO settings(name,value) VALUES('removal_policy',?) ON CONFLICT(name) DO UPDATE SET value=excluded.value", string(raw)); err != nil {
		return err
	}
	return tx.Commit()
}

// PolicyImpact reports the current number of eligible rows meeting any newly
// enabled or lower limit. The next check still determines the outcome.
func (s *Store) PolicyImpact(ctx context.Context, patch RemovalPolicyPatch) (RemovalPolicy, error) {
	var impacted RemovalPolicy
	tx, closeSnapshot, err := s.readSnapshot(ctx)
	if err != nil {
		return impacted, err
	}
	defer closeSnapshot()
	current, err := readRemovalPolicy(ctx, tx)
	if err != nil {
		return impacted, err
	}
	proposed, err := patch.apply(current)
	if err != nil {
		return impacted, err
	}
	for _, rule := range []struct {
		old, next int
		query     string
		count     *int
	}{
		{current.AccountFailures, proposed.AccountFailures, "SELECT count(*) FROM accounts WHERE state NOT IN('retired','manually_blocked') AND failures>=?", &impacted.AccountFailures},
		{current.StreamFailures, proposed.StreamFailures, "SELECT count(*) FROM streams WHERE state NOT IN('retired','manually_blocked') AND consecutive_failures>=?", &impacted.StreamFailures},
		{current.AccountCapacity, proposed.AccountCapacity, "SELECT count(*) FROM accounts WHERE state NOT IN('retired','manually_blocked') AND capacity_strikes>=?", &impacted.AccountCapacity},
	} {
		if rule.next > 0 && (rule.old == 0 || rule.next < rule.old) {
			if err = tx.QueryRowContext(ctx, rule.query, rule.next).Scan(rule.count); err != nil {
				return impacted, err
			}
		}
	}
	return impacted, nil
}

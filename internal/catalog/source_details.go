package catalog

import "context"

type AccountCheck struct {
	Happened        int64  `json:"happened"`
	Kind            string `json:"kind"`
	Reason          string `json:"reason"`
	CapacityStrikes int    `json:"capacity_strikes"`
}

type AccountStreamRow struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	State     string `json:"state"`
	Failures  int    `json:"consecutive_failures"`
	LastCheck int64  `json:"last_check"`
}

type AccountStreamPage struct {
	Items   []AccountStreamRow `json:"items"`
	Total   int                `json:"total"`
	Offset  int                `json:"offset"`
	Limit   int                `json:"limit"`
	HasNext bool               `json:"has_next"`
}

type InputAccountDetail struct {
	Account QueueAccountRow   `json:"account"`
	Checks  []AccountCheck    `json:"checks"`
	Streams AccountStreamPage `json:"streams"`
}

func (s *Store) InputAccount(ctx context.Context, id int64, offset int) (InputAccountDetail, error) {
	out := InputAccountDetail{
		Checks:  []AccountCheck{},
		Streams: AccountStreamPage{Items: []AccountStreamRow{}, Limit: 50},
	}
	tx, closeSnapshot, err := s.readSnapshot(ctx)
	if err != nil {
		return out, err
	}
	defer closeSnapshot()
	if err = out.Account.scan(tx.QueryRowContext(ctx, "SELECT "+sourceColumns+" FROM accounts a WHERE a.id=?", id)); err != nil {
		return out, err
	}
	out.Streams.Total = out.Account.Streams
	out.Streams.Offset = max(0, min(offset, max(0, (out.Streams.Total-1)/out.Streams.Limit)*out.Streams.Limit))
	rows, err := tx.QueryContext(ctx, `SELECT id,name,state,consecutive_failures,last_check FROM streams
	 WHERE account_id=? ORDER BY id LIMIT ? OFFSET ?`, id, out.Streams.Limit, out.Streams.Offset)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var stream AccountStreamRow
		if err = rows.Scan(&stream.ID, &stream.Name, &stream.State, &stream.Failures, &stream.LastCheck); err != nil {
			rows.Close()
			return out, err
		}
		out.Streams.Items = append(out.Streams.Items, stream)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	out.Streams.HasNext = out.Streams.Offset+len(out.Streams.Items) < out.Streams.Total
	rows, err = tx.QueryContext(ctx, `SELECT happened,kind,reason,capacity_strikes FROM events
	 WHERE account_id=? AND kind IN ('account_checked','account_check_failed','account_full',
	  'account_capacity_cleared','account_capacity_strike','account_retired','account_deferred','account_reimported')
	 ORDER BY id DESC LIMIT 30`, id)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var check AccountCheck
		if err = rows.Scan(&check.Happened, &check.Kind, &check.Reason, &check.CapacityStrikes); err != nil {
			rows.Close()
			return out, err
		}
		out.Checks = append(out.Checks, check)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	return out, nil
}

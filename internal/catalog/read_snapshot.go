package catalog

import (
	"context"
	"database/sql"
)

// Use a deferred transaction for dashboard reads. The catalogue pool uses
// BEGIN IMMEDIATE by default, which reserves SQLite's only writer slot.
func (s *Store) readSnapshot(ctx context.Context) (*sql.Conn, func(), error) {
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	if _, err = conn.ExecContext(ctx, "BEGIN DEFERRED"); err != nil {
		conn.Close()
		return nil, nil, err
	}
	return conn, func() {
		conn.ExecContext(context.Background(), "ROLLBACK")
		conn.Close()
	}, nil
}

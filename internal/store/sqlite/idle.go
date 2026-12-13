package sqlite

import (
	"context"
	"database/sql"
)

func (s *Store) IdleTimeouts(ctx context.Context) (map[string]int, error) {
	rows, err := s.idleDB.QueryContext(ctx, "SELECT model_id,seconds FROM model_idle_timeouts")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var seconds int
		if err := rows.Scan(&id, &seconds); err != nil {
			return nil, err
		}
		out[id] = seconds
	}
	return out, rows.Err()
}
func (s *Store) SaveIdleTimeout(ctx context.Context, id string, seconds *int) error {
	return saveIdleTimeout(ctx, s.idleDB, id, seconds)
}

type settingsWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func saveIdleTimeout(ctx context.Context, db settingsWriter, id string, seconds *int) error {
	if seconds == nil {
		_, err := db.ExecContext(ctx, "DELETE FROM model_idle_timeouts WHERE model_id=?", id)
		return err
	}
	_, err := db.ExecContext(ctx, "INSERT INTO model_idle_timeouts(model_id,seconds) VALUES(?,?) ON CONFLICT(model_id) DO UPDATE SET seconds=excluded.seconds", id, *seconds)
	return err
}

// UseIdleFile gives an otherwise ephemeral instance durable model settings
// and per-model spend without retaining individual requests.
// Call once at startup, before handing the store to the server.
func (s *Store) UseIdleFile(path string) error {
	db, _, err := openDB(context.Background(), path, migrationFS, "migrations")
	if err == nil {
		s.idleDB = db
		if s.inMemory {
			s.activity.spendDB = db
		}
	}
	return err
}

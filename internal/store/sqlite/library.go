package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/mostlygeek/llama-swap/internal/modellibrary"
)

func (s *Store) ModelLabels(ctx context.Context) (map[string]string, error) {
	rows, err := s.idleDB.QueryContext(ctx, "SELECT model_id,label FROM model_labels")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	labels := map[string]string{}
	for rows.Next() {
		var id, label string
		if err := rows.Scan(&id, &label); err != nil {
			return nil, err
		}
		labels[id] = label
	}
	return labels, rows.Err()
}

func (s *Store) SaveModelSettings(ctx context.Context, id, label string, seconds *int) error {
	tx, err := s.idleDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if label == "" {
		_, err = tx.ExecContext(ctx, "DELETE FROM model_labels WHERE model_id=?", id)
	} else {
		_, err = tx.ExecContext(ctx, "INSERT INTO model_labels(model_id,label) VALUES(?,?) ON CONFLICT(model_id) DO UPDATE SET label=excluded.label", id, label)
	}
	if err != nil {
		return err
	}
	if err := saveIdleTimeout(ctx, tx, id, seconds); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ModelLibrary(ctx context.Context) (modellibrary.Library, error) {
	lib := modellibrary.Library{Directories: []modellibrary.Directory{}, Models: []modellibrary.Model{}}
	var data []byte
	err := s.idleDB.QueryRowContext(ctx, "SELECT data FROM model_library WHERE id=1").Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return lib, nil
	}
	if err != nil {
		return lib, err
	}
	err = json.Unmarshal(data, &lib)
	return lib, err
}

func (s *Store) SaveModelLibrary(ctx context.Context, lib modellibrary.Library) error {
	data, err := json.Marshal(lib)
	if err != nil {
		return err
	}
	_, err = s.idleDB.ExecContext(ctx, "INSERT INTO model_library(id,data) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data", string(data))
	return err
}

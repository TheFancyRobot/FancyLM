package sqlite

import "context"

func (s *Store) ThinkingTagOverrides(ctx context.Context, modelID string) (global, model *bool, err error) {
	rows, err := s.idleDB.QueryContext(ctx, "SELECT model_id, enabled FROM thinking_tag_overrides WHERE model_id IN ('', ?)", modelID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var enabled bool
		if err := rows.Scan(&id, &enabled); err != nil {
			return nil, nil, err
		}
		if id == "" {
			global = &enabled
		} else {
			model = &enabled
		}
	}
	return global, model, rows.Err()
}

func (s *Store) SaveGlobalThinkingTagOverride(ctx context.Context, enabled *bool) error {
	return saveThinkingTagOverride(ctx, s.idleDB, "", enabled)
}

func saveThinkingTagOverride(ctx context.Context, db settingsWriter, id string, enabled *bool) error {
	if enabled == nil {
		_, err := db.ExecContext(ctx, "DELETE FROM thinking_tag_overrides WHERE model_id=?", id)
		return err
	}
	_, err := db.ExecContext(ctx, "INSERT INTO thinking_tag_overrides(model_id,enabled) VALUES(?,?) ON CONFLICT(model_id) DO UPDATE SET enabled=excluded.enabled", id, *enabled)
	return err
}

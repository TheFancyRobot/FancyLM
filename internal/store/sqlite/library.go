package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/TheFancyRobot/FancyLM/internal/config"
	"github.com/TheFancyRobot/FancyLM/internal/modellibrary"
	"github.com/TheFancyRobot/FancyLM/internal/pricing"
	"github.com/TheFancyRobot/FancyLM/internal/store"
)

func (s *Store) ModelAliasEdits(ctx context.Context) (map[string]string, error) {
	return s.modelStrings(ctx, "SELECT name,target FROM model_aliases")
}

// An empty target hides a YAML alias. A rename may change two rows.
func (s *Store) SaveModelAliasEdits(ctx context.Context, changes map[string]*string) error {
	tx, err := s.idleDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for name, target := range changes {
		if target == nil {
			_, err = tx.ExecContext(ctx, "DELETE FROM model_aliases WHERE name=?", name)
		} else {
			_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO model_aliases(name,target) VALUES(?,?)", name, target)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ModelLabels(ctx context.Context) (map[string]string, error) {
	return s.modelStrings(ctx, "SELECT model_id,label FROM model_labels")
}

func (s *Store) ModelPricing(ctx context.Context) (map[string]pricing.Rates, error) {
	rows, err := s.modelStrings(ctx, "SELECT model_id,rates FROM model_pricing")
	if err != nil {
		return nil, err
	}
	result := make(map[string]pricing.Rates, len(rows))
	for id, raw := range rows {
		var rates pricing.Rates
		if err := json.Unmarshal([]byte(raw), &rates); err != nil {
			return nil, err
		}
		if err := rates.Validate(); err != nil {
			return nil, err
		}
		result[id] = rates
	}
	return result, nil
}

func (s *Store) PolyStrataOverrides(ctx context.Context) (map[string]config.PolyStrataSplit, error) {
	rows, err := s.idleDB.QueryContext(ctx, "SELECT model_id,gpu_count,min_gpu_count,vram_mib FROM polystrata_overrides")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	overrides := map[string]config.PolyStrataSplit{}
	for rows.Next() {
		var id string
		var split config.PolyStrataSplit
		if err := rows.Scan(&id, &split.GPUCount, &split.MinGPUCount, &split.VRAMMiB); err != nil {
			return nil, err
		}
		overrides[id] = split
	}
	return overrides, rows.Err()
}

func (s *Store) ModelEngines(ctx context.Context) (map[string]string, error) {
	return s.modelStrings(ctx, "SELECT model_id,engine FROM model_engines")
}

func (s *Store) modelStrings(ctx context.Context, query string) (map[string]string, error) {
	rows, err := s.idleDB.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := map[string]string{}
	for rows.Next() {
		var id, value string
		if err := rows.Scan(&id, &value); err != nil {
			return nil, err
		}
		values[id] = value
	}
	return values, rows.Err()
}

func (s *Store) SaveModelSettings(ctx context.Context, id string, settings store.ModelSettings) error {
	tx, err := s.idleDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if settings.Label == "" {
		_, err = tx.ExecContext(ctx, "DELETE FROM model_labels WHERE model_id=?", id)
	} else {
		_, err = tx.ExecContext(ctx, "INSERT INTO model_labels(model_id,label) VALUES(?,?) ON CONFLICT(model_id) DO UPDATE SET label=excluded.label", id, settings.Label)
	}
	if err != nil {
		return err
	}
	if err := saveIdleTimeout(ctx, tx, id, settings.Seconds); err != nil {
		return err
	}
	if settings.PriceMapping != nil {
		if *settings.PriceMapping == "" {
			_, err = tx.ExecContext(ctx, "DELETE FROM model_price_mappings WHERE model_id=?", id)
		} else {
			_, err = tx.ExecContext(ctx, "INSERT INTO model_price_mappings(model_id,price_key) VALUES(?,?) ON CONFLICT(model_id) DO UPDATE SET price_key=excluded.price_key", id, *settings.PriceMapping)
		}
		if err != nil {
			return err
		}
	}
	if settings.UpdatePricing {
		if settings.Pricing == nil {
			_, err = tx.ExecContext(ctx, "DELETE FROM model_pricing WHERE model_id=?", id)
		} else {
			if err := settings.Pricing.Validate(); err != nil {
				return err
			}
			raw, errMarshal := json.Marshal(settings.Pricing)
			if errMarshal != nil {
				return errMarshal
			}
			_, err = tx.ExecContext(ctx, "INSERT INTO model_pricing(model_id,rates) VALUES(?,?) ON CONFLICT(model_id) DO UPDATE SET rates=excluded.rates", id, string(raw))
		}
		if err != nil {
			return err
		}
	}
	if settings.UpdatePolyStrata {
		if split := settings.PolyStrata; split == nil {
			_, err = tx.ExecContext(ctx, "DELETE FROM polystrata_overrides WHERE model_id=?", id)
		} else {
			_, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO polystrata_overrides(model_id,gpu_count,min_gpu_count,vram_mib) VALUES(?,?,?,?)", id, split.GPUCount, split.MinGPUCount, split.VRAMMiB)
		}
		if err != nil {
			return err
		}
	}
	if settings.Engine != nil {
		if *settings.Engine == "" {
			_, err = tx.ExecContext(ctx, "DELETE FROM model_engines WHERE model_id=?", id)
		} else {
			_, err = tx.ExecContext(ctx, "INSERT INTO model_engines(model_id,engine) VALUES(?,?) ON CONFLICT(model_id) DO UPDATE SET engine=excluded.engine", id, *settings.Engine)
		}
		if err != nil {
			return err
		}
	}
	if settings.UpdateThinkingTags {
		if err := saveThinkingTagOverride(ctx, tx, id, settings.SuppressThinkingTags); err != nil {
			return err
		}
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

func (s *Store) ModelPriceMappings(ctx context.Context) (map[string]string, error) {
	return s.modelStrings(ctx, "SELECT model_id,price_key FROM model_price_mappings")
}

func (s *Store) PriceCatalog(ctx context.Context) (pricing.Snapshot, error) {
	var raw string
	var snap pricing.Snapshot
	err := s.idleDB.QueryRowContext(ctx, "SELECT snapshot FROM price_catalog WHERE id=1").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return snap, nil
	}
	if err != nil {
		return snap, err
	}
	if err = json.Unmarshal([]byte(raw), &snap); err != nil {
		return pricing.Snapshot{}, err
	}
	for _, q := range snap.Quotes {
		if err = q.Rates.Validate(); err != nil {
			return pricing.Snapshot{}, err
		}
	}
	return snap, nil
}

func (s *Store) SavePriceCatalog(ctx context.Context, snap pricing.Snapshot) error {
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	_, err = s.idleDB.ExecContext(ctx, "INSERT INTO price_catalog(id,snapshot) VALUES(1,?) ON CONFLICT(id) DO UPDATE SET snapshot=excluded.snapshot", string(raw))
	return err
}

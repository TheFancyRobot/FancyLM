-- +goose Up
CREATE TABLE model_pricing (model_id TEXT PRIMARY KEY, rates TEXT NOT NULL);
ALTER TABLE activity ADD COLUMN cost_pico INTEGER;
ALTER TABLE activity ADD COLUMN cache_write_tokens INTEGER NOT NULL DEFAULT 0;

CREATE INDEX activity_priced_by_model ON activity(model_id, cost_pico) WHERE cost_pico IS NOT NULL;

-- +goose Down
DROP INDEX activity_priced_by_model;
ALTER TABLE activity DROP COLUMN cache_write_tokens;
ALTER TABLE activity DROP COLUMN cost_pico;
DROP TABLE model_pricing;

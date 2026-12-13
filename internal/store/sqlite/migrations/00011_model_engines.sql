-- +goose Up
CREATE TABLE model_engines (model_id TEXT PRIMARY KEY, engine TEXT NOT NULL);

-- +goose Down
DROP TABLE model_engines;

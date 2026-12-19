-- +goose Up
CREATE TABLE model_aliases (name TEXT PRIMARY KEY, target TEXT NOT NULL);

-- +goose Down
DROP TABLE model_aliases;

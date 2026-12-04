-- +goose Up
CREATE TABLE model_labels (model_id TEXT PRIMARY KEY, label TEXT NOT NULL);
CREATE TABLE model_library (id INTEGER PRIMARY KEY CHECK (id = 1), data TEXT NOT NULL);
-- +goose Down
DROP TABLE model_library;
DROP TABLE model_labels;

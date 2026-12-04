-- +goose Up
CREATE TABLE model_idle_timeouts (
    model_id TEXT PRIMARY KEY,
    seconds INTEGER NOT NULL CHECK (seconds > 0)
);
-- +goose Down
DROP TABLE model_idle_timeouts;

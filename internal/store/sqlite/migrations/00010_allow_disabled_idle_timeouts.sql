-- +goose Up
ALTER TABLE model_idle_timeouts RENAME TO old_idle_timeouts;
CREATE TABLE model_idle_timeouts (
    model_id TEXT PRIMARY KEY,
    seconds INTEGER NOT NULL CHECK (seconds >= 0)
);
INSERT INTO model_idle_timeouts SELECT model_id, seconds FROM old_idle_timeouts;
DROP TABLE old_idle_timeouts;

-- +goose Down
ALTER TABLE model_idle_timeouts RENAME TO old_idle_timeouts;
CREATE TABLE model_idle_timeouts (
    model_id TEXT PRIMARY KEY,
    seconds INTEGER NOT NULL CHECK (seconds > 0)
);
INSERT INTO model_idle_timeouts SELECT model_id, seconds FROM old_idle_timeouts WHERE model_id <> '' AND seconds > 0;
DROP TABLE old_idle_timeouts;

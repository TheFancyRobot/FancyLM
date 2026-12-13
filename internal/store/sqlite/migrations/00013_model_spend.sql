-- +goose Up
-- Used only when the activity log is ephemeral.
CREATE TABLE model_spend (
    model_id TEXT PRIMARY KEY,
    priced_requests INTEGER NOT NULL,
    cost_pico INTEGER NOT NULL
);

-- +goose Down
DROP TABLE model_spend;

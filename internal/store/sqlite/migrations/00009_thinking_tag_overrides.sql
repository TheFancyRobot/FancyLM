-- +goose Up
CREATE TABLE thinking_tag_overrides (
    model_id TEXT PRIMARY KEY,
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1))
);

-- +goose Down
DROP TABLE thinking_tag_overrides;

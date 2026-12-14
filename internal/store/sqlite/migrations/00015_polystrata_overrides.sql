-- +goose Up
CREATE TABLE polystrata_overrides (
    model_id TEXT PRIMARY KEY,
    gpu_count INTEGER NOT NULL,
    min_gpu_count INTEGER NOT NULL,
    vram_mib INTEGER NOT NULL
);

-- +goose Down
DROP TABLE polystrata_overrides;

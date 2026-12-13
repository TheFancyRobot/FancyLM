-- +goose Up
CREATE TABLE price_catalog (id INTEGER PRIMARY KEY CHECK(id = 1), snapshot TEXT NOT NULL);
CREATE TABLE model_price_mappings (model_id TEXT PRIMARY KEY, price_key TEXT NOT NULL);

-- +goose Down
DROP TABLE model_price_mappings;
DROP TABLE price_catalog;

-- +goose Up
-- Sensors may report every few seconds. Anomaly detection needs weeks of history every hour,
-- so it reads this small table instead of raw metrics
CREATE TABLE IF NOT EXISTS beehive_weight_hourly (
    hive_id VARCHAR(50) NOT NULL,
    hour TIMESTAMPTZ NOT NULL,
    weight_kg REAL NOT NULL,
    PRIMARY KEY (hive_id, hour)
);
CREATE INDEX IF NOT EXISTS idx_beehive_weight_hourly_hour ON beehive_weight_hourly (hour);

CREATE TABLE IF NOT EXISTS hive_anomalies (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    hive_id VARCHAR(50) NOT NULL,
    metric_type VARCHAR(50) NOT NULL,
    kind VARCHAR(32) NOT NULL,
    started_at TIMESTAMPTZ NOT NULL,
    ended_at TIMESTAMPTZ NOT NULL,
    score REAL NOT NULL,
    change_value REAL NOT NULL,
    detector VARCHAR(32) NOT NULL,
    feedback VARCHAR(32),
    feedback_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (hive_id, metric_type, detector, started_at)
);

-- +goose Down
DROP TABLE IF EXISTS hive_anomalies;
DROP TABLE IF EXISTS beehive_weight_hourly;

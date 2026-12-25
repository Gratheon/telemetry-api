package main

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Gratheon/telemetry-api/internal/anomaly"
	"github.com/Gratheon/telemetry-api/internal/telemetry"
)

const anomalyColumns = `id, hive_id, metric_type, kind, started_at, ended_at, score, change_value, detector, feedback`

// RefreshHourlyWeights recalculates medians of whole hours in [from, to). Zero is a sensor fault, not a weight.
func (s *postgresStore) RefreshHourlyWeights(ctx context.Context, from, to time.Time) error {
	start := time.Now()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO beehive_weight_hourly (hive_id, hour, weight_kg)
		SELECT hive_id, date_trunc('hour', time, 'UTC'), percentile_cont(0.5) WITHIN GROUP (ORDER BY weight_kg)
		FROM beehive_metrics
		WHERE time >= $1 AND time < $2 AND weight_kg > 0 AND weight_kg < 'Infinity'
		GROUP BY 1, 2
		ON CONFLICT (hive_id, hour) DO UPDATE SET weight_kg = EXCLUDED.weight_kg
	`, from, to)
	recordDBQuery("refresh_hourly_weights", start, err)
	return err
}

func (s *postgresStore) ReadHourlyWeights(ctx context.Context, from, to time.Time) ([]telemetry.HourlyWeight, error) {
	start := time.Now()
	rows := []telemetry.HourlyWeight{}
	err := s.db.SelectContext(ctx, &rows, `
		SELECT hive_id, hour, weight_kg
		FROM beehive_weight_hourly
		WHERE hour >= $1 AND hour < $2
		ORDER BY hive_id, hour
	`, from, to)
	recordDBQuery("read_hourly_weights", start, err)
	return rows, err
}

// SaveAnomaly updates an already known anomaly. Late readings can move its start by some hours,
// and separate anomalies are always further apart than MergeGap, so the nearest one is the same.
func (s *postgresStore) SaveAnomaly(ctx context.Context, record telemetry.AnomalyRecord) error {
	start := time.Now()
	_, err := s.db.ExecContext(ctx, `
		WITH known AS (
			UPDATE hive_anomalies
			SET kind = $3, ended_at = $5, score = $6, change_value = $7
			WHERE hive_id = $1 AND metric_type = $2 AND detector = $8
				AND started_at > $4::timestamptz - make_interval(secs => $9)
				AND started_at < $4::timestamptz + make_interval(secs => $9)
			RETURNING id
		)
		INSERT INTO hive_anomalies (hive_id, metric_type, kind, started_at, ended_at, score, change_value, detector)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8
		WHERE NOT EXISTS (SELECT 1 FROM known)
	`, record.HiveID, record.MetricType, record.Kind, record.StartedAt, record.EndedAt,
		record.Score, record.ChangeValue, record.Detector, anomaly.MergeGap.Seconds())
	recordDBQuery("save_anomaly", start, err)
	return err
}

func (s *postgresStore) ReadAnomalies(ctx context.Context, hiveIDs []string, from, to time.Time) ([]telemetry.AnomalyRecord, error) {
	start := time.Now()
	rows := []telemetry.AnomalyRecord{}
	// Only the current detector: others may run unseen for comparison
	err := s.db.SelectContext(ctx, &rows, `
		SELECT `+anomalyColumns+`
		FROM hive_anomalies
		WHERE hive_id = ANY($1) AND started_at >= $2 AND started_at <= $3 AND detector = $4
		ORDER BY started_at
	`, hiveIDs, from, to, anomaly.DetectorName)
	recordDBQuery("read_anomalies", start, err)
	return rows, err
}

func (s *postgresStore) ReadAnomaly(ctx context.Context, id int64) (*telemetry.AnomalyRecord, error) {
	start := time.Now()
	var record telemetry.AnomalyRecord
	err := s.db.GetContext(ctx, &record, `SELECT `+anomalyColumns+` FROM hive_anomalies WHERE id = $1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		recordDBQuery("read_anomaly", start, nil)
		return nil, nil
	}
	recordDBQuery("read_anomaly", start, err)
	if err != nil {
		return nil, err
	}
	return &record, nil
}

func (s *postgresStore) SetAnomalyFeedback(ctx context.Context, id int64, feedback *string) error {
	start := time.Now()
	_, err := s.db.ExecContext(ctx, `UPDATE hive_anomalies SET feedback = $2, feedback_at = NOW() WHERE id = $1`, id, feedback)
	recordDBQuery("set_anomaly_feedback", start, err)
	return err
}

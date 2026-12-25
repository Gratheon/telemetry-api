package main

import (
	"context"
	"math"
	"time"

	logger "github.com/Gratheon/log-lib-go"
	"github.com/Gratheon/telemetry-api/internal/anomaly"
	"github.com/Gratheon/telemetry-api/internal/telemetry"
)

const (
	// Older anomalies are not looked for again, but devices may send readings some days late
	anomalyReportPeriod = 7 * 24 * time.Hour
	anomalyLookback     = anomaly.History + anomalyReportPeriod
	anomalyRefreshAge   = 48 * time.Hour
	anomalyJobTimeout   = 10 * time.Minute
	// Devices need some time to send the last readings of an hour
	anomalyJobDelay = 5 * time.Minute
)

type anomalyJobStore interface {
	RefreshHourlyWeights(ctx context.Context, from, to time.Time) error
	ReadHourlyWeights(ctx context.Context, from, to time.Time) ([]telemetry.HourlyWeight, error)
	SaveAnomaly(ctx context.Context, record telemetry.AnomalyRecord) error
}

// runAnomalyJob detects anomalies at start and then after every full hour, until ctx is cancelled.
func runAnomalyJob(ctx context.Context, store anomalyJobStore) {
	refresh := anomalyLookback
	for {
		now := time.Now().UTC()
		started := time.Now()
		runCtx, cancel := context.WithTimeout(ctx, anomalyJobTimeout)
		found, err := detectAnomalies(runCtx, store, now, refresh)
		cancel()
		if err != nil {
			logger.Error("anomaly detection failed", map[string]interface{}{"error": err.Error()})
		} else {
			refresh = anomalyRefreshAge
			logger.Info("anomaly detection finished", map[string]interface{}{"found": found, "duration_ms": time.Since(started).Milliseconds()})
		}

		next := now.Truncate(time.Hour).Add(time.Hour + anomalyJobDelay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
	}
}

func detectAnomalies(ctx context.Context, store anomalyJobStore, now time.Time, refresh time.Duration) (int, error) {
	end := now.Truncate(time.Hour) // the current hour is incomplete
	if err := store.RefreshHourlyWeights(ctx, end.Add(-refresh), end); err != nil {
		return 0, err
	}
	rows, err := store.ReadHourlyWeights(ctx, end.Add(-anomalyLookback), end)
	if err != nil {
		return 0, err
	}

	found := 0
	for len(rows) > 0 {
		size := 1
		for size < len(rows) && rows[size].HiveID == rows[0].HiveID {
			size++
		}
		hive := rows[:size]
		rows = rows[size:]

		for _, a := range anomaly.DetectWeight(hive[0].Hour, toHourlySeries(hive)) {
			if a.StartedAt.Before(end.Add(-anomalyReportPeriod)) {
				continue
			}
			err := store.SaveAnomaly(ctx, telemetry.AnomalyRecord{
				HiveID:      hive[0].HiveID,
				MetricType:  telemetry.MetricTypeWeight,
				Kind:        string(a.Kind),
				StartedAt:   a.StartedAt,
				EndedAt:     a.EndedAt,
				Score:       a.Score,
				ChangeValue: a.ChangeKg,
				Detector:    anomaly.DetectorName,
			})
			if err != nil {
				return found, err
			}
			found++
		}
	}
	return found, nil
}

// toHourlySeries turns sorted readings of one hive into a series without skipped hours.
func toHourlySeries(rows []telemetry.HourlyWeight) []float64 {
	first := rows[0].Hour
	series := make([]float64, int(rows[len(rows)-1].Hour.Sub(first)/time.Hour)+1)
	for i := range series {
		series[i] = math.NaN()
	}
	for _, row := range rows {
		series[int(row.Hour.Sub(first)/time.Hour)] = row.WeightKg
	}
	return series
}

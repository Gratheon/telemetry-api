package telemetry

import (
	"context"
	"time"
)

const MetricTypeWeight = "WEIGHT"

type HourlyWeight struct {
	HiveID   string    `db:"hive_id"`
	Hour     time.Time `db:"hour"`
	WeightKg float64   `db:"weight_kg"`
}

type AnomalyRecord struct {
	ID          int64     `db:"id"`
	HiveID      string    `db:"hive_id"`
	MetricType  string    `db:"metric_type"`
	Kind        string    `db:"kind"`
	StartedAt   time.Time `db:"started_at"`
	EndedAt     time.Time `db:"ended_at"`
	Score       float64   `db:"score"`
	ChangeValue float64   `db:"change_value"`
	Detector    string    `db:"detector"`
	Feedback    *string   `db:"feedback"`
}

type AnomalyStore interface {
	ReadAnomalies(ctx context.Context, hiveIDs []string, from, to time.Time) ([]AnomalyRecord, error)
	// ReadAnomaly returns nil if there is no such anomaly.
	ReadAnomaly(ctx context.Context, id int64) (*AnomalyRecord, error)
	SetAnomalyFeedback(ctx context.Context, id int64, feedback *string) error
}

// HiveAccess tells which hives belong to a user.
type HiveAccess interface {
	OwnedHives(ctx context.Context, userID string, hiveIDs []string) ([]string, error)
}

type userIDKey struct{}

// WithUserID stores the user on whose behalf an internal service calls. Empty if it did not say.
func WithUserID(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, userIDKey{}, userID)
}

func UserID(ctx context.Context) string {
	userID, _ := ctx.Value(userIDKey{}).(string)
	return userID
}

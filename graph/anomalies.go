package graph

import (
	"strconv"

	"github.com/Gratheon/telemetry-api/graph/model"
	"github.com/Gratheon/telemetry-api/internal/telemetry"
)

// The largest billing plan allows 200 hives
const maxAnomalyHives = 200

func toAnomaly(record telemetry.AnomalyRecord) *model.Anomaly {
	var feedback *model.AnomalyFeedback
	if record.Feedback != nil {
		value := model.AnomalyFeedback(*record.Feedback)
		feedback = &value
	}
	return &model.Anomaly{
		ID:          strconv.FormatInt(record.ID, 10),
		HiveID:      record.HiveID,
		MetricType:  record.MetricType,
		Kind:        model.AnomalyKind(record.Kind),
		StartedAt:   record.StartedAt,
		EndedAt:     record.EndedAt,
		ChangeValue: record.ChangeValue,
		Score:       record.Score,
		Feedback:    feedback,
	}
}

func toAnomalyList(records []telemetry.AnomalyRecord) *model.AnomalyList {
	anomalies := make([]*model.Anomaly, 0, len(records))
	for _, record := range records {
		anomalies = append(anomalies, toAnomaly(record))
	}
	return &model.AnomalyList{Anomalies: anomalies}
}

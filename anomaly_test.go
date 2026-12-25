package main

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Gratheon/telemetry-api/internal/telemetry"
)

func (m *integrationStoreMock) ReadAnomalies(_ context.Context, hiveIDs []string, _, _ time.Time) ([]telemetry.AnomalyRecord, error) {
	var result []telemetry.AnomalyRecord
	for _, record := range m.anomalies {
		if slices.Contains(hiveIDs, record.HiveID) {
			result = append(result, record)
		}
	}
	return result, nil
}

func (m *integrationStoreMock) ReadAnomaly(_ context.Context, id int64) (*telemetry.AnomalyRecord, error) {
	for _, record := range m.anomalies {
		if record.ID == id {
			return &record, nil
		}
	}
	return nil, nil
}

func (m *integrationStoreMock) SetAnomalyFeedback(_ context.Context, id int64, feedback *string) error {
	for i := range m.anomalies {
		if m.anomalies[i].ID == id {
			m.anomalies[i].Feedback = feedback
		}
	}
	return nil
}

// newSwarmStub answers like swarm-api: a hive is null unless it belongs to the user of the header.
func newSwarmStub(t *testing.T, owners map[string]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Variables map[string]string `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode swarm request: %v", err)
		}
		data := map[string]interface{}{}
		for alias, id := range body.Variables {
			data[alias] = nil
			if owners[id] == r.Header.Get("internal-userId") {
				data[alias] = map[string]string{"id": id}
			}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"data": data})
	}))
	t.Cleanup(server.Close)
	return server
}

func TestAnomalyAccess(t *testing.T) {
	swarm := newSwarmStub(t, map[string]string{"10": "1", "20": "2"})
	const list = `{"query":"{ anomalies(hiveIds: [\"10\", \"20\", \"x\"], timeFrom: \"2026-01-01T00:00:00Z\", timeTo: \"2026-02-01T00:00:00Z\") { ... on AnomalyList { anomalies { id kind } } ... on TelemetryError { message } } }"}`
	const feedback = `{"query":"mutation { setAnomalyFeedback(id: 100, feedback: SWARM) { ... on Anomaly { id feedback } ... on TelemetryError { message } } }"}`

	testCases := []struct {
		name, swarmURL, userID, body, want string
		wantSaved                          bool
	}{
		{"own hives only", swarm.URL, "1", list, `{"data":{"anomalies":{"anomalies":[{"id":"100","kind":"SUDDEN_LOSS"}]}}}`, false},
		{"no user", swarm.URL, "", list, `{"data":{"anomalies":{"anomalies":[]}}}`, false},
		{"swarm-api is down", "http://127.0.0.1:1", "1", list, `{"data":{"anomalies":{"message":"Internal server error"}}}`, false},
		{"feedback for own hive", swarm.URL, "1", feedback, `{"data":{"setAnomalyFeedback":{"id":"100","feedback":"SWARM"}}}`, true},
		{"feedback for foreign hive", swarm.URL, "2", feedback, `{"data":{"setAnomalyFeedback":{"message":"Anomaly not found"}}}`, false},
		{"feedback without user", swarm.URL, "", feedback, `{"data":{"setAnomalyFeedback":{"message":"Anomaly not found"}}}`, false},
		{"feedback when swarm-api is down", "http://127.0.0.1:1", "1", feedback, `{"data":{"setAnomalyFeedback":{"message":"Internal server error"}}}`, false},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			store := &integrationStoreMock{anomalies: []telemetry.AnomalyRecord{
				{ID: 100, HiveID: "10", MetricType: "WEIGHT", Kind: "SUDDEN_LOSS"},
				{ID: 200, HiveID: "20", MetricType: "WEIGHT", Kind: "GAIN"},
			}}
			request := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(tc.body))
			request.RemoteAddr = "127.0.0.1:5000"
			request.Header.Set("Content-Type", "application/json")
			if tc.userID != "" {
				request.Header.Set(internalUserIDHeader, tc.userID)
			}
			response := httptest.NewRecorder()
			newProdLikeHandler(config{SwarmAPIURL: tc.swarmURL}, store).ServeHTTP(response, request)

			if got := strings.TrimSpace(response.Body.String()); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
			if saved := store.anomalies[0].Feedback != nil; saved != tc.wantSaved {
				t.Errorf("feedback saved: %v, expected %v", saved, tc.wantSaved)
			}
		})
	}
}

// Raw readings -> hourly medians -> detector -> stored anomaly, against real Postgres.
func TestAnomalyJobWithPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DB_DSN")
	if dsn == "" {
		t.Skip("TEST_DB_DSN is not set")
	}
	store, err := newPostgresStore(postgresConfig{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := runMigrations(ctx, store.SQLDB()); err != nil {
		t.Fatal(err)
	}
	const hive = "anomaly-hive"
	for _, table := range []string{"beehive_metrics", "beehive_weight_hourly", "hive_anomalies"} {
		if _, err := store.db.ExecContext(ctx, "DELETE FROM "+table+" WHERE hive_id = $1", hive); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Date(2026, 6, 20, 16, 30, 0, 0, time.UTC)
	swarmAt := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	var readings []telemetry.IoTMetricInput
	for at := now.Add(-20 * 24 * time.Hour); at.Before(now); at = at.Add(20 * time.Minute) {
		weight := 40 + 0.4*math.Sin(float64(at.Hour())/24*2*math.Pi)
		if !at.Before(swarmAt) {
			weight -= 2.5
		}
		if at.Minute() == 10 && at.Hour() == 3 {
			weight = 0 // sensor fault
		}
		readings = append(readings, telemetry.IoTMetricInput{HiveID: hive, Timestamp: at, Fields: telemetry.MetricFields{WeightKg: &weight}})
	}
	if err := store.WriteBatchBeehiveMetrics(ctx, readings); err != nil {
		t.Fatal(err)
	}

	read := func() []telemetry.AnomalyRecord {
		t.Helper()
		records, err := store.ReadAnomalies(ctx, []string{hive}, now.Add(-30*24*time.Hour), now)
		if err != nil {
			t.Fatal(err)
		}
		return records
	}
	if _, err := detectAnomalies(ctx, store, now, anomalyLookback); err != nil {
		t.Fatal(err)
	}
	records := read()
	if len(records) != 1 || records[0].Kind != "SUDDEN_LOSS" || math.Abs(records[0].ChangeValue+2.5) > 0.5 {
		t.Fatalf("expected one sudden loss of 2.5 kg, got %+v", records)
	}
	if delay := records[0].StartedAt.Sub(swarmAt); delay < 0 || delay > 2*time.Hour {
		t.Errorf("unexpected start %s", records[0].StartedAt)
	}

	// Feedback must survive the next runs, and they must not create duplicates
	feedback := "SWARM"
	if err := store.SetAnomalyFeedback(ctx, records[0].ID, &feedback); err != nil {
		t.Fatal(err)
	}
	shifted := records[0]
	shifted.StartedAt = shifted.StartedAt.Add(-3 * time.Hour)
	if err := store.SaveAnomaly(ctx, shifted); err != nil {
		t.Fatal(err)
	}
	if _, err := detectAnomalies(ctx, store, now.Add(time.Hour), anomalyRefreshAge); err != nil {
		t.Fatal(err)
	}
	again := read()
	if len(again) != 1 || again[0].ID != records[0].ID || again[0].Feedback == nil || *again[0].Feedback != feedback {
		t.Fatalf("expected the same anomaly with feedback, got %+v", again)
	}
	if missing, err := store.ReadAnomaly(ctx, -1); missing != nil || err != nil {
		t.Errorf("expected no anomaly, got %+v, %v", missing, err)
	}
}

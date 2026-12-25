package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Gratheon/telemetry-api/internal/telemetry"
)

const downURL = "http://127.0.0.1:1"

func postGraphQL(t *testing.T, handler http.Handler, query, userID string) string {
	t.Helper()
	body, err := json.Marshal(map[string]string{"query": query})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(string(body)))
	request.RemoteAddr = "127.0.0.1:5000"
	request.Header.Set("Content-Type", "application/json")
	if userID != "" {
		request.Header.Set(internalUserIDHeader, userID)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return strings.TrimSpace(response.Body.String())
}

func newHiveDataStore() *integrationStoreMock {
	value := float64Ptr(42)
	return &integrationStoreMock{
		metricPoints:      []telemetry.MetricPoint{{V: value}},
		aggregatedWeight:  []telemetry.MetricPoint{{V: value}},
		entranceMovements: []telemetry.EntranceMovementRecord{{ID: 1, BeesIn: value}},
		entranceToday:     telemetry.BeeMovementAggregate{BeesIn: value},
		populationMetrics: []telemetry.PopulationMetricRecord{{BeeCount: intPtr(42)}},
	}
}

func TestGraphQLHiveOwnership(t *testing.T) {
	swarm := newSwarmStub(t, map[string]string{"10": "1"})
	fields := map[string]string{
		"temperatureCelsius":    `temperatureCelsius(hiveId: 10) { ... on MetricFloatList { metrics { v } } ... on TelemetryError { message code } }`,
		"humidityPercent":       `humidityPercent(hiveId: 10) { ... on MetricFloatList { metrics { v } } ... on TelemetryError { message code } }`,
		"weightKg":              `weightKg(hiveId: "10") { ... on MetricFloatList { metrics { v } } ... on TelemetryError { message code } }`,
		"weightKgAggregated":    `weightKgAggregated(hiveId: "10", days: 7) { ... on MetricFloatList { metrics { v } } ... on TelemetryError { message code } }`,
		"entranceMovementToday": `entranceMovementToday(hiveId: "10", boxId: "1") { beesIn }`,
		"entranceMovement":      `entranceMovement(hiveId: "10", timeFrom: "2026-01-01T00:00:00Z", timeTo: "2026-02-01T00:00:00Z") { ... on EntranceMovementList { metrics { beesIn } } ... on TelemetryError { message code } }`,
		"populationMetrics":     `populationMetrics(hiveId: "10") { ... on PopulationMetricsList { metrics { beeCount } } ... on TelemetryError { message code } }`,
		"addMetric":             `addMetric(hiveId: "10", fields: {weightKg: 42}) { ... on AddMetricMessage { message } ... on TelemetryError { message code } }`,
		"addPopulationMetric":   `addPopulationMetric(hiveId: "10", fields: {beeCount: 42}) { ... on AddMetricMessage { message } ... on TelemetryError { message code } }`,
	}
	callers := []struct {
		name, swarmURL, userID, wantError string
	}{
		{"owner", swarm.URL, "1", ""},
		{"foreign user", swarm.URL, "2", "Hive not found"},
		{"internal service without user", swarm.URL, "", "Unauthorized: Missing user"},
		{"swarm-api is down", downURL, "1", "Internal server error"},
	}
	for field, selection := range fields {
		for _, caller := range callers {
			t.Run(field+"/"+caller.name, func(t *testing.T) {
				store := newHiveDataStore()
				operation := "query"
				isMutation := strings.HasPrefix(field, "add")
				if isMutation {
					operation = "mutation"
				}
				got := postGraphQL(t, newProdLikeHandler(config{SwarmAPIURL: caller.swarmURL}, store), operation+" { "+selection+" }", caller.userID)

				refused := caller.wantError != ""
				if refused && (!strings.Contains(got, caller.wantError) || strings.Contains(got, "42")) {
					t.Errorf("expected %q without data, got %s", caller.wantError, got)
				}
				if !refused && (strings.Contains(got, "error") || !strings.Contains(got, "42") && !strings.Contains(got, "OK")) {
					t.Errorf("expected data, got %s", got)
				}
				written := len(store.writtenMetrics)+len(store.writtenPopulations) > 0
				if written != (isMutation && !refused) {
					t.Errorf("unexpected write state %v", written)
				}
			})
		}
	}
}

// web-app asks for all hives in one operation
func TestGraphQLHiveOwnershipIsCheckedOncePerOperation(t *testing.T) {
	swarm := newSwarmStub(t, map[string]string{"10": "1", "11": "1", "20": "2"})
	var calls atomic.Int32
	counter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		swarm.Config.Handler.ServeHTTP(w, r)
	}))
	defer counter.Close()

	var query strings.Builder
	for _, id := range []string{"10", "11", "20"} {
		fmt.Fprintf(&query, `w%[1]s: weightKg(hiveId: "%[1]s") { ...metrics } t%[1]s: temperatureCelsius(hiveId: "%[1]s") { ...metrics } `, id)
	}
	got := postGraphQL(t, newProdLikeHandler(config{SwarmAPIURL: counter.URL}, newHiveDataStore()),
		"query { "+query.String()+"} fragment metrics on MetricListResult { ... on MetricFloatList { metrics { v } } ... on TelemetryError { message } }", "1")

	const data, refused = `{"metrics":[{"v":42}]}`, `{"message":"Hive not found"}`
	want := fmt.Sprintf(`{"data":{"w10":%[1]s,"t10":%[1]s,"w11":%[1]s,"t11":%[1]s,"w20":%[2]s,"t20":%[2]s}}`, data, refused)
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if calls.Load() != 1 {
		t.Errorf("expected 1 request to swarm-api, got %d", calls.Load())
	}
}

func TestRESTHiveOwnership(t *testing.T) {
	userCycle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"validateApiToken":{"id":"1"}}}`))
	}))
	defer userCycle.Close()
	swarm := newSwarmStub(t, map[string]string{"10": "1", "11": "1", "20": "2"})

	tooMany := make([]string, maxRESTHives+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprint(i + 1)
	}
	testCases := []struct {
		name, swarmURL string
		hiveIDs        []string
		wantStatus     int
		wantError      string
	}{
		{"own hive", swarm.URL, []string{"10"}, http.StatusOK, ""},
		{"own hives", swarm.URL, []string{"10", "11", "10"}, http.StatusOK, ""},
		{"foreign hive", swarm.URL, []string{"20"}, http.StatusForbidden, "Forbidden: no access to hive 20"},
		{"foreign hive in a batch", swarm.URL, []string{"10", "20"}, http.StatusForbidden, "Forbidden: no access to hive 20"},
		{"unknown hive", swarm.URL, []string{`"x"`}, http.StatusForbidden, "Forbidden: no access to hive x"},
		{"missing hive", swarm.URL, []string{"null"}, http.StatusBadRequest, "Bad Request: hiveId not provided"},
		{"too many hives", swarm.URL, tooMany, http.StatusBadRequest, "Bad Request: too many hives"},
		{"swarm-api is down", downURL, []string{"10"}, http.StatusServiceUnavailable, "Service Unavailable: cannot check hive access, retry later"},
	}
	endpoints := map[string]string{
		"/iot/v1/metrics":       `{"hiveId":%s,"fields":{"weightKg":1}}`,
		"/entrance/v1/movement": `{"hiveId":%s,"boxId":1,"beesIn":1,"beesOut":1}`,
	}
	for path, item := range endpoints {
		for _, tc := range testCases {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				items := make([]string, len(tc.hiveIDs))
				for i, id := range tc.hiveIDs {
					items[i] = fmt.Sprintf(item, id)
				}
				body := items[0]
				if len(items) > 1 {
					body = "[" + strings.Join(items, ",") + "]"
				}
				store := &integrationStoreMock{}
				request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
				request.Header.Set("Authorization", "Bearer real-token")
				response := httptest.NewRecorder()
				newProdLikeHandler(config{UserCycleURL: userCycle.URL, SwarmAPIURL: tc.swarmURL}, store).ServeHTTP(response, request)

				if response.Code != tc.wantStatus || !strings.Contains(response.Body.String(), tc.wantError) {
					t.Fatalf("expected %d %q, got %d: %s", tc.wantStatus, tc.wantError, response.Code, response.Body.String())
				}
				wantWrites := 0
				if tc.wantStatus == http.StatusOK {
					wantWrites = len(items)
				}
				if got := len(store.writtenMetrics) + len(store.writtenMovements); got != wantWrites {
					t.Errorf("expected %d writes, got %d", wantWrites, got)
				}
			})
		}
	}
}

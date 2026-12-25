package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	logger "github.com/Gratheon/log-lib-go"
)

func newProdLikeHandler(cfg config, store *integrationStoreMock) http.Handler {
	cfg.EnvironmentID = "prod"
	return newHTTPHandler(cfg, store, logger.New(logger.LoggerConfig{LogLevel: logger.LogLevelError}))
}

func TestGraphQLAccess(t *testing.T) {
	swarm := newSwarmStub(t, map[string]string{"7": "2"})
	const addMetric = `{"query":"mutation { addMetric(hiveId: \"7\", fields: {weightKg: 1}) { __typename } }"}`

	testCases := []struct {
		name       string
		remoteAddr string
		headers    map[string]string
		wantStatus int
	}{
		{"through public nginx", "127.0.0.1:5000", map[string]string{"X-Real-IP": "203.0.113.7"}, http.StatusForbidden},
		{"through public nginx with forged user", "127.0.0.1:5000", map[string]string{
			"X-Real-IP": "203.0.113.7", internalUserIDHeader: "2", routerSignatureHeader: "any",
		}, http.StatusForbidden},
		{"empty proxy header", "127.0.0.1:5000", map[string]string{"X-Real-IP": ""}, http.StatusForbidden},
		{"through another proxy", "127.0.0.1:5000", map[string]string{"X-Forwarded-For": "10.0.0.1"}, http.StatusForbidden},
		{"directly to the public port with forged user", "203.0.113.7:5000", map[string]string{internalUserIDHeader: "2"}, http.StatusForbidden},
		{"public ipv6", "[2001:db8::1]:5000", nil, http.StatusForbidden},
		{"router without user", "127.0.0.1:5000", map[string]string{routerSignatureHeader: "any"}, http.StatusUnauthorized},
		{"router with blank user", "127.0.0.1:5000", map[string]string{routerSignatureHeader: "any", internalUserIDHeader: " "}, http.StatusUnauthorized},
		{"router with user", "127.0.0.1:5000", map[string]string{routerSignatureHeader: "any", internalUserIDHeader: "2"}, http.StatusOK},
		{"alerts without user on host network", "127.0.0.1:5000", nil, http.StatusOK},
		{"internal service on ipv6 loopback", "[::1]:5000", nil, http.StatusOK},
		{"internal service on docker network", "172.18.0.5:5000", nil, http.StatusOK},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			store := &integrationStoreMock{}
			request := httptest.NewRequest(http.MethodPost, "/graphql", strings.NewReader(addMetric))
			request.RemoteAddr = tc.remoteAddr
			request.Header.Set("Content-Type", "application/json")
			for key, value := range tc.headers {
				request.Header.Set(key, value)
			}
			response := httptest.NewRecorder()
			newProdLikeHandler(config{SwarmAPIURL: swarm.URL}, store).ServeHTTP(response, request)

			if response.Code != tc.wantStatus {
				t.Fatalf("expected %d, got %d: %s", tc.wantStatus, response.Code, response.Body.String())
			}
			wantWrites := 0
			if tc.wantStatus == http.StatusOK {
				wantWrites = 1
			}
			if len(store.writtenMetrics) != wantWrites {
				t.Fatalf("expected %d writes, got %d", wantWrites, len(store.writtenMetrics))
			}
		})
	}
}

func TestGraphQLPlaygroundIsNotPublic(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/graphql", nil)
	request.RemoteAddr = "127.0.0.1:5000"
	request.Header.Set("X-Real-IP", "203.0.113.7")
	response := httptest.NewRecorder()
	newProdLikeHandler(config{}, &integrationStoreMock{}).ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", response.Code)
	}
}

func TestRESTTestToken(t *testing.T) {
	// Even a user-cycle that accepts everything must not make the test token valid in production
	userCycle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"validateApiToken":{"id":"2"}}}`))
	}))
	defer userCycle.Close()
	swarm := newSwarmStub(t, map[string]string{"7": "2"})

	testCases := []struct {
		name          string
		bypassEnabled bool
		token         string
		headers       map[string]string
		wantStatus    int
	}{
		{"test token in prod config", false, testToken, nil, http.StatusUnauthorized},
		{"test token with bypass enabled", true, testToken, nil, http.StatusOK},
		{"bypass header in prod config", false, "", map[string]string{testAuthHeader: "true"}, http.StatusUnauthorized},
		// Edge devices send metrics through the public nginx, so REST must stay reachable
		{"real token through public nginx", false, "real-token", map[string]string{"X-Real-IP": "203.0.113.7"}, http.StatusOK},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/iot/v1/metrics", strings.NewReader(`{"hiveId":7,"fields":{"weightKg":1}}`))
			if tc.token != "" {
				request.Header.Set("Authorization", "Bearer "+tc.token)
			}
			for key, value := range tc.headers {
				request.Header.Set(key, value)
			}
			response := httptest.NewRecorder()
			cfg := config{TestAuthBypassEnabled: tc.bypassEnabled, UserCycleURL: userCycle.URL, SwarmAPIURL: swarm.URL}
			newProdLikeHandler(cfg, &integrationStoreMock{}).ServeHTTP(response, request)
			if response.Code != tc.wantStatus {
				t.Fatalf("expected %d, got %d: %s", tc.wantStatus, response.Code, response.Body.String())
			}
		})
	}
}

func TestPublicNginxBlocksGraphQL(t *testing.T) {
	nginx, err := os.ReadFile("config/nginx.conf")
	if err != nil {
		t.Fatalf("read nginx.conf: %v", err)
	}
	if !strings.Contains(string(nginx), "location = /graphql {\n        return 404;") {
		t.Fatal("public vhost must not proxy /graphql")
	}
	// requireInternalCaller recognises public traffic by this header
	if !strings.Contains(string(nginx), "proxy_set_header X-Real-IP $remote_addr;") {
		t.Fatal("public vhost must set X-Real-IP")
	}
}

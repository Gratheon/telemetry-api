package main

import (
	"net"
	"net/http"
	"strings"

	"github.com/Gratheon/telemetry-api/internal/telemetry"
)

const internalUserIDHeader = "internal-userId"

// Set by the public nginx vhost (X-Real-IP) or by other reverse proxies, never by internal callers.
var proxyHeaders = []string{"X-Real-IP", "X-Forwarded-For", "Forwarded"}

// requireInternalCaller closes an endpoint for the public internet. The service listens on all host
// interfaces, so blocking the path in nginx alone is not enough.
func requireInternalCaller(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isInternalCaller(r) {
			writeTelemetryError(w, &telemetry.ServerError{Message: "Forbidden", HTTPStatus: http.StatusForbidden})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireUser refuses requests that do not name the user on whose behalf they are made.
// SECURITY: the header can be trusted only behind requireInternalCaller. graphql-router is public
// and forwards anonymous requests without it.
func requireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID := strings.TrimSpace(r.Header.Get(internalUserIDHeader))
		if userID == "" {
			writeTelemetryError(w, &telemetry.ServerError{Message: "Unauthorized: Missing user", HTTPStatus: http.StatusUnauthorized})
			return
		}
		next.ServeHTTP(w, r.WithContext(telemetry.WithUserID(r.Context(), userID)))
	})
}

func isInternalCaller(r *http.Request) bool {
	for _, header := range proxyHeaders {
		if len(r.Header.Values(header)) > 0 {
			return false
		}
	}

	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

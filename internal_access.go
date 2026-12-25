package main

import (
	"net"
	"net/http"
	"strings"

	"github.com/Gratheon/telemetry-api/internal/telemetry"
)

const (
	routerSignatureHeader = "internal-router-signature"
	internalUserIDHeader  = "internal-userId"
)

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

		// SECURITY: graphql-router is public and forwards anonymous requests without a user id.
		// The signature is not a secret and grants nothing, it only marks requests that must have a user.
		// Callers without the signature (alerts, image-splitter) are not required to send a user id yet.
		if len(r.Header.Values(routerSignatureHeader)) > 0 && strings.TrimSpace(r.Header.Get(internalUserIDHeader)) == "" {
			writeTelemetryError(w, &telemetry.ServerError{Message: "Unauthorized: Missing user", HTTPStatus: http.StatusUnauthorized})
			return
		}

		ctx := telemetry.WithUserID(r.Context(), strings.TrimSpace(r.Header.Get(internalUserIDHeader)))
		next.ServeHTTP(w, r.WithContext(ctx))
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

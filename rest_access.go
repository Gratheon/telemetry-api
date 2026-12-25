package main

import (
	"context"
	"net/http"
	"slices"
	"strings"

	logger "github.com/Gratheon/log-lib-go"
	"github.com/Gratheon/telemetry-api/internal/telemetry"
)

// The largest billing plan allows 200 hives
const maxRESTHives = 200

// requireTokenHives refuses the whole request if any of the hives does not belong to the user of the API token.
// Empty ids are left to the payload validation.
func requireTokenHives(ctx context.Context, cfg config, hives telemetry.HiveAccess, hiveIDs []string) error {
	userID, _ := ctx.Value(userIDContextKey{}).(string)
	// The test user does not exist in swarm-api
	if cfg.TestAuthBypassEnabled && userID == testUserID {
		return nil
	}

	slices.Sort(hiveIDs)
	hiveIDs = slices.DeleteFunc(slices.Compact(hiveIDs), func(id string) bool { return id == "" })
	if len(hiveIDs) == 0 {
		return nil
	}
	if len(hiveIDs) > maxRESTHives {
		return &telemetry.ServerError{Message: "Bad Request: too many hives", ErrorCode: telemetry.ErrorCodeInvalidInput, HTTPStatus: http.StatusBadRequest}
	}

	owned, err := hives.OwnedHives(ctx, userID, hiveIDs)
	if err != nil {
		logger.Error("failed to check hive ownership", map[string]interface{}{"error": err.Error(), "userId": userID})
		return &telemetry.ServerError{Message: "Service Unavailable: cannot check hive access, retry later", ErrorCode: telemetry.ErrorCodeInternal, HTTPStatus: http.StatusServiceUnavailable}
	}

	foreign := slices.DeleteFunc(hiveIDs, func(id string) bool { return slices.Contains(owned, id) })
	if len(foreign) > 0 {
		logger.Warn("refused telemetry for hives of another user", map[string]interface{}{"userId": userID, "hiveIds": foreign})
		return &telemetry.ServerError{
			Message:    "Forbidden: no access to hive " + strings.Join(foreign, ", "),
			ErrorCode:  telemetry.ErrorCodeHiveNotFound,
			HTTPStatus: http.StatusForbidden,
		}
	}
	return nil
}

package graph

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/99designs/gqlgen/graphql"
	"github.com/Gratheon/telemetry-api/internal/telemetry"
)

type hiveAccessKey struct{}

// operationHives keeps the answer of swarm-api for all hives of one GraphQL operation.
type operationHives struct {
	once    sync.Once
	checked []string
	owned   []string
	err     error
}

// HiveAccessMiddleware lets the resolvers of one operation share a single ownership check.
// WHY: web-app asks for several metrics of every hive in one operation, that would be hundreds of requests.
func HiveAccessMiddleware(ctx context.Context, next graphql.OperationHandler) graphql.ResponseHandler {
	return next(context.WithValue(ctx, hiveAccessKey{}, &operationHives{}))
}

// requireHive refuses hives that do not belong to the user of the request.
//
// SECURITY: internal services that do not name a user (alerts, image-splitter) are trusted.
// requireInternalCaller guarantees that requests of graphql-router always have a user.
func (r *Resolver) requireHive(ctx context.Context, hiveID string) error {
	userID := telemetry.UserID(ctx)
	if userID == "" {
		return nil
	}

	if hives, ok := ctx.Value(hiveAccessKey{}).(*operationHives); ok {
		hives.once.Do(func() {
			hives.checked = operationHiveIDs(ctx)
			hives.owned, hives.err = r.Hives.OwnedHives(ctx, userID, hives.checked)
		})
		if slices.Contains(hives.checked, hiveID) {
			return hiveAccessError(hiveID, hives.owned, hives.err)
		}
	}

	owned, err := r.Hives.OwnedHives(ctx, userID, []string{hiveID})
	return hiveAccessError(hiveID, owned, err)
}

func hiveAccessError(hiveID string, owned []string, err error) error {
	if err != nil {
		return err
	}
	if !slices.Contains(owned, hiveID) {
		return &telemetry.ServerError{Message: "Hive not found", ErrorCode: telemetry.ErrorCodeHiveNotFound}
	}
	return nil
}

// operationHiveIDs returns distinct hiveId arguments of all top-level fields.
func operationHiveIDs(ctx context.Context) []string {
	operation := graphql.GetOperationContext(ctx)
	var ids []string
	for _, field := range graphql.CollectFields(operation, operation.Operation.SelectionSet, []string{"Query", "Mutation"}) {
		if value := field.ArgumentMap(operation.Variables)["hiveId"]; value != nil {
			ids = append(ids, fmt.Sprint(value))
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

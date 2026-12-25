package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// swarmClient asks swarm-api, which owns hives, whether they belong to a user.
type swarmClient struct {
	url string
}

func (c swarmClient) OwnedHives(ctx context.Context, userID string, hiveIDs []string) ([]string, error) {
	// Hive ids are integers in swarm-api, others cannot exist
	valid := make([]string, 0, len(hiveIDs))
	for _, id := range hiveIDs {
		if _, err := strconv.ParseInt(id, 10, 32); err == nil {
			valid = append(valid, id)
		}
	}
	if userID == "" || len(valid) == 0 {
		return nil, nil
	}

	var params, fields strings.Builder
	variables := make(map[string]string, len(valid))
	for i, id := range valid {
		fmt.Fprintf(&params, "$h%d: ID! ", i)
		fmt.Fprintf(&fields, "h%d: hive(id: $h%d) { id } ", i, i)
		variables[fmt.Sprintf("h%d", i)] = id
	}
	payload, err := json.Marshal(map[string]interface{}{
		"query":     fmt.Sprintf("query telemetryOwnedHives(%s) { %s }", params.String(), fields.String()),
		"variables": variables,
	})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.url, "/")+"/graphql", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(internalUserIDHeader, userID)

	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("swarm-api returned HTTP %d", response.StatusCode)
	}

	var parsed struct {
		Data map[string]*struct {
			ID string `json:"id"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(response.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	if len(parsed.Errors) > 0 {
		return nil, errors.New("swarm-api: " + parsed.Errors[0].Message)
	}

	owned := make([]string, 0, len(valid))
	for i, id := range valid {
		if parsed.Data[fmt.Sprintf("h%d", i)] != nil {
			owned = append(owned, id)
		}
	}
	return owned, nil
}

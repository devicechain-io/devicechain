// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/httptransport"
)

// reportedPositionReader asks device-state for latest fixes and forwards only the verified
// caller's bearer, like device-state's own fleet membership reader in the other direction.
// device-state applies location:read and the caller's customers itself. It has no service
// credentials, cache or redirect path.
type reportedPositionReader struct {
	url  string
	http *http.Client
}

func wireReportedPositions(api *model.Api, target config.ServiceEndpoint) {
	if !target.Configured() {
		return // The read answers that positions are unavailable.
	}
	api.ReportedPositions = &reportedPositionReader{url: target.GraphQLURL(), http: &http.Client{
		Timeout:       10 * time.Second,
		Transport:     httptransport.New(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

const reportedPositionsQuery = `query BuildingReportedPositions($tokens: [String!]!) {
	latestLocations(deviceTokens: $tokens) { deviceToken latitude longitude elevation accuracy verticalAccuracy occurredTime }
}`

// previousReportedPositionsQuery is for a device-state pod that an upgrade has not replaced
// yet. It does not know the error of an elevation, so no position gets a floor.
var previousReportedPositionsQuery = strings.Replace(reportedPositionsQuery, " verticalAccuracy", "", 1)

// noVerticalAccuracy is how such a pod refuses the current query.
const noVerticalAccuracy = `Cannot query field "verticalAccuracy" on type "LatestLocation".`

var errNoVerticalAccuracy = errors.New("device-state does not know verticalAccuracy")

func (r *reportedPositionReader) ReportedPositions(ctx context.Context, tokens []string) (map[string]model.ReportedPosition, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	bearer, hasBearer := auth.BearerFromContext(ctx)
	if !ok || claims.TokenType == auth.TokenTypeService || !hasBearer || strings.TrimSpace(bearer) == "" {
		return nil, auth.ErrForbidden
	}
	found, err := r.ask(ctx, bearer, reportedPositionsQuery, tokens)
	if errors.Is(err, errNoVerticalAccuracy) {
		found, err = r.ask(ctx, bearer, previousReportedPositionsQuery, tokens)
	}
	if errors.Is(err, errNoVerticalAccuracy) {
		return nil, model.ErrReportedPositionsUnavailable
	}
	return found, err
}

func (r *reportedPositionReader) ask(ctx context.Context, bearer, query string, tokens []string) (map[string]model.ReportedPosition, error) {
	body, err := json.Marshal(map[string]any{"query": query, "variables": map[string]any{"tokens": tokens}})
	if err != nil {
		return nil, model.ErrReportedPositionsUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url, bytes.NewReader(body))
	if err != nil {
		return nil, model.ErrReportedPositionsUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := r.http.Do(req)
	if err != nil {
		return nil, model.ErrReportedPositionsUnavailable
	}
	defer resp.Body.Close()
	const maxResponse = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse || resp.StatusCode != http.StatusOK {
		return nil, model.ErrReportedPositionsUnavailable
	}
	var answer struct {
		Data struct {
			Rows []*struct {
				DeviceToken                              string
				Latitude, Longitude, Elevation, Accuracy *float64
				VerticalAccuracy                         *float64
				OccurredTime                             time.Time
			} `json:"latestLocations"`
		}
		Errors []struct {
			Message    string
			Extensions struct{ Code string }
		}
	}
	if json.Unmarshal(raw, &answer) != nil {
		return nil, model.ErrReportedPositionsUnavailable
	}
	for _, e := range answer.Errors {
		if e.Extensions.Code == "FORBIDDEN" {
			return nil, auth.ErrForbidden
		}
	}
	if len(answer.Errors) == 1 && strings.HasPrefix(answer.Errors[0].Message, noVerticalAccuracy) {
		return nil, errNoVerticalAccuracy
	}
	if len(answer.Errors) != 0 || answer.Data.Rows == nil {
		return nil, model.ErrReportedPositionsUnavailable
	}
	found := make(map[string]model.ReportedPosition, len(answer.Data.Rows))
	for _, row := range answer.Data.Rows {
		if row == nil || row.DeviceToken == "" {
			return nil, model.ErrReportedPositionsUnavailable
		}
		if _, twice := found[row.DeviceToken]; twice {
			return nil, model.ErrReportedPositionsUnavailable
		}
		found[row.DeviceToken] = model.ReportedPosition{Latitude: row.Latitude, Longitude: row.Longitude,
			Elevation: row.Elevation, Accuracy: row.Accuracy, VerticalAccuracy: row.VerticalAccuracy, OccurredAt: row.OccurredTime}
	}
	return found, nil
}

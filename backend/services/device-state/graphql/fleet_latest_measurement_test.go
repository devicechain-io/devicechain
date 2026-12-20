// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

type emptyFleetRoster struct{}

func (emptyFleetRoster) Members(context.Context, model.FleetLatestTarget) (map[string]uint64, error) {
	return map[string]uint64{}, nil
}

func TestFleetLatestMeasurementWire(t *testing.T) {
	ctx := locationTestCtx(t)
	ctx.Value(gqlcore.ContextApiKey).(*model.Api).FleetMembership = emptyFleetRoster{}
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	query := `query($target: FleetLatestMeasurementTargetInput!) {
		fleetLatestMeasurement(target: $target, name: "power", maxAgeSeconds: 60) {
			sum average min max count unit asOf coverage { visibleMembers contributing stale missing }
		}
	}`
	vars := map[string]any{"target": map[string]any{"deviceTypeToken": "sensor"}}
	require.NotEmpty(t, schema.Exec(ctx, query, "", vars).Errors, "an anonymous query must be refused")
	ctx = withAuthorities(ctx, auth.DeviceRead, auth.StateRead)
	response := schema.Exec(ctx, query, "", vars)
	require.Empty(t, response.Errors)
	var got struct {
		FleetLatestMeasurement struct {
			Sum, Average, Min, Max *float64
			Unit                   *string
			AsOf                   string
			Count                  int32
			Coverage               struct{ VisibleMembers, Contributing, Stale, Missing int32 }
		}
	}
	require.NoError(t, json.Unmarshal(response.Data, &got))
	stats := got.FleetLatestMeasurement
	_, err := time.Parse(time.RFC3339Nano, stats.AsOf)
	require.NoError(t, err)
	require.Zero(t, stats.Count)
	require.Zero(t, stats.Coverage)
	require.Nil(t, stats.Sum)
	require.Nil(t, stats.Average)
	require.Nil(t, stats.Min)
	require.Nil(t, stats.Max)
	require.Nil(t, stats.Unit)

	vars["target"] = map[string]any{"deviceTypeToken": "sensor", "customerToken": "acme"}
	response = schema.Exec(ctx, query, "", vars)
	require.Len(t, response.Errors, 1)
	require.Equal(t, "INVALID_REQUEST", response.Errors[0].Extensions["code"])
}

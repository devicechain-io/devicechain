// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

// This is the same GraphQL query MCP and dashboards use, through the real Api
// and resolver rather than a pre-hydrated resolver fixture.
func TestLatestTextStorageThroughGraphQL(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.LatestMeasurement{}, &model.LatestMeasurementText{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(context.Background(), "acme")
	ctx = context.WithValue(ctx, gqlcore.ContextApiKey, api)
	ctx = withAuthorities(ctx, auth.StateRead)
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	for _, n := range []int{0, 1, 255, 256, 257, 4095, 4096} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			text := strings.Repeat("界", n/3) + strings.Repeat("x", n%3)
			require.NoError(t, api.MergeLatestMeasurements(ctx, fmt.Sprint(n), []model.LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: time.Now()}}))
			res := schema.Exec(ctx, `query($device: String!) { latestMeasurements(deviceToken: $device) { textValue value } }`, "", map[string]any{"device": fmt.Sprint(n)})
			require.Empty(t, res.Errors)
			var got struct {
				LatestMeasurements []struct {
					TextValue *string
					Value     *float64
				}
			}
			require.NoError(t, json.Unmarshal(res.Data, &got))
			require.Len(t, got.LatestMeasurements, 1)
			require.NotNil(t, got.LatestMeasurements[0].TextValue)
			require.Equal(t, text, *got.LatestMeasurements[0].TextValue)
			require.Nil(t, got.LatestMeasurements[0].Value)
		})
	}
}

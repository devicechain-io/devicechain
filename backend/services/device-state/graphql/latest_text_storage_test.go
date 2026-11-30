// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"crypto/sha256"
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
// and resolver rather than a pre-hydrated resolver fixture. Long readings have their
// inline copies cleared first, as the contract release will leave them, so a long
// reading's textValue can only have come through sibling hydration.
func TestLatestTextStorageThroughGraphQL(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.LatestMeasurement{}, &model.LatestMeasurementText{}))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(context.Background(), "acme")
	ctx = context.WithValue(ctx, gqlcore.ContextApiKey, api)
	ctx = withAuthorities(ctx, auth.StateRead)
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	query := func(t *testing.T, device string) *string {
		t.Helper()
		res := schema.Exec(ctx, `query($device: String!) { latestMeasurements(deviceToken: $device) { textValue value } }`, "", map[string]any{"device": device})
		require.Empty(t, res.Errors)
		var got struct {
			LatestMeasurements []struct {
				TextValue *string
				Value     *float64
			}
		}
		require.NoError(t, json.Unmarshal(res.Data, &got))
		require.Len(t, got.LatestMeasurements, 1)
		require.Nil(t, got.LatestMeasurements[0].Value)
		return got.LatestMeasurements[0].TextValue
	}
	write := func(t *testing.T, device, text string) {
		t.Helper()
		require.NoError(t, api.MergeLatestMeasurements(ctx, device, []model.LatestMeasurementInput{{Name: "mode", TextValue: &text, OccurredTime: time.Now()}}))
		// Model a v1.12 contract row explicitly; v1.11 does not write siblings.
		if len(text) > 256 {
			digest := sha256.Sum256([]byte(text))
			require.NoError(t, db.WithContext(ctx).Create(&model.LatestMeasurementText{DeviceToken: device, Name: "mode", TextDigest: digest[:], TextValue: text}).Error)
		}
		cleared := db.WithContext(ctx).Model(&model.LatestMeasurement{}).Where("device_token = ? AND length(text_digest) > 0", device).
			UpdateColumn("text_value", nil)
		require.NoError(t, cleared.Error)
		var long int64
		if len(text) > 256 {
			long = 1
		}
		require.Equal(t, long, cleared.RowsAffected, "only long text has a sibling")
	}
	for _, n := range []int{0, 1, 255, 256, 257, 4095, 4096} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			text := strings.Repeat("界", n/3) + strings.Repeat("x", n%3)
			write(t, fmt.Sprint(n), text)
			got := query(t, fmt.Sprint(n))
			require.NotNil(t, got)
			require.Equal(t, text, *got)
		})
	}
	// A sibling that does not carry the main row's digest, or is missing, serves nothing:
	// never an obsolete value.
	for _, tc := range []struct {
		name    string
		corrupt func(device string) error
	}{
		{"mismatched", func(device string) error {
			stale := strings.Repeat("stale", 100)
			return db.WithContext(ctx).Model(&model.LatestMeasurementText{}).Where("device_token = ?", device).
				Updates(map[string]any{"text_value": stale, "text_digest": []byte("obsolete")}).Error
		}},
		{"missing", func(device string) error {
			return db.WithContext(ctx).Where("device_token = ?", device).Delete(&model.LatestMeasurementText{}).Error
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			device := "broken-" + tc.name
			text := strings.Repeat("y", 4096)
			write(t, device, text)
			require.Equal(t, text, *query(t, device))
			require.NoError(t, tc.corrupt(device))
			require.Nil(t, query(t, device))
		})
	}
}

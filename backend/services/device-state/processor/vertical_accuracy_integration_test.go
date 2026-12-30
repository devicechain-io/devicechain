// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"fmt"
	"testing"
	"time"

	dsgraphql "github.com/devicechain-io/dc-device-state/graphql"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
)

// previousLocationUpsert is what a pod of the previous release writes: every column it knows.
const previousLocationUpsert = `INSERT INTO "device-state".latest_locations AS t
	(tenant_id, created_at, updated_at, device_token, latitude, longitude, elevation, accuracy, speed, heading, occurred_time)
	VALUES (?, now(), now(), 'cart', 47, 8, 3, 0.5, NULL, NULL, ?)
	ON CONFLICT (tenant_id, device_token) DO UPDATE SET latitude = excluded.latitude, longitude = excluded.longitude,
	elevation = excluded.elevation, accuracy = excluded.accuracy, speed = excluded.speed, heading = excluded.heading,
	occurred_time = excluded.occurred_time, updated_at = excluded.updated_at WHERE t.occurred_time < excluded.occurred_time`

// The vertical error of a fix goes from the resolved event to the answer device-management
// reads, and never outlives its fix when a pod of the previous release writes in between.
func TestVerticalAccuracyReachesTheReadPostgres(t *testing.T) {
	sp, _, ctx := scopeFixture(t)
	sp.metrics = NewStateMetrics(deviceStateMicroservice)
	api := sp.Api.(*model.Api)
	schema := gqlcore.MustParseSchema(dsgraphql.SchemaContent, &dsgraphql.SchemaResolver{})
	at := time.Date(2026, 12, 29, 10, 0, 0, 123456789, time.UTC)
	reads := func(vertical string) {
		t.Helper()
		res := schema.Exec(asViewer(ctx), `{latestLocations(deviceTokens:["cart"]){elevation accuracy verticalAccuracy}}`, "", nil)
		require.Empty(t, res.Errors)
		require.JSONEq(t, fmt.Sprintf(`{"latestLocations":[{"elevation":3,"accuracy":0.5,"verticalAccuracy":%s}]}`, vertical), string(res.Data))
	}
	elevation := "3"
	report := func(vertical *string) {
		t.Helper()
		at = at.Add(time.Second)
		msg := locationMessage(t, "cart", at, []resolvedevent.ResolvedLocationEntry{{Latitude: str("47"), Longitude: str("8"),
			Elevation: &elevation, Accuracy: str("0.5"), VerticalAccuracy: vertical}})
		msg.Subject = scopeEventsSubj
		sp.mergeOne(context.Background(), msg)
	}

	report(str("0.25"))
	reads("0.25")
	report(nil)
	reads("null")
	report(str("0"))
	reads("0")
	report(str("0.10004"))
	reads("0.1001")
	elevation = "3.00004"
	report(str("0.1"))
	reads("0.1001")
	elevation = "3"

	at = at.Add(time.Second)
	res := api.RDB.Database.WithContext(core.WithSystemContext(ctx)).Exec(previousLocationUpsert, scopeTenant, at)
	require.NoError(t, res.Error)
	require.EqualValues(t, 1, res.RowsAffected)
	var row model.LatestLocation
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = 'cart'").First(&row).Error)
	require.True(t, row.VerticalAccuracy.Valid, "the previous release left the old error in the row")
	reads("null")
	report(str("0.4"))
	reads("0.4")
}

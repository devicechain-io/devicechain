// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func TestReadinessFloorMatchesJournalSnapshot(t *testing.T) {
	p := rdb.EvidencePlacement{Known: true, Group: 1, Generation: 2}
	incarnation := rdb.TenantIncarnation{Known: true}
	floor := control.ClaimFloor{Tenant: "acme", Group: 1, Placement: 2, Presence: control.FloorAbsent, ObservedAt: time.Now()}
	require.True(t, matchesReadinessFloor(floor, "acme", p, incarnation))
	incarnation.Epoch = time.UnixMicro(3)
	require.False(t, matchesReadinessFloor(floor, "acme", p, incarnation))
	floor.Incarnation = 3
	require.True(t, matchesReadinessFloor(floor, "acme", p, incarnation))
	require.False(t, matchesReadinessFloor(floor, "other", p, incarnation))
	floor.Placement++
	require.False(t, matchesReadinessFloor(floor, "acme", p, incarnation))
	floor.Placement--
	floor.Group++
	require.False(t, matchesReadinessFloor(floor, "acme", p, incarnation))
}

func TestDeviceRouteEvidenceReadsDurableState(t *testing.T) {
	api, ctx := configTestApi(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.AutoMigrate(&Integration{}))
	scan := func(tenant string) map[string]string {
		out := controljournal.ReadinessEvidence{Tenant: tenant}
		require.NoError(t, deviceRouteEvidence(api.RDB.DB(attributeTestTenant(tenant)), &out))
		got := map[string]string{}
		for _, r := range out.Routes {
			require.False(t, r.Excluded)
			require.NotEmpty(t, r.Subject)
			got[r.Route] = r.Subject
		}
		return got
	}
	require.Empty(t, scan("acme"))
	dev := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "base", ValueType: "STRING"}})
	setConfigAttr(t, api, ctx, AttributeScopeShared, "base", AttributeValueString, "value")
	require.NoError(t, db.Model(&Device{}).Where("id = ?", dev.ID).UpdateColumn("disabled_at", time.Now()).Error)
	require.NoError(t, db.Model(&DeviceType{}).Where("token = ?", "sensor").UpdateColumn("command_channel", CommandChannelHTTPPull).Error)
	for token, kind := range map[string]IntegrationType{"radio": IntegrationChirpStackV4, "stack": IntegrationTTSV3,
		"json": IntegrationGenericJSON, "binary": IntegrationGenericBinary} {
		// Each type on its own is a route: the webhook connector takes any of them.
		var v Integration
		v.Token, v.Type = token, string(kind)
		require.NoError(t, db.Create(&v).Error)
		require.Contains(t, scan("acme")["LORAWAN"], token+" ("+string(kind)+")")
		require.NoError(t, db.Unscoped().Delete(&v).Error)
		require.NotContains(t, scan("acme"), "LORAWAN")
	}
	for token, kind := range map[string]IntegrationType{"radio": IntegrationChirpStackV4, "json": IntegrationGenericJSON} {
		var v Integration
		v.Token, v.Type = token, string(kind)
		require.NoError(t, db.Create(&v).Error)
	}
	for _, name := range []string{"lwm2m", "sparkplug"} {
		var def CommandDefinition
		def.Token, def.CommandKey = name, name+".write"
		require.NoError(t, db.Create(&def).Error)
	}
	require.Empty(t, scan("peer"))
	got := scan("acme")
	require.Len(t, got, 7)
	require.Contains(t, got["LORAWAN"], "radio (CHIRPSTACK_V4), json (GENERIC_JSON)")
	for route, token := range map[string]string{"HTTP_PULL": "sensor", "LORAWAN": "radio", "LWM2M": "lwm2m", "SPARKPLUG": "sparkplug", "MQTT5": "dev", "OTA": "dev", "DESIRED_CONFIGURATION": "dev"} {
		require.Contains(t, got[route], token, route)
	}
	require.NoError(t, db.Model(&DeviceType{}).Where("token = ?", "sensor").UpdateColumn("command_channel", nil).Error)
	require.NotContains(t, scan("acme"), "HTTP_PULL")
	require.NoError(t, db.Migrator().DropTable(&Integration{}))
	require.Error(t, deviceRouteEvidence(db, &controljournal.ReadinessEvidence{Tenant: "acme"}))
}

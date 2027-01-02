// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func TestEdgeProfilesFrozenScopeAndProvenance(t *testing.T) {
	api, ctx := configTestApi(t)
	dev := seedConfiguredDevice(t, api, ctx, nil)
	db := api.RDB.DB(ctx)
	var profile DeviceProfile
	require.NoError(t, db.Where("token = ?", "prof").First(&profile).Error)
	v, err := api.ActiveDeviceProfileVersion(ctx, &profile)
	require.NoError(t, err)
	snap, err := parseProfileSnapshot(v.Snapshot)
	require.NoError(t, err)
	group, pin := "demo", int32(2)
	scoped := &DetectionRule{Enabled: true, EntityGroupToken: &group, EntityGroupVersion: &pin}
	scoped.Token, scoped.Definition = "scoped", snap.Rules[0].Definition
	snap.Rules = append(snap.Rules, scoped)
	enum := datatypes.JSON(`["1","2"]`)
	snap.Metrics = []*MetricDefinition{
		{MetricKey: "heat", DataType: string(MetricDouble)},
		{MetricKey: "temp_gap", DataType: string(MetricDouble), Expression: sql.NullString{Valid: true, String: "heat - 3.0"}},
		{MetricKey: "count", DataType: string(MetricInt)},
		{MetricKey: "floor", DataType: string(MetricDouble), MinValue: sql.NullFloat64{Valid: true}},
		{MetricKey: "ceiling", DataType: string(MetricDouble), MaxValue: sql.NullFloat64{Valid: true}},
		{MetricKey: "allowed", DataType: string(MetricDouble), Enum: &enum},
	}
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	require.NoError(t, db.Create(&DeviceProfileVersion{DeviceProfileId: profile.ID, Version: 2, Snapshot: raw}).Error)
	require.NoError(t, db.Model(&profile).Update("active_version", 2).Error)
	require.NoError(t, db.Model(&DetectionRule{}).Where("token = ?", "r1").Update("enabled", true).Error)

	pairs := []contract.EdgePair{{Child: dev.Token, Rule: "r1"}, {Child: dev.Token, Rule: "scoped"}, {Child: "missing", Rule: "r1"}}
	found, err := api.EdgeProfiles(ctx, pairs)
	require.NoError(t, err)
	require.Len(t, found, 1)
	p := found[dev.Token]
	require.Equal(t, "prof@2", p.ProfileVersionToken)
	require.Contains(t, p.Rules, "r1")
	require.False(t, p.Rules["r1"].Enabled)
	require.True(t, p.Rules["scoped"].Scoped && p.Rules["scoped"].Enabled)
	require.Equal(t, contract.EdgeMetric{Double: true}, p.Metrics["heat"])
	require.Equal(t, contract.EdgeMetric{Double: true, Calculated: true}, p.Metrics["temp_gap"])
	for _, name := range []string{"floor", "ceiling", "allowed"} {
		require.True(t, p.Metrics[name].Validated, name)
	}
	require.Contains(t, p.Metrics, "count")
	require.False(t, p.Metrics["count"].Double)

	other, err := api.EdgeProfiles(core.WithTenant(context.Background(), "other"), pairs)
	require.NoError(t, err)
	require.Empty(t, other)
	require.NoError(t, db.Model(&profile).Update("active_version", 1).Error)
	rolled, err := api.EdgeProfiles(ctx, pairs)
	require.NoError(t, err)
	require.Equal(t, "prof@1", rolled[dev.Token].ProfileVersionToken)
	require.NotContains(t, rolled[dev.Token].Rules, "scoped")
	require.NotContains(t, rolled[dev.Token].Metrics, "temp_gap")
}

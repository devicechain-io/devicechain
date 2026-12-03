// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Fleet state summaries on the real engine: the ten-thousand-device fixture with its hand-written
// answers, and a member limited to part of the tenant, whose scope only this engine applies.
//
//	DC_IT_PGPORT=$PORT go test -tags integration -count=1 ./model/... -run FleetState -v
package model

import (
	"context"
	"database/sql"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// TestTheTenThousandDeviceFleetStateFixtureOnPostgres: the same fixture and the same hand-written
// answers as the unit test, through the statements PostgreSQL runs: the newest-revision read, the
// snapshot join and the group walk, across more than one chunk.
func TestTheTenThousandDeviceFleetStateFixtureOnPostgres(t *testing.T) {
	r := newFleetSnapshotRig(t)
	seedFleetStateFixture(t, r.api, r.operator)
	view, err := r.api.CreateFleetTargetSnapshot(r.operator, &FleetTargetSnapshotRequest{Token: "fs-snap", GroupToken: "fs-fleet"}, "operator")
	require.NoError(t, err)
	require.Equal(t, int32(10000), view.DeviceCount)

	for name, target := range map[string]FleetStateTarget{
		"group": {GroupToken: "fs-fleet"}, "snapshot": {SnapshotToken: "fs-snap"}} {
		t.Run(name, func(t *testing.T) { requireFleetStateFixture(t, r.api, r.operator, target) })
	}
}

// 🔴 TestAScopedMemberAndFleetStateSummaries: a member limited to an access-scope group is
// counted the devices it can read NOW, through a snapshot and through the group; a target outside
// its scope is not found; another tenant reads nothing.
func TestAScopedMemberAndFleetStateSummaries(t *testing.T) {
	r := newScopeAlarmRig(t)
	r.region(t, "acme-pump", "north")
	r.region(t, "globex-pump", "north")
	dynamic, selector := "dynamic", `attr["region"] == "north"`
	_, err := r.api.CreateEntityGroup(r.operator, &EntityGroupCreateRequest{Token: "north",
		MemberType: "device", MembershipMode: &dynamic, Selector: &selector})
	require.NoError(t, err)
	_, err = r.api.PublishEntityGroup(r.operator, "north", nil, nil, "tester")
	require.NoError(t, err)
	_, err = r.api.SetEntityGroupAccessScope(r.operator, "north", true)
	require.NoError(t, err)
	_, err = r.api.CreateEntityGroup(r.operator, &EntityGroupCreateRequest{Token: "south", MemberType: "device"})
	require.NoError(t, err)

	// acme-pump applied its one revision; globex-pump has one and never reported.
	tenant := rdb.TenantScoped{TenantId: r.tenant}
	require.NoError(t, r.api.RDB.DB(r.operator).Create(&[]DeviceConfigurationRevision{
		{TenantScoped: tenant, DeviceId: r.devices["acme-pump"], Revision: 1, Document: "{}", Digest: "sha256:acme-1"},
		{TenantScoped: tenant, DeviceId: r.devices["globex-pump"], Revision: 1, Document: "{}", Digest: "sha256:globex-1"},
	}).Error)
	require.NoError(t, r.api.RDB.DB(r.operator).Create(&DeviceConfigurationState{TenantScoped: tenant, DeviceId: r.devices["acme-pump"],
		ReportedRevision: sql.NullInt64{Int64: 1, Valid: true},
		ReportedDigest:   sql.NullString{String: "sha256:acme-1", Valid: true},
		ReportedStatus:   sql.NullString{String: "APPLIED", Valid: true}}).Error)

	_, err = r.api.CreateFleetTargetSnapshot(r.operator, &FleetTargetSnapshotRequest{Token: "s1", GroupToken: "north"}, "operator")
	require.NoError(t, err)
	snapshot, group := FleetStateTarget{SnapshotToken: "s1"}, FleetStateTarget{GroupToken: "north"}
	both := map[string]int32{"IN_SYNC": 1, "NEVER_REPORTED": 1}
	acmeOnly := map[string]int32{"IN_SYNC": 1}

	north := r.member("group:north")
	for name, target := range map[string]FleetStateTarget{"snapshot": snapshot, "group": group} {
		require.Equal(t, both, fleetStateBuckets(t, r.api, r.operator, target), name)
		require.Equal(t, both, fleetStateBuckets(t, r.api, north, target), name)
		got, err := r.api.FleetStateSummary(north, target, FleetDimensionDeviceType, 0)
		require.NoError(t, err, name)
		require.Equal(t, []FleetStateBucket{{Value: "pump", Count: 2}}, got.Buckets, name)
		require.True(t, got.GroupVersion.Valid, name)
		require.Equal(t, int32(1), got.GroupVersion.Int32, name)
	}

	// Members whose scope does not name the group: another customer, another group.
	for name, outsider := range map[string]context.Context{
		"customer": r.member("customer:acme"), "other group": r.member("group:south")} {
		_, err := r.api.FleetStateSummary(outsider, snapshot, FleetDimensionConfigSync, 0)
		require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err), name)
		_, err = r.api.FleetStateSummary(outsider, group, FleetDimensionConfigSync, 0)
		require.Equal(t, string(RejectGroupNotFound), fleetSnapshotCode(t, err), name)
	}

	// 🔴 The CURRENT scope decides. globex-pump leaves the group: the snapshot still holds it and
	// the operator still counts it there; the member no longer does.
	r.region(t, "globex-pump", "south")
	require.Equal(t, both, fleetStateBuckets(t, r.api, r.operator, snapshot), "the snapshot is frozen")
	require.Equal(t, acmeOnly, fleetStateBuckets(t, r.api, north, snapshot))
	require.Equal(t, acmeOnly, fleetStateBuckets(t, r.api, r.operator, group), "a group target is the group as it is now")
	require.Equal(t, acmeOnly, fleetStateBuckets(t, r.api, north, group))
	// A member who also owns the device by its customer still counts it.
	require.Equal(t, both, fleetStateBuckets(t, r.api, r.member("group:north", "customer:globex"), snapshot))

	// 🔴 The group stops being an access scope. The member can still name the group and the
	// snapshot, and is counted no device of either: what it may be told about is the devices it
	// can read, not the devices the target holds.
	_, err = r.api.SetEntityGroupAccessScope(r.operator, "north", false)
	require.NoError(t, err)
	require.Equal(t, acmeOnly, fleetStateBuckets(t, r.api, r.operator, group))
	for name, target := range map[string]FleetStateTarget{"snapshot": snapshot, "group": group} {
		got, err := r.api.FleetStateSummary(north, target, FleetDimensionConfigSync, 0)
		require.NoError(t, err, name)
		require.Zero(t, got.DeviceCount, name)
		require.Empty(t, got.Buckets, name)
		got, err = r.api.FleetStateSummary(north, target, FleetDimensionDeviceType, 0)
		require.NoError(t, err, name)
		require.Zero(t, got.DeviceCount, name)
		require.Empty(t, got.Buckets, name)
	}

	// Another tenant, with every authority, finds neither target.
	stranger := auth.WithClaims(core.WithTenant(context.Background(), r.tenant+"-other"),
		&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: r.tenant + "-other", Authorities: []string{"*"}})
	_, err = r.api.FleetStateSummary(stranger, snapshot, FleetDimensionConfigSync, 0)
	require.Equal(t, FleetCodeSnapshotNotFound, fleetSnapshotCode(t, err))
	_, err = r.api.FleetStateSummary(stranger, group, FleetDimensionConfigSync, 0)
	require.Equal(t, string(RejectGroupNotFound), fleetSnapshotCode(t, err))
}

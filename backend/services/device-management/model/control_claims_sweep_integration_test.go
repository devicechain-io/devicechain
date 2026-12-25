// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// The scheduled pass on a real server, on the database's own clock. While a group-version hold is
// live its tenant is on every pass and a membership torn down under it is put back; once the
// hold lapses the pass marks it and lets the version go. Another tenant's lapsed claims are
// marked in the same pass, and a tenant holding only a live device hold is not visited.
func TestSweepAllExpiredControlClaimsOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	lapsing := pgGroupHold("arid", 1)
	lapsing.ExpiresAt = time.Now().Add(4 * time.Second)
	claim, err := api.PlaceControlHold(ctx, lapsing)
	require.NoError(t, err)
	_, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.True(t, enrolled, "the hold keeps the group version materialized")

	other := fmt.Sprintf("%s-other", tenant)
	otherCtx := attributeTestTenant(other)
	seedControlClaimRows(t, api, other, 2, time.Now().UTC().Add(-time.Minute))
	quiet := fmt.Sprintf("%s-quiet", tenant)
	seedControlClaimRows(t, api, quiet, 1, time.Now().UTC().Add(time.Hour))

	tenants, err := api.controlClaimSweepTenants(context.Background())
	require.NoError(t, err)
	require.Contains(t, tenants, tenant, "a live group-version hold puts its tenant on the pass")
	require.Contains(t, tenants, other)
	require.Equal(t, attributeClaimsEnabled, slices.Contains(tenants, quiet),
		"a tenant holding only a live device hold has work only where this build claims attributes")

	// Healing, under a hold that stays live: an older pod's teardown is undone by the next pass,
	// which returns nothing marked for it.
	createDynamicGroup(t, api, ctx, "humid", `attr["climate"] == "humid"`)
	_, err = api.PublishEntityGroup(ctx, "humid", nil, nil, "tester")
	require.NoError(t, err)
	long, err := api.PlaceControlHold(ctx, pgGroupHold("humid", 1))
	require.NoError(t, err)
	require.NoError(t, api.DeregisterGroupVersionForScoping(ctx, "humid", 1))
	_, enrolled = groupMaterialized(t, api, ctx, "humid", 1)
	require.False(t, enrolled)
	if err := api.SweepAllExpiredControlClaims(context.Background()); err != nil && !isPassPartial(err) {
		t.Fatal(err)
	}
	members, enrolled := groupMaterialized(t, api, ctx, "humid", 1)
	require.True(t, enrolled, "the pass did not restore a live hold's group version")
	require.Equal(t, int64(1), members)

	attributePoll(t, func() (bool, error) {
		live, err := api.ControlClaims(ctx, ControlClaimSearchCriteria{LiveOnly: true})
		return err == nil && len(live.Results) == 1, err
	})
	attributePoll(t, func() (bool, error) {
		if err := api.SweepAllExpiredControlClaims(context.Background()); err != nil && !isPassPartial(err) {
			return false, err
		}
		return unmarkedControlClaims(t, api, other) == 0 && unmarkedControlClaimsOf(t, api, ctx) == 1, nil
	})

	stored, err := api.ControlClaimByToken(ctx, claim.Token)
	require.NoError(t, err)
	require.Equal(t, ControlReleaseExpired, stored.ReleaseReason.String)
	members, enrolled = groupMaterialized(t, api, ctx, "arid", 1)
	require.Zero(t, members)
	require.False(t, enrolled, "the swept hold was the version's last reference")
	kept, err := api.ControlClaimByToken(ctx, long.Token)
	require.NoError(t, err)
	require.False(t, kept.ReleasedAt.Valid, "a live hold was marked")
	_, enrolled = groupMaterialized(t, api, ctx, "humid", 1)
	require.True(t, enrolled)
	require.Equal(t, int64(1), controlGeneration(t, api, otherCtx), "one batch marked both of the other tenant's claims")
	require.Equal(t, int64(1), unmarkedControlClaims(t, api, quiet))

	// The pass holds nothing afterwards: neither the singleton nor a claims lock.
	sys := api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	require.Zero(t, advisoryLocks(t, sys, controlClaimsKey(tenant), true))
	require.Zero(t, advisoryLocks(t, sys, controlClaimsKey(other), true))
}

// A tenant whose claims lock is held elsewhere does not stall the pass or the tenants after it:
// it is reported as not completed and met again by the next pass.
func TestSweepAllExpiredControlClaimsSkipsABusyTenantOnPostgres(t *testing.T) {
	old := controlClaimLockTimeout
	controlClaimLockTimeout = "300ms"
	t.Cleanup(func() { controlClaimLockTimeout = old })
	api, _, tenant := controlPG(t)
	busy, free := tenant+"-a-busy", tenant+"-b-free"
	seedControlClaimRows(t, api, busy, 1, time.Now().UTC().Add(-time.Minute))
	seedControlClaimRows(t, api, free, 1, time.Now().UTC().Add(-time.Minute))
	release := holdAdvisory(t, api, controlClaimsKey(busy))

	attributePoll(t, func() (bool, error) {
		_ = api.SweepAllExpiredControlClaims(context.Background())
		return unmarkedControlClaims(t, api, free) == 0, nil
	})
	require.Equal(t, int64(1), unmarkedControlClaims(t, api, busy), "a tenant whose lock was held was marked anyway")

	release()
	attributePoll(t, func() (bool, error) {
		_ = api.SweepAllExpiredControlClaims(context.Background())
		return unmarkedControlClaims(t, api, busy) == 0, nil
	})
}

func isPassPartial(err error) bool {
	return errors.Is(err, core.ErrPassPartial) || errors.Is(err, ErrControlClaimsBusy)
}

func unmarkedControlClaimsOf(t *testing.T, api *Api, ctx context.Context) int64 {
	t.Helper()
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&ControlClaim{}).Where("released_at IS NULL").Count(&n).Error)
	return n
}

// 🔴 EVERY REPLICA SCHEDULES THE PASS. Two replicas, each with its own connection pool and its
// own periodic task on a short interval, run the real pass against the same tenants at once.
// The singleton lock admits one pass at a time and the claims lock serializes a tenant's
// writes, so every lapsed claim is marked exactly once, each batch moves the generation once,
// and a held group version torn down while both run is restored once with its one member.
func TestControlClaimSweepOnTwoReplicasOnPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	peer := NewApi(newPostgresRdbManager(t))
	backlog := tenant + "-backlog"
	lapsed := 2*controlClaimSweepBatch + 3
	seedControlClaimRows(t, api, backlog, lapsed, time.Now().UTC().Add(-time.Minute))
	_, err := api.PlaceControlHold(ctx, pgGroupHold("arid", 1))
	require.NoError(t, err)
	restoredBefore := testutil.ToFloat64(controlClaimsSwept.WithLabelValues(controlClaimSweptRestored))

	for i, replica := range []*Api{api, peer} {
		ms := &core.Microservice{FunctionalArea: "device-management"}
		ms.UseMetricsRegistry(prometheus.NewRegistry())
		task := core.NewPeriodicTask(ms.FunctionalArea, fmt.Sprintf("control-claim-sweep-%d", i), 10*time.Millisecond,
			replica.SweepAllExpiredControlClaims, core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("control_claim_sweep"),
			core.WithImmediateFirstPass())
		require.NoError(t, task.Initialize(context.Background()))
		require.NoError(t, task.Start(context.Background()))
		t.Cleanup(func() { require.NoError(t, task.Stop(context.Background())) })
	}

	backlogCtx := attributeTestTenant(backlog)
	attributePoll(t, func() (bool, error) { return unmarkedControlClaimsOf(t, api, backlogCtx) == 0, nil })
	var claims []ControlClaim
	require.NoError(t, api.RDB.DB(backlogCtx).Find(&claims).Error)
	require.Len(t, claims, lapsed)
	batches := map[int64]int{}
	for _, c := range claims {
		require.Equal(t, ControlReleaseExpired, c.ReleaseReason.String)
		batches[c.ReleasedGeneration.Int64]++
	}
	require.Equal(t, int64(len(batches)), controlGeneration(t, api, backlogCtx),
		"each committed batch moves the generation once: a claim marked twice, or a batch that committed twice, moves it more")
	for generation, n := range batches {
		require.LessOrEqual(t, n, controlClaimSweepBatch, "generation %d marked more than one batch", generation)
	}

	// An older pod tears the held version down while both replicas are sweeping.
	require.NoError(t, api.DeregisterGroupVersionForScoping(ctx, "arid", 1))
	attributePoll(t, func() (bool, error) {
		restored := testutil.ToFloat64(controlClaimsSwept.WithLabelValues(controlClaimSweptRestored)) - restoredBefore
		_, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
		return restored >= 1 && enrolled, nil
	})
	members, enrolled := groupMaterialized(t, api, ctx, "arid", 1)
	require.True(t, enrolled)
	require.Equal(t, int64(1), members, "the held version was restored with duplicate or missing members")
	require.Equal(t, int64(1), unmarkedControlClaimsOf(t, api, ctx), "the live hold was marked")
}

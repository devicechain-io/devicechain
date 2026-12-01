// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBulkChangeIntentCanary(t *testing.T) {
	api, ctx := fleetFixture(t, 1)
	db := api.RDB.DB(ctx)
	other := core.WithTenant(ctx, "globex")
	// Rows written elsewhere, including a future protocol, must survive a pod restart.
	for _, dispatch := range append(append([]string{}, bulkChangeDispatches...), "DRAFT") {
		op := seedExpiryOperation(t, api, ctx, dispatch, dispatch, time.Now())
		require.NoError(t, db.Model(op).Updates(map[string]any{"initiator": "intent:one", "driver_protocol": 999}).Error)
	}
	op := seedExpiryOperation(t, api, other, "other", FleetDispatchAborted, time.Now())
	require.NoError(t, api.RDB.DB(other).Model(op).Update("initiator", "intent:two").Error)
	for _, initiator := range []string{"person@example.test", "intentional-person", "intent", "person-intent:three"} {
		op := seedExpiryOperation(t, api, ctx, initiator, FleetDispatchReady, time.Now())
		require.NoError(t, db.Model(op).Update("initiator", initiator).Error)
	}
	// Inspect each tenant separately, so a missing tenant predicate cannot double-count.
	for _, tc := range []struct {
		tenant string
		want   float64
	}{{"acme", 7}, {"globex", 1}} {
		sample := fleetGaugeSample{operations: map[string]float64{}, holds: map[string]float64{}}
		require.NoError(t, api.sampleFleetTenant(core.WithTenant(ctx, tc.tenant), &sample))
		require.Equal(t, tc.want, sample.intentInitiated, tc.tenant)
	}
	previous := bulkMetrics
	bulkMetrics = NewBulkChangeMetrics(unregisteredBulkChangeMetrics{})
	t.Cleanup(func() { bulkMetrics = previous })
	require.NoError(t, api.refreshFleetMetrics(ctx))
	require.Equal(t, 8.0, testutil.ToFloat64(bulkMetrics.intentInitiated))
	families := gatherBulkChange(t, bulkMetrics)
	for _, family := range families {
		if family.GetName() == "devicechain_devicemanagement_bulk_change_intent_initiated" {
			require.Len(t, family.Metric, 1)
			require.Empty(t, family.Metric[0].Label)
		}
	}
	// An unreadable tenant must not publish a partial zero and clear the alert. Count runs the
	// query callbacks into an *int64, so the failure lands on the canary count alone and not on
	// the dispatch aggregation after it.
	const hook = "test:intent-canary-count-failure"
	injected := errors.New("canary count unavailable")
	failTenant, failures := "", 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		_, isCount := tx.Statement.Dest.(*int64)
		tenant, _ := core.TenantFromContext(tx.Statement.Context)
		if isCount && tx.Statement.Table == "fleet_operations" && (failTenant == "" || tenant == failTenant) {
			failures++
			tx.AddError(injected)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(hook) })
	require.ErrorIs(t, api.refreshFleetMetrics(ctx), injected)
	require.Equal(t, 1, failures, "the first tenant's canary count fails and stops the refresh")
	require.Equal(t, 8.0, testutil.ToFloat64(bulkMetrics.intentInitiated))
	// A later tenant's failure must not publish the earlier tenants' partial sum either.
	require.NoError(t, db.Model(&FleetOperation{}).Where("initiator LIKE ?", "intent:%").
		Update("initiator", "person@example.test").Error)
	failTenant, failures = "globex", 0
	require.ErrorIs(t, api.refreshFleetMetrics(ctx), injected)
	require.Equal(t, 1, failures)
	require.Equal(t, 8.0, testutil.ToFloat64(bulkMetrics.intentInitiated))
	require.NoError(t, db.Callback().Query().Remove(hook))
	require.NoError(t, api.refreshFleetMetrics(ctx))
	require.Equal(t, 1.0, testutil.ToFloat64(bulkMetrics.intentInitiated))
	for _, tenant := range []string{"acme", "globex"} {
		require.NoError(t, api.RDB.DB(core.WithTenant(ctx, tenant)).Model(&FleetOperation{}).
			Where("initiator LIKE ?", "intent:%").Update("initiator", "person@example.test").Error)
	}
	require.NoError(t, api.refreshFleetMetrics(ctx))
	require.Zero(t, testutil.ToFloat64(bulkMetrics.intentInitiated), "successful refresh clears the old sample")
}

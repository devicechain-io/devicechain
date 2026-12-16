// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAgentEffectsDrainRejectsInheritedSystemAuthority(t *testing.T) {
	api := newProposalRig(t).api
	before := make(map[string][]AgentEffectOutbox)
	for _, tenant := range []string{"acme", "globex"} {
		ctx := tenantCtx(tenant)
		event := &AlarmStateChangeEvent{AlarmToken: "alarm-" + tenant, EventType: AlarmEventAcknowledged}
		require.NoError(t, queueAgentEffect(api.RDB.DB(ctx), "proposal", event))
		before[tenant] = effectRows(t, api, ctx)
		require.Len(t, before[tenant], 1)
	}
	var published []string
	api.AlarmPublisher = alarmOutboxPublisher(func(ctx context.Context, event *AlarmStateChangeEvent, id string) error {
		tenant, _ := core.TenantFromContext(ctx)
		published = append(published, tenant+"/"+event.AlarmToken)
		return nil
	})

	res, err := api.DrainAgentEffects(core.WithSystemContext(context.Background()), 10)
	require.Empty(t, published, "system authority must never reach the publisher")
	require.Error(t, err)
	require.Zero(t, res)
	for tenant, rows := range before {
		require.Equal(t, rows, effectRows(t, api, tenantCtx(tenant)), "no deletion or retry under system authority")
	}

	res, err = api.DrainAgentEffects(context.Background(), 10)
	require.NoError(t, err)
	require.Equal(t, AgentEffectsDrainResult{Tenants: 2, Published: 2, Removed: 2}, res)
	require.ElementsMatch(t, []string{"acme/alarm-acme", "globex/alarm-globex"}, published)
}

func TestFleetExpiryRejectsSystemContextBeforeDiscovery(t *testing.T) {
	api, ctx := fleetFixture(t, 0)
	other := core.WithTenant(context.Background(), "globex")
	now := time.Now().UTC().Truncate(time.Second)
	setFleetClock(t, &now)
	// An unscoped lookup by token would resolve the other tenant's lower ID first.
	foreign := seedExpiryOperation(t, api, other, "shared", FleetDispatchReady, now)
	own := seedExpiryOperation(t, api, ctx, "shared", FleetDispatchReady, now)
	require.NoError(t, api.RDB.DB(other).Model(&FleetOperationRuntime{}).
		Where("operation_id = ?", foreign.ID).Update("control_requested_at", now).Error)

	var discovered bool
	const hook = "test:expiry-discovery"
	queries := api.RDB.Database.Callback().Query()
	require.NoError(t, queries.Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]FleetOperation); ok {
			discovered = true
		}
	}))
	n, err := api.ExpireFleetOperations(core.WithSystemContext(ctx))
	require.NoError(t, queries.Remove(hook))
	require.Error(t, err)
	assert.False(t, discovered, "reject before selecting due operations")
	assert.Zero(t, n)
	for _, tc := range []struct {
		ctx    context.Context
		op     *FleetOperation
		marker sql.NullTime
	}{{other, foreign, sql.NullTime{Time: now, Valid: true}}, {ctx, own, sql.NullTime{}}} {
		got, err := api.fleetOperationByToken(tc.ctx, tc.op.Token)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, FleetDispatchReady, got.Dispatch, tc.op.TenantId)
		assert.Equal(t, tc.op.ExecutionEpoch, got.ExecutionEpoch)
		assert.Empty(t, events(t, api, tc.ctx, tc.op))
		var runtime FleetOperationRuntime
		require.NoError(t, api.RDB.DB(tc.ctx).Where("operation_id = ?", tc.op.ID).First(&runtime).Error)
		assert.Equal(t, tc.marker, runtime.ControlRequestedAt)
	}

	n, err = api.ExpireFleetOperations(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, []string{fleetEventExpire}, events(t, api, ctx, own))
	require.Empty(t, events(t, api, other, foreign))
}

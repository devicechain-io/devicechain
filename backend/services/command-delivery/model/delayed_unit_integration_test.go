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
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type delayedUnits struct {
	resolvedTarget
	units   map[string]unitswap.ResolvedUnit
	refused string
	err     error
	before  func()
}

func (v *delayedUnits) ValidateUnitEnqueueBatch(_ context.Context, tokens []string, _ string, _ []byte) ([]BatchDeviceRefusal, map[string]unitswap.ResolvedUnit, error) {
	if v.err != nil {
		return nil, nil, v.err
	}
	if v.before != nil {
		v.before()
	}
	units := make(map[string]unitswap.ResolvedUnit, len(tokens))
	var refusals []BatchDeviceRefusal
	for _, token := range tokens {
		units[token] = v.units[token]
		if token == v.refused {
			refusals = append(refusals, BatchDeviceRefusal{DeviceToken: token, Code: "DEVICE_DISABLED"})
		}
	}
	return refusals, units, nil
}

func swapDelayedUnit(t *testing.T, api *Api, v *delayedUnits, token string) {
	t.Helper()
	unit := v.units[token]
	owner := unitswap.Owner{Store: api.RDB, CloseWork: func(*gorm.DB, unitswap.Binding) error { return nil }}
	ctx := core.WithTenant(t.Context(), unit.Tenant)
	b := unitswap.Binding{Tenant: unit.Tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: unit.DeviceID, Expected: unit.Generation, Next: unit.Generation + 1, Operation: uuid.NewString()}
	_, err := owner.Close(ctx, b)
	require.NoError(t, err)
	unit.Generation = b.Next
	_, err = owner.Release(ctx, b, b.Next)
	require.NoError(t, err)
	v.units[token] = unit
}

func TestCampaignFrozenUnitSurvivesRestartPostgres(t *testing.T) {
	database := fmt.Sprintf("dcx6campaign%d", time.Now().UnixNano())
	api := reopenPostgresApi(t, database, len(Migrations))
	ctx := tenantCtx()
	v := &delayedUnits{units: map[string]unitswap.ResolvedUnit{
		"swap": {Tenant: "acme", DeviceID: 4}, "peer": {Tenant: "acme", DeviceID: 7},
	}}
	groups := &pagingResolver{members: []string{"swap", "peer"}}
	api.Replacement, api.GroupTargetResolver = v, groups
	setClock(api, at("2026-06-01T00:00:00Z"))
	c, err := api.CreateCampaign(ctx, cronRequest("nightly", "0 20 * * *"))
	require.NoError(t, err)
	tick(t, api, at("2026-06-21T22:00:00Z"), "plan")
	paused := at("2026-06-22T00:00:10Z")
	campaignDispatchHook = func() { v.err = errors.New("paused before writing the batch") }
	t.Cleanup(func() { campaignDispatchHook = nil })
	setClock(api, paused)
	require.ErrorContains(t, api.TickCampaigns(ctx, paused, "paused"), "validation is unavailable")
	campaignDispatchHook, v.err = nil, nil
	claim := elementOf(t, api, c.Token, "swap")
	require.Equal(t, string(ElementClaimed), claim.Status)
	originalToken := claim.BatchToken
	require.True(t, originalToken.Valid)
	swapDelayedUnit(t, api, v, "swap")
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())

	api = reopenPostgresApi(t, database, len(Migrations))
	api.Replacement, api.GroupTargetResolver = v, groups
	tick(t, api, paused.Add(campaignClaimStale+time.Second), "restart")
	swapped, peer := elementOf(t, api, c.Token, "swap"), elementOf(t, api, c.Token, "peer")
	require.Equal(t, string(ElementSkipped), swapped.Status)
	require.Equal(t, string(RejectDeviceReplaced), swapped.Reason.String)
	require.Equal(t, originalToken, swapped.BatchToken)
	require.Equal(t, originalToken, peer.BatchToken)
	require.Equal(t, string(ElementDispatched), peer.Status)
	require.Zero(t, commandsFor(t, api, "swap"))
	require.Equal(t, 1, commandsFor(t, api, "peer"))
	_, err = api.RetryCommandBatch(ctx, &CommandBatchRetryRequest{Token: "retry-swap", Of: originalToken.String, DeviceTokens: []string{"swap"}})
	require.Error(t, err)
	require.Zero(t, commandsFor(t, api, "swap"))
}

func TestRetryFrozenChildAndReplayPostgres(t *testing.T) {
	database := fmt.Sprintf("dcx6retry%d", time.Now().UnixNano())
	api := reopenPostgresApi(t, database, len(Migrations))
	ctx := tenantCtx()
	v := &delayedUnits{units: map[string]unitswap.ResolvedUnit{
		"swap": {Tenant: "acme", DeviceID: 4}, "peer": {Tenant: "acme", DeviceID: 7},
	}}
	api.Replacement = v
	batch, err := api.CreateCommandBatch(ctx, batchRequest("original", []string{"swap", "peer"}))
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("batch_id = ?", batch.ID).
		Updates(map[string]any{"status": CommandFailed, "outcome": OutcomeRejected}).Error)
	kept := &CommandBatchRetryRequest{Token: "before-swap", Of: batch.Token, DeviceTokens: []string{"peer"}}
	retry, err := api.RetryCommandBatch(ctx, kept)
	require.NoError(t, err)
	require.Equal(t, 1, retry.Accepted)
	swapDelayedUnit(t, api, v, "swap")
	swapDelayedUnit(t, api, v, "peer")
	_, err = api.RetryCommandBatch(ctx, &CommandBatchRetryRequest{Token: "new-retry", Of: batch.Token, DeviceTokens: []string{"swap"}})
	require.ErrorIs(t, err, unitswap.ErrBlocked)
	returned, err := api.RetryCommandBatch(ctx, kept)
	require.NoError(t, err)
	require.Equal(t, retry.ID, returned.ID)
	var child Command
	require.NoError(t, api.RDB.DB(ctx).Where("batch_id = ?", returned.ID).Take(&child).Error)
	var binding CommandUnit
	require.NoError(t, api.RDB.DB(ctx).Where("command_id = ?", child.ID).Take(&binding).Error)
	require.True(t, binding.UnitGeneration.Valid)
	require.Zero(t, binding.UnitGeneration.Int64)
	require.Equal(t, 1, commandsFor(t, api, "swap"))
}

func TestRetryRefusalOnlyNeedsFreshCommandPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dcx6refusal")
	ctx := tenantCtx()
	v := &delayedUnits{refused: "refused", units: map[string]unitswap.ResolvedUnit{
		"refused": {Tenant: "acme", DeviceID: 4},
	}}
	api.Replacement = v
	request := batchRequest("original", []string{"refused"})
	request.AllowPartial = true
	batch, err := api.CreateCommandBatch(ctx, request)
	require.NoError(t, err)
	require.Zero(t, batch.Accepted)
	v.refused = ""
	_, err = api.RetryCommandBatch(ctx, &CommandBatchRetryRequest{Token: "retry", Of: batch.Token, DeviceTokens: []string{"refused"}})
	var rejected *BatchRejected
	require.ErrorAs(t, err, &rejected)
	require.Equal(t, RejectRetryNotEligible, rejected.Code)
	require.Zero(t, commandsFor(t, api, "refused"))
	fresh, err := api.CreateCommandBatch(ctx, batchRequest("fresh", []string{"refused"}))
	require.NoError(t, err)
	require.Equal(t, 1, fresh.Accepted)
}

func TestRetryRechecksChildBindingPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dcx6recheck")
	ctx := tenantCtx()
	v := &delayedUnits{units: map[string]unitswap.ResolvedUnit{"one": {Tenant: "acme", DeviceID: 4}}}
	api.Replacement = v
	batch, err := api.CreateCommandBatch(ctx, batchRequest("original", []string{"one"}))
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	var child Command
	require.NoError(t, db.Where("batch_id = ?", batch.ID).Take(&child).Error)
	require.NoError(t, db.Model(&child).Updates(map[string]any{"status": CommandFailed, "outcome": OutcomeRejected}).Error)
	v.before = func() {
		// Invalidate the original between the cheap eligibility read and the batch lock.
		require.NoError(t, db.Where("command_id = ?", child.ID).Delete(&CommandUnit{}).Error)
	}
	_, err = api.RetryCommandBatch(ctx, &CommandBatchRetryRequest{Token: "retry", Of: batch.Token, DeviceTokens: []string{"one"}})
	var rejected *BatchRejected
	require.ErrorAs(t, err, &rejected)
	require.Equal(t, RejectRetryNotEligible, rejected.Code)
	require.Equal(t, 1, commandsFor(t, api, "one"))
}

func TestCampaignUnknownTargetOffPostgres(t *testing.T) {
	database := fmt.Sprintf("dcx6unknown%d", time.Now().UnixNano())
	before := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270420000401" })
	require.Positive(t, before)
	api := reopenPostgresApi(t, database, before)
	groups := &pagingResolver{members: []string{"legacy"}}
	api.GroupTargetResolver = groups
	setClock(api, at("2026-06-01T00:00:00Z"))
	c, err := api.CreateCampaign(tenantCtx(), cronRequest("legacy", "0 20 * * *"))
	require.NoError(t, err)
	// This plan is written before either column exists, using the ordinary INSERT shape.
	tick(t, api, at("2026-06-21T22:00:00Z"), "old-plan")
	api = reopenPostgresApi(t, database, len(Migrations))
	require.NoError(t, Migrations[before].Migrate(api.RDB.DB(core.WithSystemContext(t.Context()))))
	api.GroupTargetResolver = groups
	tick(t, api, at("2026-06-22T00:00:30Z"), "off-restart")
	e := elementOf(t, api, c.Token, "legacy")
	require.False(t, e.PlannedDeviceID.Valid)
	require.False(t, e.PlannedUnitGeneration.Valid)
	require.Equal(t, string(ElementDispatched), e.Status)
	require.Equal(t, 1, commandsFor(t, api, "legacy"))
}

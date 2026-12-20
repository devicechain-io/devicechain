// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestShadowStageClosesBeforeDrain(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	cmd := enqueueFor(t, api, ctx, "shadow", "pump")
	db := api.RDB.DB(ctx)
	for _, row := range []any{&commandRelease{}, &commandIdentity{}, &controljournal.Policy{}} {
		require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(row).Error)
	}
	op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
	op.Action = controljournal.ReceiptHandoffsClear
	op.Subject = op.Boot.PodUID
	_, err := api.ApplyControlOperation(ctx, op)
	require.Error(t, err, "no stage")
	// Drop the fixture's reservation participant. This SHADOW claim goes
	// through the real policy SQL, including the last check before publish.
	ctx = core.WithTenant(t.Context(), "acme")
	claim, first, err := api.EnterShadowSend(ctx)
	require.NoError(t, err)
	nonce, won, err := api.MarkSent(claim, cmd.ID)
	require.NoError(t, err)
	require.True(t, won)
	require.NoError(t, api.CheckDispatchHandoff(ctx, cmd, nonce))
	_, second, err := api.EnterShadowSend(ctx)
	require.NoError(t, err)
	stage := op
	stage.Action, stage.Subject = controljournal.ReceiptStaged, controljournal.StoreSubject
	_, err = api.ApplyControlOperation(ctx, stage)
	require.NoError(t, err, "the stage must commit with sends open")
	require.ErrorIs(t, api.CheckDispatchHandoff(ctx, cmd, nonce), errControlDeferred)
	require.NoError(t, db.Model(&Command{}).Where("id = ?", cmd.ID).UpdateColumn("status", CommandTimeout.String()).Error)
	_, _, err = api.EnterShadowSend(ctx)
	require.ErrorIs(t, err, errControlDeferred)
	_, other, err := api.EnterShadowSend(core.WithTenant(ctx, "another"))
	require.NoError(t, err)
	defer other()
	second()
	_, err = api.ApplyControlOperation(ctx, op)
	require.ErrorContains(t, err, api.shadow.boot)
	ack := stage
	ack.Action, ack.DeviceErasureEpoch = controljournal.ReceiptAck, new(int64)
	_, err = api.ApplyControlOperation(ctx, ack)
	require.ErrorContains(t, err, api.shadow.boot)
	first()
	_, err = api.ApplyControlOperation(ctx, op)
	require.NoError(t, err)
	_, _, err = api.EnterShadowSend(ctx)
	require.ErrorIs(t, err, errControlDeferred, "zero must stay closed")
	op.RequestID = "different"
	_, err = api.ApplyControlOperation(ctx, op)
	require.ErrorIs(t, err, errControlDeferred)
}

func TestLostShadowBootNeverExpires(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(ctx)
	_, leave, err := api.EnterShadowSend(ctx)
	require.NoError(t, err)
	require.NoError(t, db.Model(&shadowBoot{}).Where("tenant_id = ?", "acme").
		UpdateColumn("created_at", time.Now().AddDate(-10, 0, 0)).Error)
	replacement := NewApi(api.RDB)
	require.NotEqual(t, api.shadow.boot, replacement.shadow.boot)
	_, finish, err := replacement.EnterShadowSend(ctx)
	require.NoError(t, err)
	finish()
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 18, Revision: 4}
	require.NoError(t, db.Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
	require.NoError(t, replacement.StopShadowSends(ctx))
	for range 2 {
		_, clear, err := replacement.CommandGrantsClear(ctx, stamp)
		require.False(t, clear)
		require.ErrorContains(t, err, api.shadow.boot)
	}
	// A partition heals. Only the original boot can observe its own zero.
	leave()
	require.NoError(t, api.StopShadowSends(ctx))
	_, clear, err := replacement.CommandGrantsClear(ctx, stamp)
	require.NoError(t, err)
	require.True(t, clear)
}

func TestShadowHandoffsWithdrawOnlyAnsweringBoot(t *testing.T) {
	first, ctx := commandActivationFixture(t)
	second := NewApi(first.RDB)
	second.commandBoundary = first.commandBoundary
	for _, api := range []*Api{first, second} {
		_, leave, err := api.EnterShadowSend(ctx)
		require.NoError(t, err)
		leave()
	}
	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	op.Action = controljournal.ReceiptStaged
	_, err := first.ApplyControlOperation(ctx, op)
	require.NoError(t, err)
	grants := op
	grants.Action = controljournal.ReceiptGrantsClear
	op.Action, op.Subject = controljournal.ReceiptHandoffsClear, op.Boot.PodUID
	for range 2 {
		_, err = first.ApplyControlOperation(ctx, op)
		require.NoError(t, err, "a peer must not block a local receipt")
		_, err = first.ApplyControlOperation(ctx, grants)
		require.ErrorContains(t, err, second.shadow.boot)
	}
	op.Subject, op.Boot.PodUID = "second", "second"
	_, err = second.ApplyControlOperation(ctx, op)
	require.NoError(t, err)
	_, err = first.ApplyControlOperation(ctx, grants)
	require.NoError(t, err)
}

func TestShadowLostClaimKeepsRegistration(t *testing.T) {
	api, _ := commandActivationFixture(t)
	ctx := core.WithTenant(t.Context(), "acme")
	api.commandBoundary = nil
	db := api.RDB.DB(ctx)
	var registrations, claims int
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:registrations", func(tx *gorm.DB) {
		if tx.Statement.Table == "command_shadow_boots" {
			registrations++
		}
	}))
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:claims", func(tx *gorm.DB) {
		if tx.Statement.Table == "commands" {
			claims++
		}
	}))
	lose := func() error {
		claim, leave, err := api.EnterShadowSend(ctx)
		require.NoError(t, err)
		defer leave()
		_, won, err := api.MarkSent(claim, 123)
		require.False(t, won)
		return err
	}
	for range 3 {
		require.NoError(t, lose())
	}
	require.Equal(t, 1, registrations, "ordinary contention must not repeat registration")
	require.Equal(t, 3, claims)
	require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&shadowBoot{}).Error)
	require.NoError(t, lose())
	require.Equal(t, 2, registrations)
	require.Equal(t, 5, claims, "repair must retry exactly once")
	require.NoError(t, db.Where("tenant_id = ?", "acme").Delete(&shadowBoot{}).Error)
	require.NoError(t, db.Create(&controljournal.ActivationStage{TenantId: "acme", PreparedEpoch: 18, PreparedRevision: 4}).Error)
	require.ErrorIs(t, lose(), errControlDeferred)
	require.Equal(t, 2, registrations)
	require.Equal(t, 6, claims, "a stage must prevent the repair and retry")
}

func TestShadowCleanupBudget(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	_, leave, err := api.EnterShadowSend(ctx)
	require.NoError(t, err)
	leave()
	var bounded bool
	require.NoError(t, api.RDB.DB(ctx).Callback().Delete().Before("gorm:delete").Register("test:cleanup", func(tx *gorm.DB) {
		deadline, ok := tx.Statement.Context.Deadline()
		bounded = ok && time.Until(deadline) <= time.Second
	}))
	require.NoError(t, api.StopShadowSends(ctx))
	require.True(t, bounded)
}

func TestShadowBootMigrationReplay(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Migrator().DropTable(&shadowBoot{}))
	m := NewShadowHandoffsSchema()
	require.NoError(t, m.Migrate(db))
	_, leave, err := api.EnterShadowSend(ctx)
	require.NoError(t, err)
	defer leave()
	require.NoError(t, m.Migrate(db))
	require.ErrorContains(t, shadowClear(db, "acme"), api.shadow.boot)
}

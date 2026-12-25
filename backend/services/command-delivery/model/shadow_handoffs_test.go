// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package model

import (
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func registerTestBoot(t *testing.T, api *Api, pod, release string) controljournal.ShadowBoot {
	t.Helper()
	b, _ := registerQualifiedBoot(t, api, pod, release)
	return b
}

func registerQualifiedBoot(t *testing.T, api *Api, pod, release string) (controljournal.ShadowBoot, *ownerqual.Owner) {
	t.Helper()
	t.Setenv("DC_POD_UID", pod+"-uid")
	t.Setenv("DC_POD_NAME", pod)
	t.Setenv("DC_NODE_NAME", "node")
	t.Setenv("DC_COMMAND_RELEASE", release)
	t.Setenv("DC_OWNER_POD_NAME", "")
	ms := &core.Microservice{StartTime: time.Now()}
	boot := commandOwnerFixture(control.ModeShadow, time.Now().UTC()).Boot
	boot.PodName, boot.PodUID, boot.Release = pod, pod+"-uid", release
	o := ownerqual.New(t, boot)
	process := o.OwnerProcess
	require.NoError(t, api.RegisterShadowBoot(t.Context(), ms, process))
	require.Error(t, api.RegisterShadowBoot(t.Context(), ms, process), "a second registration must not undo the first")
	require.Equal(t, process.KeyID(), api.shadow.boot.BootID)
	return api.shadow.boot, o
}

func TestShadowAdmissionRequiresCommittedBoot(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Migrator().DropTable(&shadowBoot{}))
	t.Setenv("DC_POD_UID", "cd-uid") // an enforcing stop ends this pod's attempts
	ms := &core.Microservice{StartTime: time.Now()}
	process := controljournal.NewOwner(ms, controljournal.CommandDelivery)
	register := func() error { return api.RegisterShadowBoot(ctx, ms, process) }
	closed := func() {
		_, _, err := api.EnterShadowSend(ctx)
		require.Error(t, err)
	}
	require.Error(t, register(), "missing migration")
	closed()
	migration := NewShadowHandoffsSchema()
	require.NoError(t, migration.Migrate(db))
	seen := false
	require.NoError(t, db.Callback().Create().After("gorm:create").Before("gorm:commit_or_rollback_transaction").Register("test:before_commit", func(tx *gorm.DB) {
		if tx.Statement.Table == "command_shadow_boots" {
			seen = true
			closed()
		}
	}))
	require.NoError(t, register())
	require.True(t, seen)
	require.NoError(t, migration.Migrate(db))
	boots, err := api.shadowBoots(ctx)
	require.NoError(t, err)
	require.Equal(t, []controljournal.ShadowBoot{api.shadow.boot}, boots)
	_, leave, err := api.EnterShadowSend(ctx)
	require.NoError(t, err)
	leave()
	require.NoError(t, api.StopShadowSends(ctx))
	_, _, err = api.EnterShadowSend(ctx)
	require.Error(t, err)
}

func TestShadowRegistrationLostAnswer(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	ms := &core.Microservice{StartTime: time.Now()}
	fail := true
	require.NoError(t, api.RDB.Database.Callback().Create().After("gorm:commit_or_rollback_transaction").Register("test:lost_answer", func(tx *gorm.DB) {
		if fail && tx.Statement.Table == "command_shadow_boots" {
			require.NoError(t, tx.Error)
			fail = false // the undo uses another connection
			_ = tx.AddError(errors.New("connection reset"))
		}
	}))
	register := func() error {
		return api.RegisterShadowBoot(ctx, ms, controljournal.NewOwner(ms, controljournal.CommandDelivery))
	}
	require.ErrorContains(t, register(), "connection reset")
	_, _, err := api.EnterShadowSend(ctx)
	require.Error(t, err)
	boots, err := api.shadowBoots(ctx)
	require.NoError(t, err)
	require.Empty(t, boots)
	require.NoError(t, register(), "the next start recovers without help")
}

func TestShadowStageAndBootCoverage(t *testing.T) {
	first, ctx := commandActivationFixture(t)
	second := NewApi(first.RDB)
	second.commandBoundary = first.commandBoundary
	a, oa := registerQualifiedBoot(t, first, "a", "v2-build-1")
	b, ob := registerQualifiedBoot(t, second, "b", "v2-build-2")
	var rows []shadowBoot
	require.NoError(t, first.RDB.DB(ctx).Order("pod_name").Find(&rows).Error)
	require.Len(t, rows, 2)
	for i, row := range rows {
		require.Equal(t, []string{"v2-build-1", "v2-build-2"}[i], row.Release)
		require.Equal(t, "node", row.NodeName)
		require.Equal(t, row.BootID, row.ProcessKeyID)
		require.False(t, row.StartedAt.IsZero())
	}
	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	op.Action = controljournal.ReceiptWritersIdle
	registered := map[string]*ownerqual.Owner{a.BootID: oa, b.BootID: ob}
	handoff := func(api *Api, boot controljournal.ShadowBoot) error {
		r := op
		r.Action, r.Subject = controljournal.ReceiptHandoffsClear, boot.BootID
		bound := registered[boot.BootID].Bind(t, ctx, &r)
		_, err := api.ApplyControlOperation(bound, registered[boot.BootID].Open(t, r))
		return err
	}
	bound := oa.Bind(t, ctx, &op)
	_, err := first.RegisteredShadowBoots(bound, oa.Open(t, op))
	require.Error(t, err)
	require.Error(t, handoff(second, b))
	_, leave, err := second.EnterShadowSend(ctx)
	require.NoError(t, err)
	_, other, err := first.EnterShadowSend(core.WithTenant(ctx, "other"))
	require.NoError(t, err)
	defer other()
	stage := op
	stage.Action = controljournal.ReceiptStaged
	_, err = first.ApplyControlOperation(bound, oa.Open(t, stage))
	require.NoError(t, err)
	_, err = first.RegisteredShadowBoots(ctx, oa.Open(t, op))
	require.Error(t, err, "staged tenant without an authenticated placement")
	unsigned := oa.Open(t, op)
	unsigned.Continuity = nil
	_, err = first.RegisteredShadowBoots(bound, unsigned)
	require.Error(t, err, "missing statement")
	boots, err := first.RegisteredShadowBoots(bound, oa.Open(t, op))
	require.NoError(t, err)
	require.ElementsMatch(t, []controljournal.ShadowBoot{a, b}, boots)
	require.NoError(t, handoff(first, a))
	require.ErrorContains(t, handoff(second, b), b.BootID)
	leave()
	require.NoError(t, handoff(second, b))
	grants := op
	grants.Action = controljournal.ReceiptGrantsClear
	grants.ClearedBoots = []string{a.BootID}
	_, err = first.ApplyControlOperation(bound, oa.Open(t, grants))
	require.ErrorContains(t, err, b.BootID)
	grants.ClearedBoots = append(grants.ClearedBoots, b.BootID)
	_, err = first.ApplyControlOperation(bound, oa.Open(t, grants))
	require.NoError(t, err)
	restart := NewApi(first.RDB)
	restart.commandBoundary = first.commandBoundary
	newBoot, on := registerQualifiedBoot(t, restart, "b", "v2-build-2")
	registered[newBoot.BootID] = on
	require.NotEqual(t, b.BootID, newBoot.BootID)
	_, err = first.ApplyControlOperation(bound, oa.Open(t, grants))
	require.ErrorContains(t, err, newBoot.BootID, "the store must recheck the enumerated set")
	require.ErrorContains(t, handoff(restart, b), b.BootID)
	require.NoError(t, handoff(restart, newBoot))
	grants.ClearedBoots[1] = newBoot.BootID
	_, err = first.ApplyControlOperation(bound, oa.Open(t, grants))
	require.ErrorContains(t, err, b.BootID, "a crashed predecessor still blocks")
	require.NoError(t, second.StopShadowSends(ctx))
	boots, err = first.shadowBoots(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []controljournal.ShadowBoot{a, newBoot}, boots, "a boot removes only its own row")
	_, err = first.ApplyControlOperation(bound, oa.Open(t, grants))
	require.NoError(t, err)
}

func TestShadowUnprovableSendRetainsBoot(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	b, process := registerQualifiedBoot(t, api, "publisher", "v2")
	claim, leave, err := api.EnterShadowSend(ctx)
	require.NoError(t, err)
	ShadowPublishFailed(claim, messaging.PublishBarrier{})
	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	op.Action = controljournal.ReceiptStaged
	ctx = process.Bind(t, ctx, &op)
	_, err = api.ApplyControlOperation(ctx, process.Open(t, op))
	require.NoError(t, err)
	op.Boot.PodName, op.Boot.PodUID, op.Boot.KeyID = b.PodName, b.PodUID, b.BootID
	op.Action, op.Subject = controljournal.ReceiptHandoffsClear, b.BootID
	_, err = api.ApplyControlOperation(ctx, process.Open(t, op))
	require.ErrorContains(t, err, b.BootID)
	require.ErrorContains(t, err, "Restarting pod publisher stops the sender but keeps this record")
	leave()
	_, err = api.ApplyControlOperation(ctx, process.Open(t, op))
	require.ErrorContains(t, err, "Restarting pod publisher stops the sender but keeps this record")
	require.Error(t, api.StopShadowSends(ctx))
	boots, err := api.shadowBoots(ctx)
	require.NoError(t, err)
	require.Equal(t, []controljournal.ShadowBoot{b}, boots)
}

func TestShadowCleanupBudget(t *testing.T) {
	api, ctx := commandActivationFixture(t)
	registerTestBoot(t, api, "cd", "v2")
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

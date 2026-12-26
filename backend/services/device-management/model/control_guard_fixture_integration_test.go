// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimsV20DMFirstPrepareContentionAndPurge(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	forceClaimsWriter(t, tenant)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, protocolTx(t, writer, true, func(tx *gorm.DB) error {
		out := tx.Exec(`UPDATE "device-management".entity_attributes SET value='old' WHERE tenant_id=? AND scope='SHARED'`, tenant)
		require.Positive(t, out.RowsAffected)
		return out.Error
	}))
	prepare := db.Begin()
	defer prepare.Rollback()
	var acquired bool
	for _, who := range []string{tenant, tenant + "-peer"} {
		require.NoError(t, prepare.Raw("SELECT pg_try_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))", who).Scan(&acquired).Error)
		require.Equal(t, who != tenant, acquired)
	}
	closeRoutesForTest(t, api, ctx)
	op := ownerFixture(ctx, 17, 3, control.ModeEnforce)
	err := ownerStep(api, ctx, controljournal.ReceiptStaged, op)
	require.Equal(t, "55P03", rdb.SQLState(err))
	require.NoError(t, writer.Rollback().Error)
	require.NoError(t, prepare.Rollback().Error)
	err = ownerStep(api, ctx, controljournal.ReceiptStaged, op)
	require.NoError(t, err)
	sys := core.WithSystemContext(ctx)
	db = api.RDB.DB(sys)
	require.Equal(t, "DCC01", rdb.SQLState(protocolTx(t, db, true, func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT set_config('devicechain.control_write',?,true)", "17:3:"+tenant).Error; err != nil {
			return err
		}
		return tx.Exec(`UPDATE "device-management".entity_attributes SET tenant_id='other' WHERE tenant_id=? AND scope='SHARED'`, tenant).Error
	})))
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	epoch, err := controlClaimNow(db)
	require.NoError(t, err)
	_, err = tenantpurge.PlantFence(sys, db, plan, tenant, epoch, epoch, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, tenant, epoch, nil)
	require.NoError(t, err)
	completed, err := controlClaimNow(db)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(sys, db, plan, tenant, completed, nil))
	err = ownerStep(api, ctx, controljournal.ReceiptStaged, op)
	require.ErrorIs(t, err, errControlDeferred)
	// A new UM incarnation and the actual local erasure epoch must work
	// even when the recreated tenant reuses the old request and epoch.
	erased := epoch.UnixMicro()
	op.Incarnation++
	owner := ownerqual.New(t, op.Boot)
	api.PlacementMirror = owner.Mirror
	discovered, err := owner.Probe(t, api, ctx, op.ActivationProof)
	require.NoError(t, err)
	require.Equal(t, erased, discovered)
	var stages int64
	require.NoError(t, db.Model(&controljournal.ActivationStage{}).Where("tenant_id = ?", tenant).Count(&stages).Error)
	require.Zero(t, stages)
	op.ErasureEpoch = &erased
	closeRoutesForTest(t, api, ctx)
	err = ownerStep(api, ctx, controljournal.ReceiptStaged, op)
	require.NoError(t, err)
}

// Every step of a served operation is dated and judged by the database, and refuses
// without the guard. The database's clock is three seconds ahead of this process.
func TestClaimsV20DMApplyControlOperationPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	forceClaimsWriter(t, tenant)
	db := api.RDB.DB(core.WithSystemContext(ctx))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec(`CREATE SCHEMA IF NOT EXISTS skew;
		CREATE OR REPLACE FUNCTION skew.clock_timestamp() RETURNS timestamptz LANGUAGE sql VOLATILE AS
		$fn$SELECT pg_catalog.clock_timestamp() + interval '3 seconds'$fn$;
		SET search_path = skew, "device-management", pg_catalog`).Error)
	now := time.Now().UTC().Truncate(time.Microsecond)
	const guard = `ALTER TABLE "device-management".entity_attributes %s TRIGGER dc_enforce_attr_protocol`
	for _, target := range []control.Mode{control.ModeEnforce, control.ModeShadow} {
		closeRoutesForTest(t, api, ctx)
		op := ownerFixture(ctx, 18, 4, target)
		if target == control.ModeShadow {
			op = ownerFixture(ctx, 19, 5, target)
		}
		apply := func(kind controljournal.ReceiptKind) error {
			r := op
			r.Action = kind
			if kind == controljournal.ReceiptReleased {
				r.Release = ownerRelease(op.ActivationProof, "issuer")
			}
			at, err := ownerqual.Apply(t, api, ctx, r)
			if err == nil {
				require.True(t, at.After(now.Add(2*time.Second)), "%s was dated by this pod: %s", kind, at)
			}
			return err
		}
		// The deadline is still ahead on this pod, already past in the database.
		op.Deadline = time.Now().UTC().Truncate(time.Microsecond).Add(time.Second)
		require.ErrorIs(t, apply(controljournal.ReceiptStaged), errControlDeferred, "past its deadline")
		op.Deadline = now.Add(10 * time.Minute)
		for _, kind := range []controljournal.ReceiptKind{controljournal.ReceiptStaged, controljournal.ReceiptWritersIdle, controljournal.ReceiptAck, controljournal.ReceiptReleased} {
			require.NoError(t, db.Exec(fmt.Sprintf(guard, "DISABLE")).Error)
			require.Error(t, apply(kind), "%s %s without the write guard", target, kind)
			require.NoError(t, db.Exec(fmt.Sprintf(guard, "ENABLE ALWAYS")).Error)
			for range 2 {
				require.NoError(t, apply(kind), "%s %s", target, kind)
			}
		}
		releaseForTest(t, api, ctx, op)
		require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			active, err := api.attributeActivation(tx, api.RDB.EvidencePlacementOf(ctx))
			require.Equal(t, target == control.ModeEnforce, active.Verified)
			return err
		}))
	}
}

func TestClaimsV20DMRecoveryPostgres(t *testing.T) {
	api, ctx, tenant := controlPG(t)
	forceClaimsWriter(t, tenant)
	op := ownerFixture(ctx, 17, 3, control.ModeEnforce)
	sys := core.WithSystemContext(ctx)
	db := api.RDB.DB(sys)

	closeRoutesForTest(t, api, ctx)
	owner := ownerqual.New(t, op.Boot)
	api.PlacementMirror = owner.Mirror
	_, probeErr := owner.Probe(t, api, ctx, op.ActivationProof)
	require.NoError(t, probeErr)
	blocker := db.Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	require.NoError(t, blocker.Exec("SELECT pg_advisory_xact_lock(hashtextextended('dm:control:' || ?, 0))", tenant).Error)
	probeErr = owner.WaitForExpiry(t, api, ctx, op.ActivationProof, func() { waitForLockWait(t, db) }, func() error { return blocker.Rollback().Error })
	require.ErrorIs(t, probeErr, errControlDeferred)

	for range 2 {
		require.NoError(t, schema.NewControlRecoverySchema().Migrate(db))
	}
	// A lost marker can be replayed, a changed catalog cannot.
	tx := db.Begin()
	require.NoError(t, tx.Exec(`ALTER TABLE "device-management".control_activation_undo ALTER COLUMN previous DROP NOT NULL`).Error)
	require.Error(t, schema.CheckControlRecovery(tx))
	require.NoError(t, tx.Rollback().Error)
	for _, kind := range []controljournal.ReceiptKind{controljournal.ReceiptStaged, controljournal.ReceiptAck, controljournal.ReceiptReleased} {
		require.NoError(t, recoveryStep(t, api, ctx, op, kind))
	}
	op.Epoch++
	op.Revision++
	op.RequestID = "cancel"
	op.Target = control.ModeShadow
	require.NoError(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	abort := abortRequest(t, op, "change")
	for range 2 {
		_, err := ownerqual.Apply(t, api, ctx, abort)
		require.NoError(t, err)
	}
	require.Error(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	op.Epoch++
	op.RequestID = "hold"
	exerciseDeliveryHold(t, api, ctx, op)
	op.PlacementEpoch++
	op.Epoch += 2
	op.Revision += 2
	op.RequestID = "erased"
	require.NoError(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	now := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(sys, db, plan, tenant, now, now, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, tenant, now, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(sys, db, plan, tenant, now, nil))
	for _, row := range []any{&controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{}} {
		var n int64
		require.NoError(t, db.Model(row).Where("tenant_id = ?", tenant).Count(&n).Error)
		require.Zero(t, n)
	}
	_, err = ownerqual.Apply(t, api, ctx, abortRequest(t, op, "late"))
	require.Error(t, err)
	op.Incarnation++
	*op.ErasureEpoch = now.UnixMicro()
	require.NoError(t, recoveryStep(t, api, ctx, op, controljournal.ReceiptStaged))
	_, err = ownerqual.Apply(t, api, ctx, abortRequest(t, op, "new"))
	require.NoError(t, err)
}

// releasingOwner is the real owner. Only OTA, which cannot be closed yet, is excused.
type releasingOwner struct{ *Api }

func (o releasingOwner) CheckRelease(ctx context.Context) error {
	return ownerqual.ExceptOpen(o.Api.CheckRelease(ctx), "OTA")
}

func TestClaimsV20DMOwnerTLS(t *testing.T) {
	api, ctx, tenant, sys, _ := routeExclusionPG(t)
	forceClaimsWriter(t, tenant)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	closeJournalAtCleanup(t, api.ControlJournal)
	op := ownerFixture(ctx, 18, 4, control.ModeEnforce)
	api.OwnerTransport = ownerqual.WireOwner(t, &op, releasingOwner{api})
	api.PlacementMirror = api.OwnerTransport.Mirror
	routes := []string{RouteHTTPPull, RouteMQTT5, RouteDesiredConfiguration}
	for _, route := range routes {
		_, err := api.CloseDeviceRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
	}
	require.NoError(t, sys.Exec(`UPDATE "device-management".control_route_exclusions SET closing_at = closing_at - interval '1 hour' WHERE tenant_id = ?`, tenant).Error)
	for _, route := range routes {
		_, err := api.SettleDeviceRoute(ctx, route)
		require.NoError(t, err)
	}
	ownerqual.CheckTLS(t, op, api.OwnerTransport, api.RDB.DB(ctx))
}

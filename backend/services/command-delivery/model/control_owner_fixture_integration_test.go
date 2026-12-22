// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimsV20CDCrashReplayAndPurge(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimsowner")
	sys := core.WithSystemContext(t.Context())
	db := api.RDB.DB(sys)
	require.NoError(t, db.Exec(`TRUNCATE command_shadow_publishers, command_shadow_boots, command_dispatch_gates, command_dispatch_reservations, control_handoff_receipts, control_activation_identities, control_activation_releases,
		control_activation_stages, control_admission_policies, purged_tenants`).Error)
	for _, tenant := range []string{"active", "peer"} {
		ctx := core.WithTenant(t.Context(), tenant)
		op := commandOperation{DMErasureEpoch: new(int64), Binding: controljournal.ActivationBinding{TenantId: tenant, Incarnation: 1, ErasureEpoch: new(int64),
			Epoch: 17, Revision: 3, Target: control.ModeEnforce, RequestID: "activate"}, Deadline: time.Now().Add(time.Minute)}
		for _, phase := range []controljournal.OwnerState{controljournal.OwnerPrepared, controljournal.OwnerCommitted, controljournal.OwnerReleased} {
			op.Phase = phase
			if phase == controljournal.OwnerReleased {
				op.Authorization = []byte("authorized")
			}
			for range 2 {
				_, err := api.applyCommandOperation(ctx, op)
				require.NoError(t, err)
			}
		}
	}
	registerTestBoot(t, api, "cd", "v2")
	active := core.WithTenant(t.Context(), "active")
	claim, leave, err := api.EnterShadowSend(active)
	require.NoError(t, err)
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, "active", time.Now().UTC(), nil)
	require.NoError(t, err)
	var exempt bool
	for _, e := range plan.OfClass(tenantpurge.ClassExempt) {
		if e.Table.Schema == "command-delivery" && e.Table.Name == "command_shadow_boots" {
			exempt = true
		}
	}
	require.True(t, exempt)
	require.ErrorContains(t, api.shadowClear(sys, nil), api.shadow.boot.BootID)
	require.Same(t, claim.Value(shadowClaimKey{}), api.shadow.count("active"))
	require.Error(t, api.StopShadowSends(sys))
	leave()
	require.NoError(t, api.StopShadowSends(sys))
	for _, row := range []any{&commandIdentity{}, &commandRelease{}, &dispatchGate{}} {
		var tenants []string
		require.NoError(t, db.Model(row).Pluck("tenant_id", &tenants).Error)
		require.Equal(t, []string{"peer"}, tenants)
	}
}

// skewDatabaseClock makes every unqualified clock_timestamp() of this process three seconds fast.
// A step that read the pod's clock instead would show it.
func skewDatabaseClock(t *testing.T, db *gorm.DB) {
	t.Helper()
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec(`CREATE SCHEMA IF NOT EXISTS skew;
		CREATE OR REPLACE FUNCTION skew.clock_timestamp() RETURNS timestamptz LANGUAGE sql VOLATILE AS
		$fn$SELECT pg_catalog.clock_timestamp() + interval '3 seconds'$fn$;
		SET search_path = skew, "command-delivery", pg_catalog`).Error)
}

func TestClaimsV20CDApplyControlOperationPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimsserved")
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	ctx := core.WithTenant(t.Context(), "acme")
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec(`TRUNCATE command_dispatch_gates, command_dispatch_reservations, control_handoff_receipts, control_activation_identities,
		control_activation_releases, control_activation_stages, control_admission_policies, purged_tenants`).Error)
	skewDatabaseClock(t, db)
	const withoutGuard = `ALTER TABLE "command-delivery".commands DISABLE TRIGGER dc_enforce_dispatch_control_v2`
	now := time.Now().UTC().Truncate(time.Microsecond)
	// The tenant was purged according to the database but not yet according to this pod.
	purged := now.Add(-time.Hour)
	require.NoError(t, db.Exec("INSERT INTO purged_tenants VALUES ('acme', ?, ?, ?)", purged, purged, now.Add(time.Second)).Error)
	for _, target := range []control.Mode{control.ModeEnforce, control.ModeShadow} {
		op := commandOwnerFixture(target, now)
		op.Deadline = now.Add(10 * time.Minute)
		*op.ErasureEpoch = purged.UnixMicro()
		if target == control.ModeEnforce {
			o := ownerqual.New(t, op.Boot)
			api.PlacementMirror = o.Mirror
			floor, err := o.Probe(t, api, ctx, op.ActivationProof)
			require.NoError(t, err)
			require.Equal(t, purged.UnixMicro(), floor)
			require.NoError(t, db.Exec(withoutGuard).Error)
			_, err = o.Probe(t, api, ctx, op.ActivationProof)
			require.Error(t, err)
			require.NoError(t, db.Exec(`ALTER TABLE "command-delivery".commands ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control_v2`).Error)
		}
		if target == control.ModeShadow {
			op.Epoch, op.Revision, op.RequestID = 19, 5, "return"
		}
		apply := func(kind controljournal.ReceiptKind) error {
			r := op
			r.Action = kind
			if kind == controljournal.ReceiptAck || kind == controljournal.ReceiptReleased {
				r.DeviceErasureEpoch = new(int64)
			}
			if kind == controljournal.ReceiptReleased {
				r.Release = commandReleaseFor(t, op.ActivationProof)
			}
			at, err := ownerqual.Apply(t, api, ctx, r)
			if err == nil {
				require.True(t, at.After(now.Add(2*time.Second)), "%s was dated by this pod: %s", kind, at)
			}
			return err
		}
		for _, kind := range []controljournal.ReceiptKind{controljournal.ReceiptStaged, controljournal.ReceiptWritersIdle, controljournal.ReceiptGrantsClear,
			controljournal.ReceiptAck, controljournal.ReceiptReleased} {
			// One second is still to come for this pod and over for the database.
			op.Deadline = time.Now().UTC().Truncate(time.Microsecond).Add(time.Second)
			require.ErrorIs(t, apply(kind), errControlDeferred, "%s %s after its deadline", target, kind)
			op.Deadline = now.Add(10 * time.Minute)
			for range 2 {
				require.NoError(t, apply(kind), "%s %s", target, kind)
			}
			require.NoError(t, db.Exec(withoutGuard).Error)
			require.Error(t, apply(kind), "%s %s without the dispatch guard", target, kind)
			require.NoError(t, db.Exec(`ALTER TABLE "command-delivery".commands ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control_v2`).Error)
			if kind != controljournal.ReceiptGrantsClear {
				continue
			}
			// The guard goes after the check and before the read-back, whose rollback restores it.
			reads := 0
			query := api.RDB.Database.Callback().Query()
			require.NoError(t, query.Before("gorm:query").Register("test:guard_gone", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*commandIdentity); ok {
					if reads++; reads == 2 {
						require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Exec(withoutGuard).Error)
					}
				}
			}))
			require.ErrorIs(t, apply(kind), errControlDeferred, "%s read back without the dispatch guard", target)
			require.Equal(t, 2, reads)
			require.NoError(t, query.Remove("test:guard_gone"))
			require.NoError(t, apply(kind))
		}
		active, err := api.commandActivation(api.RDB.DB(ctx))
		require.NoError(t, err)
		require.Equal(t, target == control.ModeEnforce, active.Verified)
	}
}

func TestClaimsV20CDRecoveryPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimsrecovery")
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	tenant := "acme"
	ctx := core.WithTenant(t.Context(), tenant)
	op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
	sys := core.WithSystemContext(ctx)
	db := api.RDB.DB(sys)
	require.NoError(t, db.Exec(`TRUNCATE command_dispatch_gates,command_dispatch_reservations,control_handoff_receipts,
 control_activation_identities,control_activation_releases,control_activation_stages,control_activation_undo,
 control_activation_aborts,control_delivery_holds,control_admission_policies,purged_tenants`).Error)

	owner := ownerqual.New(t, op.Boot)
	api.PlacementMirror = owner.Mirror
	_, probeErr := owner.Probe(t, api, ctx, op.ActivationProof)
	require.NoError(t, probeErr)
	blocker := db.Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	require.NoError(t, blocker.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 20270405000106))", tenant).Error)
	probeErr = owner.WaitForExpiry(t, api, ctx, op.ActivationProof, func() { waitForLockWaiters(t, db, 1) }, func() error { return blocker.Rollback().Error })
	require.ErrorIs(t, probeErr, errControlDeferred)

	for range 2 {
		require.NoError(t, NewControlRecoverySchema().Migrate(db))
	}
	// A lost marker can be replayed, a changed catalog cannot.
	tx := db.Begin()
	require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".control_activation_undo ALTER COLUMN previous DROP NOT NULL`).Error)
	require.Error(t, CheckControlRecovery(tx))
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

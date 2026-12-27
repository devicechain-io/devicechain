// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
		releaseOpForTest(t, api, op)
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

func TestClaimsV20CDCreationCleanPostgres(t *testing.T) {
	api, ctx, _ := historyPostgres(t, "dcclaimscreation")
	db, key := api.RDB.DB(ctx), historyKey(t, api, ctx)
	checkAdapters(t, db, key, true, false)
	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	op.Action, op.CreationChallenge = controljournal.ReceiptCreationClean, "initial"
	owner := ownerqual.New(t, op.Boot)
	api.PlacementMirror = owner.Mirror
	bound := owner.Bind(t, ctx, &op)
	_, err := api.ApplyControlOperation(bound, op)
	require.ErrorIs(t, err, errControlDeferred, "an unsigned birth cannot initialize history")
	for _, challenge := range []string{"initial", "retry"} {
		op.CreationChallenge = challenge
		raw, err := op.Encode()
		require.NoError(t, err)
		request := owner.Sign(t, controljournal.PurposeActivationBinding, raw)
		reply, err := api.AnswerControlOperation(t.Context(), owner.OwnerProcess, request)
		require.NoError(t, err)
		_, err = op.VerifyReceipt(request, reply, controljournal.CollectorKeys{Live: owner.Live}, time.Now())
		require.NoError(t, err)
		requireCleanHistory(t, db, key)
		// A birth closes nothing: a tenant that never enforces keeps its routes.
		for _, route := range []string{RouteMarkCommandSent, RouteConfirmCommandDispatch} {
			require.False(t, routeEvidence(t, api, ctx)[route].Excluded, route)
		}
	}
	peer := core.WithTenant(t.Context(), "historical")
	for _, route := range []string{RouteMarkCommandSent, RouteConfirmCommandDispatch} {
		_, err := api.CloseCommandRoute(peer, route, "ops", "retire")
		require.NoError(t, err)
		_, err = api.SettleCommandRoute(peer, route)
		require.NoError(t, err)
	}
	checkAdapters(t, api.RDB.DB(peer), historyKey(t, api, peer), true, false)
}

func requireCleanHistory(t *testing.T, db *gorm.DB, key dispatchTenantEpoch) {
	t.Helper()
	state, err := externalHistoryState(db, key)
	require.NoError(t, err)
	require.Equal(t, externalClean, state)
}

// A legacy grant already in flight must be visible to a birth, by its own route lock.
func TestClaimsV20CDCreationLosesToConcurrentGrantPostgres(t *testing.T) {
	api, ctx, sys := historyPostgres(t, "dcclaimscreationrace")
	db, key := api.RDB.DB(ctx), historyKey(t, api, ctx)
	grant := db.Begin()
	defer grant.Rollback()
	var generation int64
	require.NoError(t, fenceLegacyRoute(grant, RouteMarkCommandSent, &generation))
	capture := dispatchCapture{placement: key.placement, incarnation: &rdb.TenantIncarnation{Known: true}}
	require.NoError(t, api.recordExternalGrant(grant, &capture))

	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	op.Action, op.CreationChallenge = controljournal.ReceiptCreationClean, "birth"
	owner := ownerqual.New(t, op.Boot)
	api.PlacementMirror = owner.Mirror
	owner.Bind(t, ctx, &op)
	raw, err := op.Encode()
	require.NoError(t, err)
	request := owner.Sign(t, controljournal.PurposeActivationBinding, raw)
	result := make(chan error, 1)
	go func() {
		_, err := api.AnswerControlOperation(t.Context(), owner.OwnerProcess, request)
		result <- err
	}()
	waitForWaiterUnlessReturned(t, sys, result, "birth behind a legacy grant")
	require.NoError(t, grant.Commit().Error)
	require.NoError(t, <-result, "a birth that lost the race still succeeds")
	checkExposure(t, db, 1) // and does not write over the exposure
	checkAdapters(t, db, key, true, false)
}

// A grant whose key cannot be known leaves no row to find. An empty history reads as
// never exposed, so the grant must leave an UNKNOWN row that no birth can overwrite.
func TestClaimsV20CDGrantWithoutAKeyBlocksABirth(t *testing.T) {
	api, ctx, _ := historyPostgres(t, "dcclaimsgrantnokey")
	db, key := api.RDB.DB(ctx), historyKey(t, api, ctx)
	grant := db.Begin()
	var generation int64
	require.NoError(t, fenceLegacyRoute(grant, RouteMarkCommandSent, &generation))
	require.NoError(t, api.recordExternalGrant(grant, &dispatchCapture{placement: key.placement}))
	require.NoError(t, grant.Commit().Error)
	var rows []externalRouteHistory
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, externalUnknown, rows[0].State)

	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	op.Action, op.CreationChallenge = controljournal.ReceiptCreationClean, "birth"
	owner := ownerqual.New(t, op.Boot)
	api.PlacementMirror = owner.Mirror
	owner.Bind(t, ctx, &op)
	raw, err := op.Encode()
	require.NoError(t, err)
	_, err = api.AnswerControlOperation(t.Context(), owner.OwnerProcess, owner.Sign(t, controljournal.PurposeActivationBinding, raw))
	require.NoError(t, err)
	require.NoError(t, db.Find(&rows).Error)
	require.Equal(t, externalUnknown, rows[0].State, "a birth does not write over it")
	checkAdapters(t, db, key, true, false)
}

// On one database the physical placement generation is always 0 while the signed statement
// carries the placement table's. CheckPlacement accepts that pair, so a birth must too.
func TestClaimsV20CDCreationAcceptsThePlacementTableGeneration(t *testing.T) {
	api, ctx, _ := historyPostgres(t, "dcclaimscreationgen")
	db, key := api.RDB.DB(ctx), historyKey(t, api, ctx)
	require.Zero(t, key.placement.Generation)
	op := commandOwnerFixture(control.ModeShadow, time.Now().UTC().Truncate(time.Microsecond))
	op.Action, op.CreationChallenge, op.PlacementEpoch = controljournal.ReceiptCreationClean, "birth", 3
	owner := ownerqual.New(t, op.Boot)
	owner.Table.Generation = 3
	api.PlacementMirror = owner.Mirror
	owner.Bind(t, ctx, &op)
	raw, err := op.Encode()
	require.NoError(t, err)
	request := owner.Sign(t, controljournal.PurposeActivationBinding, raw)
	reply, err := api.AnswerControlOperation(t.Context(), owner.OwnerProcess, request)
	require.NoError(t, err)
	_, err = op.VerifyReceipt(request, reply, controljournal.CollectorKeys{Live: owner.Live}, time.Now())
	require.NoError(t, err)
	requireCleanHistory(t, db, key)
}

// releasingOwner is the real owner. Only the adapter routes, which this build cannot prove
// clear, are excused.
type releasingOwner struct{ *Api }

func (o releasingOwner) CheckRelease(ctx context.Context) error {
	return ownerqual.ExceptOpen(o.Api.CheckRelease(ctx), "LORAWAN LWM2M SPARKPLUG")
}

func TestClaimsV20CDOwnerTLS(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimsownertls")
	enableRouteExclusion(t, true)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	closeJournalAtCleanup(t, api.ControlJournal)
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec(`TRUNCATE command_shadow_publishers, command_shadow_boots, control_activation_identities, control_activation_stages, control_activation_undo, control_delivery_holds, control_route_exclusions, control_http_pull_exclusions, control_activation_releases, control_admission_policies, purged_tenants`).Error)
	op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC())
	api.OwnerTransport = ownerqual.WireOwner(t, &op, releasingOwner{api})
	api.PlacementMirror = api.OwnerTransport.Mirror
	ctx := core.WithTenant(t.Context(), op.TenantId)
	routes := []string{RouteMarkCommandSent, RouteConfirmCommandDispatch, RouteHTTPPull}
	for _, route := range routes {
		_, err := api.CloseCommandRoute(ctx, route, "ops", "retire")
		require.NoError(t, err)
	}
	for _, route := range routes {
		_, err := api.SettleCommandRoute(ctx, route)
		require.NoError(t, err)
	}
	registered := registerTestBoot(t, api, "publisher", "v2")
	ownerqual.CheckTLS(t, op, api.OwnerTransport, db, registered)
}

// Waiting commands without a verdict do not hold up the switch, and none of them can be sent
// afterwards on the strength of that. A SENT command holds it up whatever its verdict is.
func TestClaimsV20CDSwitchWithWaitingCommandsPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dcclaimswaiting")
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionContinue
	}
	ctx := core.WithTenant(t.Context(), "acme")
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec(`TRUNCATE commands, command_control_verdicts, command_control_floors, command_dispatch_gates, command_dispatch_reservations,
		control_handoff_receipts, control_activation_identities, control_activation_releases, control_activation_stages, control_activation_undo,
		control_activation_aborts, control_delivery_holds, control_admission_policies, purged_tenants CASCADE`).Error)
	var waiting []*Command
	for _, status := range []CommandStatus{CommandHeld, CommandQueued, CommandParked} {
		waiting = append(waiting, pgCommand(t, api, ctx, "waiting-"+status.String(), "pump", status, time.Time{}, time.Time{}, ""))
	}
	// The database has the last word on every claim, whatever the caller checked.
	send := func(cmd *Command) (rows int64) {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			require.NoError(t, tx.Exec(`SELECT set_config('dc.dispatch_nonce', 'n', true)`).Error)
			res := tx.Exec(`UPDATE commands SET status = 'SENT', dispatch_nonce = 'n' WHERE id = ?`, cmd.ID)
			rows = res.RowsAffected
			return res.Error
		}))
		return rows
	}
	sent := pgCommand(t, api, ctx, "sent", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	require.EqualValues(t, 1, send(sent), "SHADOW")

	now := time.Now().UTC().Truncate(time.Microsecond)
	op := commandOwnerFixture(control.ModeEnforce, now)
	op.Deadline = now.Add(time.Minute)
	o := ownerqual.New(t, op.Boot)
	api.PlacementMirror = o.Mirror
	_, err := o.Probe(t, api, ctx, op.ActivationProof)
	require.NoError(t, err)
	apply := func(kind controljournal.ReceiptKind) error {
		r := op
		r.Action = kind
		if kind == controljournal.ReceiptAck || kind == controljournal.ReceiptReleased {
			r.DeviceErasureEpoch = new(int64)
		}
		if kind == controljournal.ReceiptReleased {
			r.Release = commandReleaseFor(t, op.ActivationProof)
		}
		_, err := ownerqual.Apply(t, api, ctx, r)
		return err
	}
	require.NoError(t, apply(controljournal.ReceiptStaged))
	require.NoError(t, apply(controljournal.ReceiptWritersIdle))
	require.ErrorIs(t, apply(controljournal.ReceiptGrantsClear), errControlDeferred, "a SENT command is open")
	require.ErrorIs(t, apply(controljournal.ReceiptAck), errControlDeferred, "committed over a SENT command")
	require.NoError(t, db.Model(&Command{}).Where("id = ?", sent.ID).UpdateColumn("status", CommandTimeout.String()).Error)
	for _, kind := range []controljournal.ReceiptKind{controljournal.ReceiptGrantsClear, controljournal.ReceiptAck, controljournal.ReceiptReleased} {
		require.NoError(t, apply(kind), "%s", kind)
	}

	var verdicts int64
	require.NoError(t, db.Model(&commandControlVerdict{}).Count(&verdicts).Error)
	require.Zero(t, verdicts)
	for _, cmd := range waiting {
		require.Zero(t, send(cmd), "%s without a verdict", cmd.Status)
	}
}

// An enforcing tenant's command reaches a real broker exactly once and ends SENT, through the
// dispatcher's own reservation, candidate query and publish. The release is installed in the
// transport, so the claim takes the released placement as it does in production. A woken command
// and one of a batch take the same claim. The adapter route is refused by it, not by a failed read.
func TestClaimsV20CDEnforcedSendPostgres(t *testing.T) {
	for name, seed := range map[string]func(*testing.T, *Api, context.Context) error{
		"queued": func(*testing.T, *Api, context.Context) error { return nil },
		"held, then woken": func(_ *testing.T, api *Api, ctx context.Context) error {
			if err := api.RDB.DB(ctx).Model(&Command{}).Where("token = ?", "mqtt").UpdateColumn("status", CommandHeld.String()).Error; err != nil {
				return err
			}
			_, err := api.ReleaseHeldForDevice(ctx, "pump")
			return err
		},
		"held": func(_ *testing.T, api *Api, ctx context.Context) error {
			return api.RDB.DB(ctx).Model(&Command{}).Where("token = ?", "mqtt").UpdateColumn("status", CommandHeld.String()).Error
		},
		"batch": func(t *testing.T, api *Api, ctx context.Context) error {
			batch := &CommandBatch{Name: "reboot", OriginClass: sql.NullString{String: string(control.ClassManual), Valid: true}}
			batch.Token = "batch"
			require.NoError(t, api.RDB.DB(ctx).Create(batch).Error)
			return api.RDB.DB(ctx).Model(&Command{}).Where("token = ?", "mqtt").UpdateColumn("batch_id", batch.ID).Error
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := enforcedDispatchPG(t, seed)
			_, sent, err := f.API.MarkSentByToken(f.ctx, "mqtt")
			require.ErrorIs(t, err, errControlDeferred)
			require.False(t, sent)
			exerciseLiveSend(t, f, f.request.Body, liveSends["acknowledged"])
		})
	}
}

// enforcedDispatchPG is one QUEUED command of a tenant that enforces, on the real API boundary.
func enforcedDispatchPG(t *testing.T, seed func(*testing.T, *Api, context.Context) error) *dispatchFixture {
	t.Helper()
	// newDispatchFixture replaces the boundary and has no transport, so build on the real API.
	api := newPostgresApiOn(t, "dcdispatchenforced")
	ctx := as(tenantCtx(), personClaims())
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec(`TRUNCATE commands, command_batches, command_dispatch_gates, command_dispatch_reservations, control_handoff_receipts,
		command_control_verdicts, command_control_floors, control_activation_identities, control_activation_releases,
		control_activation_stages, control_activation_undo, control_activation_aborts, control_delivery_holds, control_admission_policies, purged_tenants CASCADE`).Error)
	f := &dispatchFixture{ctx: ctx, db: api.RDB.DB(ctx), gate: dispatchGate{TenantId: "acme", Incarnation: 1, Epoch: 17, Revision: 3, Sequence: 1, State: handoff.GateOpen}}
	f.DispatchStore = &DispatchStore{API: api, Authority: f, Primary: f}
	pgCommand(t, api, ctx, "mqtt", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	require.NoError(t, seed(t, api, ctx))
	require.NoError(t, sys.Exec(`INSERT INTO control_admission_policies VALUES ('acme','ENFORCE','ENFORCE',3,now(),17)`).Error)
	installReleasedCommandOwner(t, f.db, 17, 3)
	require.NoError(t, f.db.Create(&f.gate).Error)
	op := commandOwnerFixture(control.ModeEnforce, time.Now().UTC().Truncate(time.Microsecond))
	op.Epoch, op.Revision, op.RequestID = 17, 3, "17"
	_, release := ownerqual.Owned(t, f.ctx, f.API, &op)
	f.API.OwnerTransport = release()
	f.API.PlacementMirror = f.API.OwnerTransport.Mirror
	f.request.Certificate.Producer = handoff.Producer{Workload: "command-delivery", BootID: "holder"}
	f.request.ValidUntil = time.Now().Add(time.Minute)
	f.request.Body = handoff.ReserveRequest{Binding: f.gate.binding(uuid.NewString()), CommandToken: "mqtt", Transport: handoff.MQTT, Site: handoff.SiteMQTT}
	return f
}

// overtakenPrimary stores a later look after each of its first reads: another send's at the floor,
// or the verdict worker's at the command. With hold, every later read finds a hold.
type overtakenPrimary struct {
	*dispatchFixture
	t          *testing.T
	times      int
	generation int64
	verdict    bool
	hold       bool
}

func (p *overtakenPrimary) ReadDispatch(ctx context.Context, r handoff.ReserveRequest, c Command) (DispatchObservation, error) {
	out, err := p.dispatchFixture.ReadDispatch(ctx, r, c)
	if p.hold && p.reads.Load() > 1 {
		out.Decision.Result, out.Decision.Reason, out.Decision.ClaimToken = control.OutcomeWouldRefuse, control.ReasonControlHold, "hold"
	}
	if p.times--; p.times >= 0 && p.verdict {
		at := out.Decision.ObservedAt.Add(time.Microsecond)
		require.NoError(p.t, p.db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&commandControlVerdict{TenantId: c.TenantId, PlacementEpoch: uint64(r.Binding.PlacementEpoch),
			Incarnation: r.Binding.CDErasureEpoch, CommandId: c.ID, Token: c.Token, CreatedAt: c.CreatedAt, Status: c.Status,
			Device: c.DeviceToken, Point: c.Name, ReadAt: at, RefreshAfter: at, Decision: out.Decision}).Error)
	} else if p.times >= 0 {
		later := observedFloor(out.Floor, r.Binding.CDErasureEpoch, true)
		later.PlacementEpoch = uint64(r.Binding.PlacementEpoch)
		later.Generation += p.generation
		later.ObservedAt = later.ObservedAt.Add(time.Microsecond)
		stored, err := persistControlFloor(p.db, later, true)
		require.NoError(p.t, err)
		require.True(p.t, stored.sameVersion(later))
	}
	return out, err
}

// Two looks at the same evidence, and the later one is stored first. The send that made the
// earlier one reads again, once. A floor of another version is a change of the evidence, and is not repeated.
func TestClaimsV20CDOvertakenFloorPostgres(t *testing.T) {
	for name, c := range map[string]struct {
		times      int
		generation int64
		verdict    bool
		hold       bool
		reads      int64
		reserved   bool
	}{
		"once":            {times: 1, reads: 2, reserved: true},
		"each time":       {times: 5, reads: 2},
		"by the worker":   {times: 1, verdict: true, reads: 2, reserved: true},
		"by it each time": {times: 5, verdict: true, reads: 2},
		"then a hold":     {times: 1, verdict: true, hold: true, reads: 2},
		"another version": {times: 1, generation: 1, reads: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := enforcedDispatchPG(t, func(*testing.T, *Api, context.Context) error { return nil })
			f.Primary = &overtakenPrimary{dispatchFixture: f, t: t, times: c.times, generation: c.generation, verdict: c.verdict, hold: c.hold}
			_, err := f.ReserveDispatch(f.ctx, f.request)
			require.EqualValues(t, c.reads, f.reads.Load())
			var cmd Command
			require.NoError(t, f.db.Where("token = ?", "mqtt").Take(&cmd).Error)
			if c.reserved {
				require.NoError(t, err)
				require.True(t, cmd.DispatchNonce.Valid)
				return
			}
			require.ErrorIs(t, err, errControlDeferred)
			require.Equal(t, CommandQueued.String(), cmd.Status)
			require.False(t, cmd.DispatchNonce.Valid)
			for _, row := range []any{&dispatchReservation{}, &handoffReceipt{}} {
				var n int64
				require.NoError(t, f.db.Model(row).Count(&n).Error)
				require.Zero(t, n, "%T", row)
			}
			var verdicts int64
			require.NoError(t, f.db.Model(&commandControlVerdict{}).Where("activation_epoch IS NOT NULL").Count(&verdicts).Error)
			require.Zero(t, verdicts, "a refused send leaves no verdict of its own")
		})
	}
}

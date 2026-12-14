// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPostgresDispatchGuardShadowRollAndRollback(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchguardroll")
	ctx := context.Background()
	sys := core.WithSystemContext(ctx)
	db := api.RDB.DB(sys)
	tenant := core.WithTenant(ctx, "held")
	old := pgCommand(t, api, tenant, "legacy", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	var legacyEvidence *string
	require.NoError(t, db.Raw(`SELECT control_would_refuse FROM "command-delivery".commands WHERE id = ?`, old.ID).Row().Scan(&legacyEvidence))
	require.Nil(t, legacyEvidence)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		// Restore the previous release's trigger surface and install the new guard
		// over the old row. The transaction rolls back if any rehearsal step fails.
		require.NoError(t, tx.Exec(`DROP TRIGGER dc_enforce_dispatch_control ON "command-delivery".commands`).Error)
		require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".control_admission_policies DROP COLUMN activation_epoch`).Error)
		require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".command_control_verdicts DROP COLUMN activation_epoch, DROP COLUMN policy_revision`).Error)
		require.NoError(t, tx.Exec(`INSERT INTO "command-delivery".command_control_floors
(tenant_id, placement_epoch, incarnation, presence, generation, coverage_epoch, source_epoch, observed_at, synced_at)
VALUES ('held', 1, 1, 'PRESENT', 2, 1, 1, now(), now()) ON CONFLICT DO NOTHING`).Error)
		// An advanced floor represents the hold placed by device-management mid-roll.
		require.NoError(t, tx.Exec(`UPDATE "command-delivery".command_control_floors SET generation = 3 WHERE tenant_id = 'held'`).Error)
		require.NoError(t, NewDispatchGuardSchema().Migrate(tx))
		require.NoError(t, NewDispatchGuardSchema().Migrate(tx))
		require.NoError(t, NewDispatchCoverageSchema().Migrate(tx))
		require.NoError(t, NewDispatchCoverageSchema().Migrate(tx))
		require.NoError(t, NewDispatchWriterSchema().Migrate(tx))
		return NewDispatchWriterSchema().Migrate(tx)
	}))
	assertDispatchGuardCatalog(t, db)
	require.NoError(t, db.Exec(`INSERT INTO "command-delivery".control_admission_policies
(tenant_id, requested, effective, revision) VALUES ('held', 'INHERIT', 'SHADOW', 1)
ON CONFLICT (tenant_id) DO NOTHING`).Error)
	modern := pgCommand(t, api, tenant, "v112", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	lock := db.Begin()
	require.NoError(t, lock.Error)
	defer lock.Rollback()
	require.NoError(t, lock.Exec(`LOCK TABLE "command-delivery".control_admission_policies IN ACCESS EXCLUSIVE MODE`).Error)
	bounded, cancel := context.WithTimeout(tenant, 2*time.Second)
	defer cancel()
	oldWorker := func(status, nonce string) {
		t.Helper()
		out := db.WithContext(bounded).Exec(`UPDATE "command-delivery".commands SET status = ?, dispatch_nonce = ? WHERE tenant_id = 'held' AND id = ?`, status, nonce, old.ID)
		require.NoError(t, out.Error)
		require.EqualValues(t, 1, out.RowsAffected)
	}
	oldWorker("SENT", "legacy-mixed")
	nonce, won, err := api.MarkSent(bounded, modern.ID)
	require.NoError(t, err)
	require.True(t, won)
	rotated, won, err := api.ConfirmDispatch(bounded, modern.Token, nonce)
	require.NoError(t, err)
	require.True(t, won)
	require.NotEqual(t, nonce, rotated)
	oldWorker("SENT", "legacy-rollback")
	require.NoError(t, lock.Rollback().Error)
	require.NoError(t, api.ControlJournal.Close(ctx))
	require.False(t, control.Enforced)
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, "held", time.Now().UTC(), nil)
	require.NoError(t, err)
	var left int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "command-delivery".commands WHERE tenant_id = 'held'`).Scan(&left).Error)
	require.Zero(t, left)
	assertDispatchGuardCatalog(t, db)
}

func TestPostgresDispatchGuardEnforcingFixture(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchguardenforce")
	ctx := context.Background()
	db := api.RDB.DB(core.WithSystemContext(ctx))
	active := core.WithTenant(ctx, "active")
	stale := pgCommand(t, api, active, "same", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	fresh := pgCommand(t, api, active, "other", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	other := pgCommand(t, api, core.WithTenant(ctx, "shadow"), "same", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	assertDispatchGuardCatalog(t, db)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { _ = tx.Rollback().Error })
	require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".control_admission_policies
DROP CONSTRAINT control_guard_shadow_only, DROP CONSTRAINT control_admission_policies_effective_check`).Error)
	require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".commands ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control_v2`).Error)
	require.NoError(t, tx.Exec(`ALTER TABLE "command-delivery".command_control_verdicts ENABLE ALWAYS TRIGGER dc_lock_dispatch_coverage`).Error)
	require.NoError(t, tx.Exec(`INSERT INTO "command-delivery".control_activation_stages
(tenant_id, prepared_epoch, prepared_revision) VALUES ('active', 17, 3)`).Error)
	blocked := tx.Exec(`UPDATE "command-delivery".commands SET status = 'SENT', dispatch_nonce = 'legacy' WHERE id = ?`, fresh.ID)
	require.NoError(t, blocked.Error)
	require.Zero(t, blocked.RowsAffected, "prepare fences old pods even before the policy exists")
	require.NoError(t, tx.Exec(`DELETE FROM "command-delivery".control_activation_stages WHERE tenant_id = 'active'`).Error)
	require.NoError(t, tx.Exec(`INSERT INTO "command-delivery".control_admission_policies
(tenant_id, requested, effective, revision, activation_epoch) VALUES ('active', 'SHADOW', 'ENFORCE', 3, 17)`).Error)
	require.NoError(t, tx.Exec(`INSERT INTO "command-delivery".command_control_floors
(tenant_id, placement_epoch, incarnation, presence, generation, coverage_epoch, source_epoch, observed_at, synced_at)
VALUES ('active', 1, 1, 'PRESENT', 2, 1, 1, now(), now())`).Error)

	stamp := func(id uint, epoch, generation int, change ...func(*commandControlVerdict)) {
		t.Helper()
		require.NoError(t, tx.Exec(`UPDATE "command-delivery".command_control_floors SET observed_at = clock_timestamp(), synced_at = clock_timestamp() WHERE tenant_id = 'active'`).Error)
		var now time.Time
		require.NoError(t, tx.Raw("SELECT clock_timestamp()").Row().Scan(&now))
		v := commandControlVerdict{ReadAt: now, RefreshAfter: now.Add(time.Second), Generation: int64(generation), CoverageEpoch: 1,
			Decision: control.Decision{Result: control.OutcomeAdmitted}}
		stampReadinessDecision(&v)
		v.Decision.DeviceCoverage.Generation = 3
		v.Decision.CoverageEpoch = "a"
		for _, mutate := range change {
			mutate(&v)
			require.False(t, currentControlDecision(v.Decision, v.ReadAt, commandControlFloor{Generation: 2, CoverageEpoch: 1}, now))
		}
		decision, err := json.Marshal(v.Decision)
		require.NoError(t, err)
		require.NoError(t, tx.Exec(`INSERT INTO "command-delivery".command_control_verdicts
(tenant_id, placement_epoch, incarnation, command_id, token, created_at, status, dispatch_nonce,
 device, point, class, kind, writer, generation, coverage_epoch, source_epoch, read_at, refresh_after, decision, activation_epoch, policy_revision)
SELECT tenant_id, 1, 1, id, token, created_at, status, dispatch_nonce, device_token, name,
 origin_class, 'DIRECT', '', ?, 1, 1, ?, ?, ?, ?, 3
FROM "command-delivery".commands WHERE id = ?
ON CONFLICT (tenant_id, placement_epoch, incarnation, command_id) DO UPDATE
SET status = excluded.status, dispatch_nonce = excluded.dispatch_nonce, activation_epoch = excluded.activation_epoch,
policy_revision = excluded.policy_revision, read_at = excluded.read_at,
generation = excluded.generation, refresh_after = excluded.refresh_after, decision = excluded.decision`, generation, v.ReadAt, v.RefreshAfter, string(decision), epoch, id).Error)
	}
	transition := func(nonce string, ids ...uint) int64 {
		t.Helper()
		require.NoError(t, tx.Exec("SELECT set_config('dc.dispatch_nonce', ?, true)", nonce).Error)
		out := tx.Exec(`UPDATE "command-delivery".commands SET status = 'SENT', dispatch_nonce = ? WHERE id IN ?`, nonce, ids)
		require.NoError(t, out.Error, "a stale row must never abort the statement")
		return out.RowsAffected
	}
	stamp(fresh.ID, 17, 2)
	legacy := tx.Exec(`UPDATE "command-delivery".commands SET status = 'SENT', dispatch_nonce = 'old-pod' WHERE id = ?`, fresh.ID)
	require.NoError(t, legacy.Error)
	require.Zero(t, legacy.RowsAffected, "a legacy publisher must not borrow a valid verdict")
	for _, mutate := range []func(*commandControlVerdict){
		func(v *commandControlVerdict) { v.ReadAt = v.ReadAt.Add(500 * time.Millisecond) },
		func(v *commandControlVerdict) { v.Decision.ObservedAt = nil },
		func(v *commandControlVerdict) { v.Decision.ValidUntil = nil },
		func(v *commandControlVerdict) { v.Decision.ValidUntil = &v.ReadAt },
		func(v *commandControlVerdict) { v.Decision.Generation = nil },
		func(v *commandControlVerdict) { v.Decision.FloorCoverageEpoch = nil },
		func(v *commandControlVerdict) { v.Decision.DeviceCoverage.Device = 0 },
	} {
		stamp(fresh.ID, 17, 2, mutate)
		require.Zero(t, transition("invalid", fresh.ID), "SQL accepted evidence rejected in Go")
	}
	stamp(fresh.ID, 17, 2)
	// The first insert, before there is any other row to lock, must
	// exclude another connection for this device through commit.
	var available bool
	require.NoError(t, db.Raw(`SELECT pg_try_advisory_xact_lock(hashtext('active'), hashtext('pump'))`).Scan(&available).Error)
	require.False(t, available)
	require.NoError(t, db.Raw(`SELECT pg_try_advisory_xact_lock(hashtext('active'), hashtext('other'))`).Scan(&available).Error)
	require.True(t, available)
	stamp(stale.ID, 16, 2)
	for _, decision := range []string{
		`{"DeviceCoverage":{"Device":1,"Generation":4},"CoverageEpoch":"a"}`,
		`{"DeviceCoverage":{"Device":1,"Generation":3},"CoverageEpoch":"b"}`,
		`{}`,
	} {
		require.NoError(t, tx.Exec(`UPDATE "command-delivery".command_control_verdicts SET decision = ?
WHERE tenant_id = 'active' AND command_id = ?`, decision, stale.ID).Error)
		require.Zero(t, transition("conflict", fresh.ID), "legacy claim ignored conflicting coverage")
	}
	stamp(stale.ID, 16, 2)
	require.EqualValues(t, 2, transition("claim", stale.ID, fresh.ID, other.ID))
	var status string
	require.NoError(t, tx.Raw(`SELECT status FROM "command-delivery".commands WHERE id = ?`, stale.ID).Scan(&status).Error)
	require.Equal(t, "QUEUED", status)
	// The broker can have used the QUEUED verdict. A legacy handler that
	// still matches the SENT nonce must leave the envelope unacknowledged.
	require.NoError(t, tx.SavePoint("before_confirm").Error)
	confirm := tx.Exec(`UPDATE "command-delivery".commands SET dispatch_nonce = 'old-confirm'
WHERE id = ? AND status = 'SENT' AND dispatch_nonce = 'claim'`, fresh.ID)
	require.ErrorContains(t, confirm.Error, "40001")
	require.NoError(t, tx.RollbackTo("before_confirm").Error)
	stamp(fresh.ID, 17, 2)
	require.NoError(t, tx.Exec(`UPDATE "command-delivery".command_control_verdicts SET policy_revision = 2
WHERE tenant_id = 'active' AND command_id = ?`, fresh.ID).Error)
	require.Zero(t, transition("prior-revision", fresh.ID))
	stamp(fresh.ID, 17, 2)
	require.NoError(t, tx.Exec(`UPDATE "command-delivery".command_control_verdicts SET decision = '{}'
WHERE tenant_id = 'active' AND command_id = ?`, stale.ID).Error)
	require.Zero(t, transition("conflicting-confirm", fresh.ID))
	stamp(stale.ID, 16, 2)
	require.EqualValues(t, 1, transition("transport", fresh.ID))
	require.Zero(t, transition("replayed-authorization", fresh.ID), "the previous SENT nonce cannot authorize another rotation")
	stamp(fresh.ID, 17, 1)
	require.Zero(t, transition("old-floor", fresh.ID))
	stamp(fresh.ID, 17, 2)
	require.EqualValues(t, 1, transition("fresh-authorization", fresh.ID))
	var nonce string
	require.NoError(t, tx.Raw(`SELECT dispatch_nonce FROM "command-delivery".commands WHERE id = ?`, fresh.ID).Scan(&nonce).Error)
	require.Equal(t, "fresh-authorization", nonce)
}

func assertDispatchGuardCatalog(t *testing.T, db *gorm.DB) {
	t.Helper()
	var matches int
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_catalog.pg_trigger t
JOIN pg_catalog.pg_proc p ON p.oid = t.tgfoid
WHERE t.tgrelid = '"command-delivery".commands'::regclass AND t.tgname = 'dc_enforce_dispatch_control'
  AND NOT t.tgisinternal AND t.tgtype = 23 AND t.tgenabled = 'D' AND t.tgqual IS NULL
  AND p.oid = '"command-delivery".dc_require_dispatch_control()'::regprocedure AND p.prosrc = ?`, dispatchGuardFunctionSource).Scan(&matches).Error)
	require.Equal(t, 1, matches)
	dormant, err := dispatchGuardsMatch(db, "D")
	require.NoError(t, err)
	require.True(t, dormant)
}

func TestPostgresGrantDrainWaitsForLegacyClaim(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchdrainguard")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db := api.RDB.DB(core.WithSystemContext(ctx))
	tenant := core.WithTenant(ctx, "drain")
	cmd := pgCommand(t, api, tenant, "legacy", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	stage := &controljournal.ActivationStage{TenantId: "drain", PreparedEpoch: 17, PreparedRevision: 3}
	stamp := control.PolicyStamp{Tenant: "drain", Epoch: 17, Revision: 3}
	setGuard := func(target, mode string) {
		t.Helper()
		require.NoError(t, db.Exec(`ALTER TABLE "command-delivery".`+target+mode).Error)
	}
	guards := []string{"commands", "command_control_verdicts"}
	names := []string{"dc_enforce_dispatch_control_v2", "dc_lock_dispatch_coverage"}
	for i, table := range guards {
		setGuard(table, " ENABLE ALWAYS TRIGGER "+names[i])
		defer setGuard(table, " DISABLE TRIGGER "+names[i])
	}
	legacy := db.Begin()
	require.NoError(t, legacy.Error)
	defer legacy.Rollback()
	out := legacy.Exec(`UPDATE "command-delivery".commands SET status = 'SENT', dispatch_nonce = 'before' WHERE id = ?`, cmd.ID)
	require.NoError(t, out.Error)
	require.EqualValues(t, 1, out.RowsAffected)
	require.NoError(t, api.RDB.DB(tenant).Create(stage).Error)
	defer api.RDB.DB(tenant).Delete(stage)

	type result struct {
		clear bool
		err   error
	}
	done := make(chan result, 1)
	go func() {
		clear, err := api.CommandGrantsClear(tenant, stamp)
		done <- result{clear, err}
	}()
	// Observe the actual wait from the blocking connection, without relying
	// on a sleep to decide whether the other connection has reached the lock.
	require.Eventually(t, func() bool {
		var waiting bool
		err := legacy.Raw(`SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_locks
WHERE relation = '"command-delivery".commands'::regclass AND mode = 'ShareLock'
  AND NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&waiting).Error
		return err == nil && waiting
	}, 3*time.Second, 10*time.Millisecond)
	require.NoError(t, legacy.Commit().Error)
	got := <-done
	require.NoError(t, got.err)
	require.False(t, got.clear)
	_, parked, err := api.ParkClaim(tenant, cmd.Token, "before")
	require.NoError(t, err)
	require.True(t, parked)
	clear, err := api.CommandGrantsClear(tenant, stamp)
	require.NoError(t, err)
	require.True(t, clear)
	for i, table := range guards {
		setGuard(table, " DISABLE TRIGGER "+names[i])
		clear, err := api.CommandGrantsClear(tenant, stamp)
		require.ErrorIs(t, err, errControlDeferred)
		require.False(t, clear)
		setGuard(table, " ENABLE ALWAYS TRIGGER "+names[i])
	}
}

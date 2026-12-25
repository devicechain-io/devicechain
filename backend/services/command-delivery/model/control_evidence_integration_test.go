// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// The control-admission evidence columns on a real PostgreSQL, through the real migration chain.
// The sqlite suite AutoMigrates the live model, so it cannot say whether the appended migration
// builds these columns, whether it survives being run again, or whether an insert that names
// neither column (a previous-release pod's) still succeeds.
package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"gorm.io/gorm"
)

func TestControlJournalReplayAndPurgeOnPostgres(t *testing.T) {
	// This replay drops the projection and its triggers. Keep the shared owner fixture intact.
	api := newPostgresApiOn(t, "dccdjournalreplay")
	ctx := core.WithSystemContext(context.Background())
	db := api.RDB.DB(ctx)
	migration := NewControlJournalSchema()
	require.NoError(t, migration.Rollback(db))
	// Recreate the first table only, as if the process stopped after its first DDL.
	require.NoError(t, db.Exec(commandControlPolicyDDL).Error)
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, newControlJournalRetention().Migrate(db))
	require.NoError(t, newControlJournalRetention().Migrate(db))
	require.NoError(t, newCommandDispatchFloorSchema().Migrate(db))
	require.NoError(t, newCommandDispatchFloorSchema().Migrate(db))
	require.NoError(t, NewDispatchGuardSchema().Migrate(db))

	for _, tenant := range []string{"purged-claim-journal", "remaining-claim-journal"} {
		require.NoError(t, api.RDB.DB(core.WithTenant(context.Background(), tenant)).Create(&controljournal.Policy{
			TenantId: tenant, Requested: control.ModeInherit, Effective: control.ModeShadow, Revision: 1,
		}).Error)
		require.NoError(t, api.RDB.DB(core.WithTenant(context.Background(), tenant)).Create(&controljournal.Row{
			TenantId: tenant, Stage: controljournal.StageCommandEnqueue, EffectID: "same-command",
			Decision: controljournal.ClaimReadFailure(context.DeadlineExceeded), Baseline: controljournal.BaselineCommitted,
			Action: control.ActionContinue, Mode: control.ModeShadow,
		}).Error)
	}
	require.Error(t, db.Exec(`UPDATE "command-delivery".control_admission_policies SET effective = 'ENFORCE'`).Error)
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, "purged-claim-journal", time.Now().UTC(), nil)
	require.NoError(t, err)
	var rows []controljournal.Row
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "remaining-claim-journal", rows[0].TenantId)
	require.Equal(t, control.ReasonTimeout, rows[0].Decision.Reason)
	var policies []controljournal.Policy
	require.NoError(t, db.Find(&policies).Error)
	require.Len(t, policies, 1)
	require.Equal(t, "remaining-claim-journal", policies[0].TenantId)
}

func TestDispatchFloorReplayAndPurgeOnPostgres(t *testing.T) {
	api := newPostgresApi(t)
	ctx := core.WithSystemContext(context.Background())
	db := api.RDB.DB(ctx)
	migration := newCommandDispatchFloorSchema()
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))
	for _, tenant := range []string{"purged-dispatch-floor", "remaining-dispatch-floor"} {
		tctx := core.WithTenant(context.Background(), tenant)
		now := time.Now().UTC()
		require.NoError(t, api.RDB.DB(tctx).Create(&commandControlFloor{TenantId: tenant, Presence: control.FloorAbsent,
			ObservedAt: now, SyncedAt: &now}).Error)
		require.NoError(t, api.RDB.DB(tctx).Create(&commandControlVerdict{TenantId: tenant, CommandId: 1, Token: "same",
			CreatedAt: now, Status: CommandQueued.String(), Device: "pump", Point: "reboot", ReadAt: now,
			RefreshAfter: now.Add(time.Second), Decision: control.UnknownDecision(control.ReasonClaimStoreUnavailable)}).Error)
	}
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, "purged-dispatch-floor", time.Now().UTC(), nil)
	require.NoError(t, err)
	var floors []commandControlFloor
	require.NoError(t, db.Find(&floors).Error)
	require.Len(t, floors, 1)
	require.Equal(t, "remaining-dispatch-floor", floors[0].TenantId)
	var verdicts []commandControlVerdict
	require.NoError(t, db.Find(&verdicts).Error)
	require.Len(t, verdicts, 1)
	require.Equal(t, "remaining-dispatch-floor", verdicts[0].TenantId)
}

func TestDispatchReverdictOnTwoReplicasPreservesWinningReceiptsOnPostgres(t *testing.T) {
	testDispatchReverdictReceipts(t, "dccmdreverdict", false)
}

func TestDispatchReverdictDetectsMissingWinningReceiptOnPostgres(t *testing.T) {
	testDispatchReverdictReceipts(t, "dccmdreverdictmissing", true)
}

func testDispatchReverdictReceipts(t *testing.T, database string, dropDrainReceipt bool) {
	t.Helper()
	// The floor worker scans the whole database. Give the two replicas their own
	// database so the fixture reader only has to answer for the tenant it serves.
	first := newPostgresApiOn(t, database)
	second := NewApi(first.RDB)
	ctx := as(core.WithTenant(context.Background(), "s4-dispatch-floor"), personClaims())
	for _, api := range []*Api{first, second} {
		api.PullChannels = pullResolver{pull: map[string]bool{"pull-device": true}}
	}
	receiptQuery := func(effect string) *gorm.DB {
		return first.RDB.DB(ctx).Where("stage = ? AND effect_id = ?", controljournal.StageCommandDispatch, effect)
	}
	waitForReceipt := func(effect string) {
		t.Helper()
		require.Eventually(t, func() bool {
			var count int64
			return receiptQuery(effect).Model(&controljournal.Row{}).Count(&count).Error == nil && count == 1
		}, 5*time.Second, 5*time.Millisecond, "waiting for receipt %s", effect)
	}
	run := func(label string) map[string]string {
		req := func(route, device string) *Command {
			cmd, err := first.CreateCommand(ctx, &CommandCreateRequest{Token: label + "-" + route, DeviceToken: device, Name: "reboot"})
			require.NoError(t, err)
			return cmd
		}
		sweep := req("sweep", "sweep-device")
		nudge := req("nudge", "nudge-device")
		drain := req("drain", "drain-device")
		heldDrain, err := first.HoldCommand(ctx, drain.ID)
		require.NoError(t, err)
		require.True(t, heldDrain)
		pull := req("pull", "pull-device")
		if label == "shadow" {
			for _, api := range []*Api{first, second} {
				api.ControlJournal = controljournal.New(nil, first.RDB, controljournal.StageCommandEnqueue, nil)
				t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
			}
			// The hold fact is dropped. Replica one sees the current primary
			// and writes the first verdicts after the sweep has already claimed.
			read := readerFunc(func(_ context.Context, devices []string) (ControlEvidenceAnswer, error) {
				now, end, generation := time.Now(), time.Now().Add(time.Minute), int64(1)
				decisions := make(map[string]control.Decision, len(devices))
				for _, device := range devices {
					decisions[device] = control.Decision{Result: control.OutcomeWouldRefuse, Reason: control.ReasonControlHold,
						ClaimToken: "placed-after-enqueue", Generation: &generation, ObservedAt: &now, ValidUntil: &end,
						CoverageEpoch: "held"}
				}
				return ControlEvidenceAnswer{Decisions: decisions}, nil
			})
			first.ControlEvidence = dispatchTestReader{ControlEvidenceReader: read, floor: control.ClaimFloor{
				Tenant: "s4-dispatch-floor", Presence: control.FloorPresent, Generation: 1, ObservedAt: time.Now(),
			}}
			second.ControlEvidence = first.ControlEvidence
		}
		claim, won, err := first.MarkSent(WithDispatchRoute(ctx, "sweep"), sweep.ID)
		require.NoError(t, err)
		require.True(t, won)
		if label == "shadow" {
			var after controlFloorScan
			_, _, ok := first.syncControlFloors(context.Background(), 0, &after)
			require.True(t, ok)
			var cursor dispatchScan
			first.syncDispatchEvidence(context.Background(), 0, &cursor)
			cursor.after = 0
			second.syncDispatchEvidence(context.Background(), 0, &cursor)
			waitForReceipt(sweep.Token + "/" + claim)
		}
		candidates, err := first.DrainableCommands(ctx, drain.DeviceToken, 1)
		require.NoError(t, err)
		require.Len(t, candidates, 1)
		var awaitConfirm, releaseAfterDrain func()
		if label == "shadow" && !dropDrainReceipt {
			awaitConfirm, releaseAfterDrain = forceDispatchReceiptOverlap(t,
				first.ControlJournal.EvidenceDB(ctx), second.ControlJournal.EvidenceDB(ctx))
		}
		confirmed, won, err := second.ConfirmDispatch(ctx, sweep.Token, claim)
		require.NoError(t, err)
		require.True(t, won)
		if awaitConfirm != nil {
			awaitConfirm()
		}
		journal := first.ControlJournal
		if label == "shadow" && dropDrainReceipt {
			// Keep capture and the winning update in place. A closed journal refuses
			// this one receipt at Try without changing the returned nonce.
			first.ControlJournal = controljournal.New(nil, first.RDB, controljournal.StageCommandDispatch, nil)
			require.NoError(t, first.ControlJournal.Close(t.Context()))
		}
		drained, won, err := first.MarkSentByToken(ctx, candidates[0].Token)
		first.ControlJournal = journal
		require.NoError(t, err)
		require.True(t, won)
		require.NotEmpty(t, drained)
		if releaseAfterDrain != nil {
			releaseAfterDrain()
		}
		require.Equal(t, sql.NullString{String: drained, Valid: true}, loadOrFail(t, first, ctx, drain.ID).DispatchNonce)
		if label == "shadow" {
			waitForReceipt(sweep.Token + "/" + confirmed)
		}
		nudged, won, err := second.MarkSent(WithDispatchRoute(ctx, "nudge"), nudge.ID)
		require.NoError(t, err)
		require.True(t, won)
		if label == "shadow" {
			waitForReceipt(nudge.Token + "/" + nudged)
		}
		pulled, err := first.PullCommands(ctx, pull.DeviceToken, 1)
		require.NoError(t, err)
		require.Len(t, pulled, 1)
		if label == "shadow" {
			waitForReceipt(pull.Token + "/" + pulled[0].Command.DispatchNonce.String)
		}
		ageSent(t, first, ctx, pull.Token, time.Hour)
		reclaimed, err := second.PullCommands(ctx, pull.DeviceToken, 1)
		require.NoError(t, err)
		require.Len(t, reclaimed, 1)
		require.Equal(t, 1, pulled[0].Attempt)
		require.Equal(t, 2, reclaimed[0].Attempt)
		return map[string]string{
			"sweep": sweep.Token + "/" + claim, "CONFIRM_DISPATCH": sweep.Token + "/" + confirmed,
			"nudge": nudge.Token + "/" + nudged, "MARK_SENT_BY_TOKEN": drain.Token + "/" + drained,
			"PULL_CLAIM":   pull.Token + "/" + pulled[0].Command.DispatchNonce.String,
			"PULL_RECLAIM": pull.Token + "/" + reclaimed[0].Command.DispatchNonce.String,
		}
	}
	require.Len(t, run("baseline"), 6)
	want := run("shadow")
	for _, api := range []*Api{first, second} {
		require.NoError(t, api.ControlJournal.Close(context.Background()))
	}
	for route, effect := range want {
		var receipt controljournal.Row
		err := receiptQuery(effect).Take(&receipt).Error
		if dropDrainReceipt && route == "MARK_SENT_BY_TOKEN" {
			require.ErrorIs(t, err, gorm.ErrRecordNotFound, "receipt for %s (%s)", route, effect)
			continue
		}
		require.NoError(t, err, "receipt for %s (%s)", route, effect)
		require.Equal(t, route, receipt.BaselineReason)
		require.Contains(t, []control.Outcome{control.OutcomeWouldRefuse, control.OutcomeWouldDefer}, receipt.Decision.Result)
		require.Equal(t, control.ActionContinue, receipt.Action)
		if route == "sweep" {
			require.Equal(t, control.ReasonFloorUninitialized, receipt.Decision.Reason)
		}
	}
}

func forceDispatchReceiptOverlap(t *testing.T, first, second *gorm.DB) (awaitConfirm, releaseAfterDrain func()) {
	t.Helper()
	require.NotNil(t, first)
	require.NotNil(t, second)
	pool, err := first.DB()
	require.NoError(t, err)
	confirmLocked, resumeConfirm, drainTriedTwice := make(chan struct{}), make(chan struct{}), make(chan struct{})
	parked := sync.OnceFunc(func() { close(confirmLocked) })
	release := sync.OnceFunc(func() { close(resumeConfirm) })
	t.Cleanup(release)
	require.NoError(t, second.Callback().Create().Before("gorm:create").Register("test:park_confirmation", func(tx *gorm.DB) {
		rows, ok := tx.Statement.Dest.(*[]controljournal.Row)
		if !ok || len(*rows) != 1 || (*rows)[0].BaselineReason != "CONFIRM_DISPATCH" {
			return
		}
		// The append already holds the real tenant capacity lock at this point.
		parked()
		select {
		case <-resumeConfirm:
		case <-tx.Statement.Context.Done():
		}
	}))
	attempts := 0
	require.NoError(t, first.Callback().Row().After("gorm:row").Register("test:count_drain_lock_queries", func(tx *gorm.DB) {
		if tx.Error == nil && strings.HasPrefix(tx.Statement.SQL.String(), "SELECT pg_try_advisory_xact_lock(") {
			attempts++
			if attempts == 2 {
				close(drainTriedTwice)
			}
		}
	}))
	wait := func(ch <-chan struct{}, message string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal(message)
		}
	}
	awaitConfirm = func() {
		wait(confirmLocked, "confirmation never acquired the tenant capacity lock")
	}
	releaseAfterDrain = func() {
		wait(drainTriedTwice, "drain never tried the tenant capacity lock twice")
		// The row callback fires before Scan consumes the answer. Wait for the
		// transaction to return its single connection before releasing the lock.
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		conn, err := pool.Conn(ctx)
		require.NoError(t, err)
		release()
		require.NoError(t, conn.Close())
	}
	return awaitConfirm, releaseAfterDrain
}

func TestLockedControlJournalCannotDelayEffectsOnPostgres(t *testing.T) {
	const watchdog = 15 * time.Second
	api := newPostgresApiOn(t, "dccmdlockedjournal")
	live, err := api.RDB.Database.DB()
	require.NoError(t, err)
	live.SetMaxOpenConns(1)

	// The lock stays in place through both effects. The writer's watchdog must outlast theirs.
	lockCtx, cancelLock := context.WithTimeout(core.WithSystemContext(t.Context()), 2*time.Minute)
	defer cancelLock()
	ctx := as(core.WithTenant(t.Context(), "blocked-audit"), personClaims())
	api.ControlJournal = controljournal.NewForLockTest(api.RDB, controljournal.StageCommandEnqueue, 2*time.Minute)
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), watchdog)
		defer cancel()
		require.NoError(t, api.ControlJournal.Close(closeCtx))
	})

	setupCtx, cancelSetup := context.WithTimeout(lockCtx, watchdog)
	defer cancelSetup()
	writer := api.ControlJournal.EvidenceDB(core.WithTenant(setupCtx, "blocked-audit"))
	require.NotNil(t, writer)
	var writerPID int
	require.NoError(t, writer.Raw("SELECT pg_backend_pid()").Row().Scan(&writerPID), "warm the journal writer connection")
	locker, pool, err := rdb.OpenAuxiliaryPostgres(api.RDB.Database, 1)
	require.NoError(t, err)
	defer pool.Close()
	tx := locker.WithContext(lockCtx).Begin()
	require.NoError(t, tx.Error, "begin the journal locker transaction")
	defer tx.Rollback()
	require.NoError(t, tx.WithContext(setupCtx).Exec(`LOCK TABLE "command-delivery".control_admission_journal IN ACCESS EXCLUSIVE MODE`).Error,
		"lock the journal table")
	cancelSetup()

	// The wait start distinguishes one continuous wait from a later query on the same connection.
	waitStart := func(probeCtx context.Context) sql.NullTime {
		t.Helper()
		var start sql.NullTime
		err := tx.WithContext(probeCtx).Raw(`SELECT (SELECT waitstart FROM pg_catalog.pg_locks
			WHERE pid = ? AND relation = '"command-delivery".control_admission_journal'::regclass
			  AND NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`, writerPID).Row().Scan(&start)
		require.NoError(t, err, "probe SQL for journal writer PID %d", writerPID)
		return start
	}
	require.True(t, api.ControlJournal.Try(controljournal.Row{
		TenantId: "blocked-audit", Stage: controljournal.StageCommandEnqueue, EffectID: "blocked",
	}))
	probeCtx, cancelProbe := context.WithTimeout(lockCtx, watchdog)
	defer cancelProbe()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	var blockedSince sql.NullTime
	for !blockedSince.Valid {
		select {
		case <-probeCtx.Done():
			t.Fatalf("journal writer PID %d never waited on the journal locker: %v", writerPID, probeCtx.Err())
		case <-poll.C:
			blockedSince = waitStart(probeCtx)
		}
	}
	poll.Stop()

	createCtx, cancelCreate := context.WithTimeout(ctx, watchdog)
	defer cancelCreate()
	cmd, err := api.CreateCommand(createCtx, &CommandCreateRequest{Token: "with-locked-journal", DeviceToken: "pump", Name: "reboot"})
	require.NoError(t, err, "CreateCommand while journal writer PID %d waits", writerPID)
	require.Equal(t, blockedSince, waitStart(lockCtx), "journal writer's wait changed during CreateCommand")

	markCtx, cancelMark := context.WithTimeout(ctx, watchdog)
	defer cancelMark()
	_, won, err := api.MarkSent(markCtx, cmd.ID)
	require.NoError(t, err, "MarkSent while journal writer PID %d waits", writerPID)
	require.True(t, won, "MarkSent did not win the dispatch claim")
	require.Equal(t, blockedSince, waitStart(lockCtx), "journal writer's wait changed during MarkSent")
}

func TestQueuedControlReceiptCannotSurviveTenantReuseOnPostgres(t *testing.T) {
	api := newPostgresApi(t)
	ctx := core.WithSystemContext(context.Background())
	db := api.RDB.DB(ctx)
	epoch := time.Now().UTC().Truncate(time.Microsecond)
	tenant := fmt.Sprintf("audit-reuse-%d", epoch.UnixMicro())
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	j := controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue, nil)
	t.Cleanup(func() { _ = j.Close(context.Background()) })
	parked, resume := make(chan struct{}), make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(resume)
		}
	}()
	require.True(t, j.TryWork(controljournal.StageCommandEnqueue, 1, func(_ context.Context, _ func(controljournal.Row)) {
		close(parked)
		<-resume
	}))
	<-parked
	row := controljournal.Row{TenantId: tenant, Stage: controljournal.StageCommandEnqueue, EffectID: "old",
		CapturedAt: time.Now(), Incarnation: rdb.TenantIncarnation{Known: true}}
	_, err = tenantpurge.PlantFence(ctx, db, plan, tenant, epoch, epoch, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, tenant, epoch, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(ctx, db, plan, tenant, time.Now(), nil))
	require.True(t, j.Try(row))
	row.EffectID, row.Incarnation.Epoch = "new", epoch
	row.CapturedAt = time.Now()
	require.True(t, j.Try(row))
	close(resume)
	released = true
	closeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	require.NoError(t, j.Close(closeCtx))
	var rows []controljournal.Row
	require.NoError(t, db.Where("tenant_id = ?", tenant).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "new", rows[0].EffectID)
}

func TestLegacyEnqueueScanCannotRecreateErasedEvidenceOnPostgres(t *testing.T) {
	api := newPostgresApiOn(t, "dccmdlegacyscanerase")
	ctx := core.WithSystemContext(context.Background())
	db := api.RDB.DB(ctx)
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	tenant := fmt.Sprintf("legacy-race-%d", time.Now().UnixNano())
	checkLegacyEnqueueScanErasure(t, api, tenant, func(tenant string, completed time.Time) {
		epoch := completed
		_, err := tenantpurge.PlantFence(ctx, db, plan, tenant, epoch, epoch, nil)
		require.NoError(t, err)
		_, err = tenantpurge.Sweep(ctx, db, plan, tenant, epoch, nil)
		require.NoError(t, err)
		require.NoError(t, tenantpurge.LiftFence(ctx, db, plan, tenant, completed, nil))
	})
}

type controlEvidenceShard string

func (tenant controlEvidenceShard) ShardGroup(token string) (int, error) {
	if token == string(tenant) {
		return 1, nil
	}
	return 0, nil
}

func TestShardedCommandEvidenceAndPolicyRefreshRespectTenantReuseOnPostgres(t *testing.T) {
	api := newPostgresApi(t)
	shard := newPostgresApiOn(t, "dccmdclaimshard")
	epoch := time.Now().UTC().Truncate(time.Microsecond)
	tenant := fmt.Sprintf("shard-evidence-%d", epoch.UnixMicro())
	require.NoError(t, api.RDB.EnableSharding(controlEvidenceShard(tenant), map[int]*gorm.DB{1: shard.RDB.Database}))
	ctx := as(core.WithTenant(context.Background(), tenant), personClaims())
	system := core.WithSystemContext(context.Background())
	sourceStarted, resume := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageCommandEnqueue,
		func(ctx context.Context, token string) (controljournal.Policy, error) {
			revision := int64(2)
			if calls.Add(1) == 1 {
				revision = 100
				close(sourceStarted)
				select {
				case <-resume:
				case <-ctx.Done():
					return controljournal.Policy{}, ctx.Err()
				}
			}
			return controljournal.Policy{TenantId: token, Requested: control.ModeInherit, Effective: control.ModeShadow, Revision: revision}, nil
		})
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })

	send := func(token string) {
		cmd, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: token, DeviceToken: "pump", Name: "reboot"})
		require.NoError(t, err)
		_, won, err := api.MarkSent(ctx, cmd.ID)
		require.NoError(t, err)
		require.True(t, won)
	}
	send("old-command")
	select {
	case <-sourceStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("the old tenant's policy refresh never started")
	}
	db := shard.RDB.Database.WithContext(system)
	plan, err := tenantpurge.Classify(system, db)
	require.NoError(t, err)
	_, err = tenantpurge.PlantFence(system, db, plan, tenant, epoch, epoch, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(system, db, plan, tenant, epoch, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(system, db, plan, tenant, time.Now().UTC(), nil))
	close(resume)
	send("new-command")
	require.NoError(t, api.ControlJournal.Close(context.Background()))
	routed := api.RDB.DB(ctx)
	var rows []controljournal.Row
	require.NoError(t, routed.Order("stage").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.Equal(t, "pump", rows[0].Device)
	require.Equal(t, "new-command", rows[0].RelatedEffectID)
	require.Equal(t, "new-command", rows[1].EffectID)
	var policy controljournal.Policy
	require.NoError(t, routed.Take(&policy).Error)
	require.EqualValues(t, 2, policy.Revision)
	var count int64
	require.NoError(t, api.RDB.Database.WithContext(system).Model(&controljournal.Row{}).Where("tenant_id = ?", tenant).Count(&count).Error)
	require.Zero(t, count)
}

// TestControlEvidenceColumnsOnPostgres: both columns exist as the migration declares them
// (nullable, no default, varchar(32) and bigint), and running the migration again changes
// nothing and fails nothing.
func TestControlEvidenceColumnsOnPostgres(t *testing.T) {
	api := newPostgresApi(t)
	sys := api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	type column struct {
		ColumnName             string
		DataType               string
		IsNullable             string
		ColumnDefault          *string
		CharacterMaximumLength *int
	}
	read := func() map[string]column {
		var cols []column
		require.NoError(t, sys.Raw(`SELECT column_name, data_type, is_nullable, column_default, character_maximum_length
			FROM information_schema.columns
			WHERE table_schema = 'command-delivery' AND table_name = 'commands'
			  AND column_name IN ('control_would_refuse', 'control_generation')`).Scan(&cols).Error)
		out := map[string]column{}
		for _, c := range cols {
			out[c.ColumnName] = c
		}
		return out
	}
	check := func() {
		cols := read()
		require.Len(t, cols, 2)
		code := cols["control_would_refuse"]
		require.Equal(t, "character varying", code.DataType)
		require.NotNil(t, code.CharacterMaximumLength)
		require.Equal(t, 32, *code.CharacterMaximumLength)
		require.Equal(t, "YES", code.IsNullable)
		require.Nil(t, code.ColumnDefault, "a default would record an answer nobody gave")
		generation := cols["control_generation"]
		require.Equal(t, "bigint", generation.DataType)
		require.Equal(t, "YES", generation.IsNullable)
		require.Nil(t, generation.ColumnDefault)
	}
	check()
	// Migrations replay from the top after a failure, outside a transaction.
	migration := NewCommandControlEvidenceSchema()
	for i := 0; i < 2; i++ {
		require.NoError(t, migration.Migrate(sys), "the migration is not re-runnable")
	}
	check()

	var checks int64
	require.NoError(t, sys.Raw(`SELECT count(*) FROM pg_constraint c JOIN pg_class r ON r.oid = c.conrelid
		JOIN pg_namespace n ON n.oid = r.relnamespace
		WHERE n.nspname = 'command-delivery' AND r.relname = 'commands' AND c.contype = 'c'
		  AND pg_get_constraintdef(c.oid) LIKE '%control_%'`).Scan(&checks).Error)
	require.Zero(t, checks, "a CHECK on the evidence columns would refuse a value a later release adds")
}

// TestAnInsertThatNamesNeitherEvidenceColumnLandsWithNoEvidence: the insert a previous-release
// pod sends during a rolling upgrade names neither column and must keep succeeding, with NULL in
// both.
func TestAnInsertThatNamesNeitherEvidenceColumnLandsWithNoEvidence(t *testing.T) {
	api := newPostgresApi(t)
	sys := api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	require.NoError(t, sys.Exec(`INSERT INTO "command-delivery".commands
		(created_at, updated_at, tenant_id, token, device_token, name, status, queued_time, dispatch_failures)
		VALUES (now(), now(), 'evidence-old-pod', 'old-cmd', 'dev-1', 'reboot', 'QUEUED', now(), 0)`).Error)
	var row struct {
		ControlWouldRefuse *string
		ControlGeneration  *int64
	}
	require.NoError(t, sys.Raw(`SELECT control_would_refuse, control_generation FROM "command-delivery".commands
		WHERE tenant_id = 'evidence-old-pod' AND token = 'old-cmd'`).Scan(&row).Error)
	require.Nil(t, row.ControlWouldRefuse)
	require.Nil(t, row.ControlGeneration)
}

func TestCampaignFiringEvidenceMigrationReplaysWithLegacyBatchWriterOnPostgres(t *testing.T) {
	api := newPostgresApi(t)
	ctx := core.WithSystemContext(context.Background())
	db := api.RDB.DB(ctx)
	migration := newCampaignFiringEvidenceSchema()
	for range 2 {
		require.NoError(t, migration.Migrate(db))
	}
	var dataType, nullable string
	row := db.Raw(`SELECT data_type, is_nullable FROM information_schema.columns
		WHERE table_schema = 'command-delivery' AND table_name = 'command_batches'
		AND column_name = 'control_firing_evidence'`).Row()
	require.NoError(t, row.Scan(&dataType, &nullable))
	require.Equal(t, "jsonb", dataType)
	require.Equal(t, "YES", nullable)
	var absent bool
	row = db.Raw(`INSERT INTO "command-delivery".command_batches
		(tenant_id, token, name, target_kind, allow_partial, resolved, accepted)
		VALUES ('evidence-old-pod', 'legacy-campaign-batch', 'reboot', 'DEVICE_LIST', true, 1, 1)
		RETURNING control_firing_evidence IS NULL`).Row()
	require.NoError(t, row.Scan(&absent))
	require.True(t, absent)
}

// TestEvidenceIsStampedAndChangesNothingOnPostgres runs the two enqueue shapes on the deployed
// dialect, where the batch really takes its advisory lock: the evidence is asked for with no
// connection checked out (so before the transaction and its lock), each row carries its own
// answer, a would-refuse answer and a failed read both leave the command queued, and the claim
// goes through for all of them.
func TestEvidenceIsStampedAndChangesNothingOnPostgres(t *testing.T) {
	api := newPostgresApi(t)
	f := watchEvidence(t, api, "")
	f.answer = func(c evidenceCall) (ControlEvidenceAnswer, error) {
		out := ControlEvidenceAnswer{Evidence: map[string]ControlEvidence{}}
		for _, d := range c.devices {
			switch d {
			case "pump-0001":
				out.Evidence[d] = ControlEvidence{WouldRefuse: control.CodeControlHold, Generation: 1 << 40}
			case "pump-0002":
				out.Unavailable++
			default:
				out.Evidence[d] = ControlEvidence{WouldRefuse: string(control.OutcomeAdmitted), Generation: 1 << 40}
			}
		}
		return out, nil
	}
	ctx := as(core.WithTenant(context.Background(), "evidence-pg"), personClaims())

	single, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "one", DeviceToken: "pump-0001", Name: "reboot"})
	require.NoError(t, err)
	requireEvidence(t, loadOrFail(t, api, ctx, single.ID), control.CodeControlHold, 1<<40)

	batch, err := api.CreateCommandBatch(ctx, batchRequest("fleet", deviceTokens(4)))
	require.NoError(t, err)
	require.Equal(t, 4, batch.Accepted)
	f.requireAskedOutsideATransaction(t)
	rows := commandsOf(t, api, ctx, "fleet")
	require.Len(t, rows, 4)
	for _, c := range rows {
		switch c.DeviceToken {
		case "pump-0001":
			requireEvidence(t, c, control.CodeControlHold, 1<<40)
		case "pump-0002":
			requireNoEvidence(t, c)
		default:
			requireEvidence(t, c, string(control.OutcomeAdmitted), 1<<40)
		}
		require.Equal(t, CommandQueued.String(), c.Status)
	}

	f.answer = func(evidenceCall) (ControlEvidenceAnswer, error) {
		return ControlEvidenceAnswer{}, errors.New("unavailable")
	}
	failed, err := api.CreateCommandBatch(ctx, batchRequest("fleet-2", deviceTokens(2)))
	require.NoError(t, err)
	require.Equal(t, 2, failed.Accepted)
	for _, c := range commandsOf(t, api, ctx, "fleet-2") {
		requireNoEvidence(t, c)
	}

	// Every one of them is claimed for dispatch: evidence, no evidence, and a would-refuse.
	for _, c := range append(append(rows, commandsOf(t, api, ctx, "fleet-2")...), single) {
		_, won, err := api.MarkSent(ctx, c.ID)
		require.NoError(t, err)
		require.Truef(t, won, "%s (%s) was not dispatched", c.Token, c.ControlWouldRefuse.String)
	}
}

func TestPostgresFloorSyncSkipsBusyTenant(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchfloorscale")
	ctx := context.Background()
	db := api.RDB.DB(core.WithSystemContext(ctx))
	require.NoError(t, db.Exec(`TRUNCATE control_admission_policies, command_control_floors`).Error)
	require.NoError(t, db.Exec(`INSERT INTO control_admission_policies
(tenant_id, requested, effective, revision, activation_epoch)
VALUES ('busy', 'ENFORCE', 'ENFORCE', 3, 17), ('other', 'ENFORCE', 'ENFORCE', 3, 17)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO command_control_floors
(tenant_id, placement_epoch, incarnation, presence, generation, coverage_epoch, source_epoch, observed_at)
SELECT tenant_id, 0, 0, 'PRESENT', 1, 0, 0, now() - interval '1 minute' FROM control_admission_policies`).Error)
	scaleJournal(t, api)
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	now := time.Now().UTC()
	api.ControlEvidence = heldClockReader{clock: &now}
	lock := db.Begin()
	require.NoError(t, lock.Error)
	defer lock.Rollback()
	require.NoError(t, lock.Exec("SELECT 1 FROM command_control_floors WHERE tenant_id = 'busy' FOR SHARE").Error)
	var cursor controlFloorScan
	api.syncControlFloors(ctx, 0, &cursor)
	var synced []string
	require.NoError(t, db.Model(&commandControlFloor{}).Where("synced_at IS NOT NULL").Pluck("tenant_id", &synced).Error)
	require.Equal(t, []string{"other"}, synced)
	require.NoError(t, lock.Rollback().Error)
	api.syncControlFloors(ctx, 0, &cursor)
	var busy commandControlFloor
	require.NoError(t, db.Where("tenant_id = 'busy'").Take(&busy).Error)
	require.True(t, readinessFloorCurrent(busy, now))
}

// lapseFixture is a signed page on PostgreSQL. A broker's transaction holds an uncommitted
// first insert of acme's floor, which no batch can see and every upsert must wait for.
type lapseFixture struct {
	api    *Api
	db     *gorm.DB
	broker *gorm.DB
	reader *signedFloorReader
	acme   controljournal.Continuity
}

func newLapseFixture(t *testing.T) *lapseFixture {
	t.Helper()
	f := &lapseFixture{api: newPostgresApiOn(t, "dcdispatchfloorlapse")}
	f.api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	scaleJournal(t, f.api)
	f.db = f.api.RDB.DB(core.WithSystemContext(context.Background()))
	const clear = `TRUNCATE control_admission_policies, command_control_floors, control_activation_identities, purged_tenants`
	require.NoError(t, f.db.Exec(clear).Error)
	t.Cleanup(func() { require.NoError(t, f.db.Exec(clear).Error) })
	now := f.now(t)
	reader, statements := signedFloors(t, f.api, signedFloorTenants(2), now)
	f.reader, f.acme = reader, statements["acme"]
	f.broker = f.db.Begin()
	require.NoError(t, f.broker.Error)
	t.Cleanup(func() { f.broker.Rollback() })
	require.NoError(t, f.broker.Create(&commandControlFloor{TenantId: "acme", PlacementEpoch: uint64(f.acme.PlacementEpoch),
		Incarnation: f.acme.Floors.Command, SourceEpoch: f.acme.Floors.Device, Presence: control.FloorPresent, Generation: 8,
		ObservedAt: now.Add(-time.Second)}).Error)
	return f
}

func (f *lapseFixture) now(t *testing.T) time.Time {
	t.Helper()
	now, err := rdb.WallNow(f.db, time.Now)
	require.NoError(t, err)
	return now.UTC().Truncate(time.Microsecond)
}

// lapseDuringTheWait signs acme's statement for a short time, and runs store. It ends the
// broker's transaction only once PostgreSQL reports the upsert waiting for it with the
// statement still good, and the statement has then expired by PostgreSQL's own clock.
func (f *lapseFixture) lapseDuringTheWait(t *testing.T, store func() error) error {
	t.Helper()
	var pid int
	require.NoError(t, f.broker.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	f.acme.Deadline = f.now(t).Add(1500 * time.Millisecond)
	f.reader.sign(t, f.acme)
	done := make(chan error, 1)
	go func() { done <- store() }()
	waiting := func() bool {
		var n int64
		require.NoError(t, f.db.Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE ? = ANY(pg_blocking_pids(pid)) AND wait_event_type = 'Lock'
			AND query LIKE 'INSERT INTO%command_control_floors%'`, pid).Scan(&n).Error)
		return n == 1
	}
	require.Eventually(t, waiting, time.Second, 5*time.Millisecond, "the upsert never waited for the broker")
	require.True(t, f.now(t).Before(f.acme.Deadline), "the statement expired before the wait was seen")
	require.Eventually(t, func() bool { return f.now(t).After(f.acme.Deadline) }, 5*time.Second, 5*time.Millisecond)
	require.True(t, waiting(), "the upsert gave up before the statement expired")
	require.NoError(t, f.broker.Commit().Error)
	return <-done
}

// requireBrokersRow checks that acme still has what the broker stored.
func (f *lapseFixture) requireBrokersRow(t *testing.T) {
	t.Helper()
	var row commandControlFloor
	require.NoError(t, f.db.Where("tenant_id = 'acme'").Take(&row).Error)
	require.EqualValues(t, 8, row.Generation, "the broker's row was overwritten on lapsed evidence")
	require.Nil(t, row.SyncedAt)
}

// The batch cannot see a first insert that is still uncommitted, so it waits for it. A
// statement that lapses during that wait certifies nothing, and costs no other tenant. The
// same holds for the retry of a single row after the statement for the page failed.
func TestPostgresFloorEvidenceLapsesInTheUpsertWait(t *testing.T) {
	for _, single := range []bool{false, true} {
		t.Run(fmt.Sprintf("single row %v", single), func(t *testing.T) {
			f := newLapseFixture(t)
			f.api.floorLockWait = 10 * time.Second
			ctx, stop := context.WithTimeout(core.WithSystemContext(context.Background()), 30*time.Second)
			defer stop()
			observed := func() (all []floorObservation) {
				for _, tenant := range []string{"acme", "peer"} {
					obs, err := f.api.readFloorObservation(core.WithTenant(ctx, tenant), f.reader)
					require.NoError(t, err)
					all = append(all, obs)
				}
				return all
			}
			type upsert struct {
				rows int
				acme bool
				ok   bool
			}
			var upserts []upsert
			failed := false
			require.NoError(t, f.api.ControlJournal.WithFloorRefresh(ctx, 0, func(tx *gorm.DB) error {
				create := tx.Callback().Create()
				if err := create.Before("gorm:create").Register("test:fail_page", func(tx *gorm.DB) {
					if rows, ok := tx.Statement.ReflectValue.Interface().([]commandControlFloor); ok && single && !failed && len(rows) == 2 {
						failed = true
						_ = tx.AddError(errors.New("the page is refused"))
					}
				}); err != nil {
					return err
				}
				return create.After("gorm:create").Register("test:upserts", func(tx *gorm.DB) {
					rows := tx.Statement.ReflectValue.Interface().([]commandControlFloor)
					upserts = append(upserts, upsert{len(rows), rows[0].TenantId == "acme", tx.Error == nil})
				})
			}))
			require.NoError(t, f.lapseDuringTheWait(t, func() error {
				return f.api.ControlJournal.WithFloorRefresh(ctx, 0, func(tx *gorm.DB) error {
					return f.api.writeFloorBatch(ctx, tx, 0, observed())
				})
			}))
			rows := 2
			if single {
				rows = 1
				require.True(t, failed)
			}
			require.Contains(t, upserts, upsert{rows, true, true}, "PostgreSQL never accepted the row that waited")
			require.Equal(t, upsert{1, false, true}, upserts[len(upserts)-1], "the page was not stored again without the lapsed row")
			f.requireBrokersRow(t)
			var peers int64
			require.NoError(t, f.db.Model(&commandControlFloor{}).Where("tenant_id = 'peer' AND synced_at IS NOT NULL").Count(&peers).Error)
			require.EqualValues(t, 1, peers)
		})
	}
}

// A broker fact is stored alone, and its evidence can lapse in the same wait.
func TestPostgresSingleFloorEvidenceLapsesInTheUpsertWait(t *testing.T) {
	f := newLapseFixture(t)
	stored := 0
	db := f.api.ControlJournal.EvidenceDB(core.WithTenant(context.Background(), "acme"), f.api.RDB.EvidencePlacementOf(core.WithTenant(context.Background(), "acme")))
	require.NoError(t, db.Callback().Create().After("gorm:create").Register("test:stored", func(tx *gorm.DB) {
		if tx.Statement.Table == "command_control_floors" && tx.Error == nil {
			stored++
		}
	}))
	ctx, stop := context.WithTimeout(core.WithTenant(context.Background(), "acme"), 30*time.Second)
	defer stop()
	require.ErrorIs(t, f.lapseDuringTheWait(t, func() error {
		return f.api.ObserveControlFloor(f.reader.withProof(ctx, "acme"), f.reader.facts["acme"])
	}), errControlDeferred)
	require.Equal(t, 1, stored, "PostgreSQL never accepted the row that waited")
	f.requireBrokersRow(t)
}

// Locked floors, two uncommitted first inserts, and a free floor fill the page
// before a healthy tenant. Rotation reaches that tenant on a later pass, and
// the free floor beside the blocked writes is refreshed.
func TestPostgresBusyFloorsCannotStarveATenant(t *testing.T) {
	const n = dispatchFloorPage + 1
	api, _, db := floorReplicas(t, "dcdispatchfloorbusy", n)
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	healthy := fmt.Sprintf("floor-%03d", n)
	const beside, blocked = "floor-064", 2 // floor-001 and floor-002
	require.NoError(t, db.Exec(`INSERT INTO command_control_floors
		(tenant_id, placement_epoch, incarnation, presence, generation, coverage_epoch, source_epoch, observed_at, synced_at)
		SELECT tenant_id, 0, 0, 'PRESENT', 1, 0, 0, now() - interval '1 hour', now() - interval '1 hour'
		FROM control_admission_policies WHERE tenant_id > 'floor-002'`).Error)
	lock := db.Begin()
	require.NoError(t, lock.Error)
	defer lock.Rollback()
	require.NoError(t, lock.Exec("SELECT 1 FROM command_control_floors WHERE tenant_id NOT IN ? FOR SHARE", []string{beside, healthy}).Error)
	require.NoError(t, lock.Exec(`INSERT INTO command_control_floors
		(tenant_id, placement_epoch, incarnation, presence, generation, coverage_epoch, source_epoch, observed_at)
		SELECT tenant_id, 0, 0, 'PRESENT', 1, 0, 0, now() FROM control_admission_policies WHERE tenant_id <= 'floor-002'`).Error)
	// Two reads at a time use up the first pass within the page.
	var reads atomic.Int64
	api.ControlEvidence = floorCounter(new(sync.Map), func(context.Context) { reads.Add(1); time.Sleep(20 * time.Millisecond) })
	served := func(tenant string) bool {
		var floor commandControlFloor
		require.NoError(t, db.Where("tenant_id = ?", tenant).Take(&floor).Error)
		return time.Since(floor.ObservedAt) < 30*time.Second
	}
	var scan controlFloorScan
	passes := 0
	// A pass moves the round on by at least one tenant, so the healthy tenant has its turn within
	// one pass per tenant however slowly the reads run. A pass leaves the cursor where it found
	// it in exactly one case: it went all the way round. The tenants that were not refreshed a
	// moment ago are few by then, because the passes before stored the rest, and the last of them
	// is the one the cursor started on. So an unmoved cursor is allowed only after the round has
	// already come back to the start once (a pass ended below where it began), and only for a pass
	// that read someone. A scan that never moves fails at its first pass; a slow runner only needs
	// more passes, and the bound on them, with both tenants served, is the starvation check. The
	// free floor beside the blocked writes is waited for as well as the healthy tenant: a pass
	// that runs out of time rolls its page back, and its tenants wait for the round to come back.
	wrapped := false
	for ; passes < n && !(served(healthy) && served(beside)); passes++ {
		before, readsBefore := scan.enforcing, reads.Load()
		err := api.syncEnforcingFloors(t.Context(), 0, &scan)
		if scan.enforcing == before {
			require.True(t, wrapped, "pass %d did not move the round on before it came back to the start (returned %v)", passes+1, err)
			require.Greater(t, reads.Load(), readsBefore, "pass %d moved nowhere and read no one (returned %v)", passes+1, err)
		}
		wrapped = wrapped || scan.enforcing < before
	}
	require.True(t, served(healthy), "the healthy tenant was never served")
	require.Greater(t, passes, 1, "one pass served the healthy tenant, so the test did not exercise rotation")
	require.True(t, served(beside), "the first inserts took their page with them")
	var stored int64
	require.NoError(t, db.Model(&commandControlFloor{}).Where("tenant_id <= 'floor-002'").Count(&stored).Error)
	require.Zero(t, stored, "the first %d inserts are still uncommitted", blocked)
}

// A batch of first inserts fails while another transaction holds some of them. The
// pass has time for a retry of every row, so the healthy insert must commit in one
// pass even if it is retried last.
func TestPostgresWaitingInsertsCannotStarveATenant(t *testing.T) {
	const n = 9 // Eight contenders cost one batch lock wait and up to eight individual waits.
	api, _, db := floorReplicas(t, "dcdispatchfloorwait", n)
	api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
		return control.ActionDefer
	}
	healthy := fmt.Sprintf("floor-%03d", n)
	broker := db.Begin()
	require.NoError(t, broker.Error)
	defer broker.Rollback()
	require.NoError(t, broker.Exec(`INSERT INTO command_control_floors
		(tenant_id, placement_epoch, incarnation, presence, generation, coverage_epoch, source_epoch, observed_at)
		SELECT tenant_id, 0, 0, 'PRESENT', 1, 0, 0, now() FROM control_admission_policies WHERE tenant_id < ?`, healthy).Error)
	api.ControlEvidence = floorCounter(new(sync.Map), nil)
	var scan controlFloorScan
	// The pass has 500 ms, and the refused waits are the cost of the contenders, so a pass that
	// ran out of time on a slow runner leaves the rest overdue. The worker takes them up on its
	// next tick from the same cursor, and the test runs the passes it would, a few at most.
	// Starvation, the healthy insert never getting its turn, fails all of them.
	var stored []string
	for pass := 0; pass < 3 && len(stored) == 0; pass++ {
		if err := api.syncEnforcingFloors(t.Context(), 0, &scan); err != nil {
			require.ErrorContains(t, err, "deadline exceeded", "only the pass's own time may end it")
		}
		require.NoError(t, db.Model(&commandControlFloor{}).Pluck("tenant_id", &stored).Error)
	}
	require.Equal(t, []string{healthy}, stored)
}

// A floor that another replica has claimed is left to it, and is due again once released.
func TestPostgresFloorClaimBelongsToOneReplica(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchfloorclaim")
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec(`TRUNCATE control_admission_policies, command_control_floors`).Error)
	require.NoError(t, db.Exec(`INSERT INTO control_admission_policies
		(tenant_id, requested, effective, revision, activation_epoch)
		VALUES ('claimed', 'ENFORCE', 'ENFORCE', 3, 17), ('free', 'ENFORCE', 'ENFORCE', 3, 17)`).Error)
	scaleJournal(t, api)
	now := time.Now().UTC()
	api.ControlEvidence = heldClockReader{clock: &now}
	pass := func() []string {
		t.Helper()
		var scan controlFloorScan
		require.NoError(t, api.syncEnforcingFloors(t.Context(), 0, &scan))
		var synced []string
		require.NoError(t, db.Model(&commandControlFloor{}).Where("synced_at IS NOT NULL").Order("tenant_id").Pluck("tenant_id", &synced).Error)
		return synced
	}
	peer := db.Begin()
	require.NoError(t, peer.Error)
	defer peer.Rollback()
	require.NoError(t, peer.Exec("SELECT pg_advisory_xact_lock(hashtextextended('dispatch-floor/claimed', 0))").Error)
	require.Equal(t, []string{"free"}, pass())
	require.NoError(t, peer.Rollback().Error)
	require.Equal(t, []string{"claimed", "free"}, pass())
}

func TestPostgresReplicaVerdictClaimsPartitionWork(t *testing.T) {
	first := newPostgresApiOn(t, "dcdispatchverdictclaims")
	second := NewApi(first.RDB)
	cmds := scaleCommands(t, first, "acme", 3, CommandQueued)
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "acme"), time.Second)
	defer cancel()
	prepared, release := make(chan []uint, 1), make(chan struct{})
	var stop sync.Once
	finish := func() { stop.Do(func() { close(release) }) }
	defer finish()
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- first.withVerdictClaims(ctx, 0, []uint{cmds[0].ID}, func(ids []uint) {
			prepared <- ids
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
	}()
	select {
	case got := <-prepared:
		require.Equal(t, []uint{cmds[0].ID}, got)
	case err := <-firstDone:
		t.Fatalf("first replica did not claim its command: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var other []uint
	require.NoError(t, second.withVerdictClaims(ctx, 0, []uint{cmds[2].ID, cmds[0].ID, cmds[1].ID}, func(ids []uint) {
		other = ids
	}))
	require.Equal(t, []uint{cmds[2].ID, cmds[1].ID}, other)
	finish()
	require.NoError(t, <-firstDone)
	require.NoError(t, second.withVerdictClaims(ctx, 0, []uint{cmds[0].ID}, func(ids []uint) {
		other = ids
	}))
	require.Equal(t, []uint{cmds[0].ID}, other, "a completed transaction releases the replica work claim")
}

func verdictReplicas(t *testing.T, instance string) ([]*Api, *gorm.DB) {
	t.Helper()
	first := newPostgresApiOn(t, instance)
	peer := &rdb.RdbManager{Microservice: first.RDB.Microservice, InstanceConfig: first.RDB.InstanceConfig, Migrations: Migrations}
	require.NoError(t, peer.ExecuteInitialize(t.Context()))
	replicas := []*Api{first, NewApi(peer)}
	db := first.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec(`TRUNCATE control_admission_policies, control_activation_identities, control_activation_releases,
		command_control_floors, command_control_verdicts`).Error)
	return replicas, db
}

func enforceVerdictReplicas(t *testing.T, db *gorm.DB, replicas []*Api) {
	t.Helper()
	require.NoError(t, db.Exec(`INSERT INTO control_activation_identities
		SELECT DISTINCT tenant_id,1,0,0,0,17,3,'a','ENFORCE',sha256('binding'),'RELEASED',now(),now(),now() FROM commands;
		INSERT INTO control_activation_releases
		SELECT DISTINCT tenant_id,1,0,0,0,17,3,'a','ENFORCE',sha256('binding'),sha256('release'),'release'::bytea,now() FROM commands;
		INSERT INTO control_admission_policies SELECT DISTINCT tenant_id,'ENFORCE','ENFORCE',3,now(),17 FROM commands;
		INSERT INTO command_control_floors SELECT DISTINCT tenant_id,0,0,'PRESENT',7,4,0,now(),now() FROM commands`).Error)

	// An enforcing build also asks each replica for the released owner of the activation.
	if control.Enforced {
		installReleasedCommandOwner(t, db, 17, 3)
		for _, api := range replicas {
			releaseForTest(t, api, 17, 3)
		}
	}
	for _, api := range replicas {
		scaleJournal(t, api)
		api.commandBoundary = func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action {
			return control.ActionDefer
		}
	}
}

func TestPostgresVerdictTailAfter512Stalls(t *testing.T) {
	replicas, db := verdictReplicas(t, "dcdispatchverdicttail")
	for i := range 512 {
		scaleCommands(t, replicas[0], fmt.Sprintf("0-%04d", i), 1, CommandQueued)
	}
	healthy := scaleCommands(t, replicas[0], "acme", 1, CommandQueued)[0]
	enforceVerdictReplicas(t, db, replicas)
	checkVerdictTail(t, 512, healthy, replicas...)
}

// The next tenant can be outside the first 4096 commands and outside
// the first 4096 tenants. Explain the actual discovery statement, with
// the planner's normal settings, against the migrated indexes.
func TestPostgresVerdictCursorBeforeLimit(t *testing.T) {
	replicas, db := verdictReplicas(t, "dcdispatchverdictlimit")
	// The enqueue guard holds a lock per tenant until commit. Keep each
	// statement below the default PostgreSQL lock table capacity.
	const stalled, batch = 4 * dispatchFloorCapacity, 1024
	for start := 1; start <= stalled; start += batch {
		require.NoError(t, db.Exec(`INSERT INTO commands
		(tenant_id, created_at, token, device_token, name, status, origin_class, control_kind)
		SELECT '0-' || lpad(n::text, 5, '0'), now(), 'cmd', 'lamp', 'dim', 'QUEUED', 'MANUAL', 'DIRECT'
		FROM generate_series(?::int, ?::int) n`, start, start+batch-1).Error)
	}
	api := replicas[0]
	healthy := scaleCommands(t, api, "acme", 1, CommandQueued)[0]
	enforceVerdictReplicas(t, db, replicas)
	page, text := explainVerdictDiscovery(t, api, db, "acme", "0-04096")
	require.Equal(t, "0-04097", page[0].TenantId)
	require.Regexp(t, "Index.* on control_admission_policies", text)
	require.Regexp(t, "Index.* on commands ", text)

	page, err := api.ControlJournal.EnforcingDispatchLocators(t.Context(), 0, fmt.Sprintf("0-%05d", stalled), dispatchFloorCapacity, allActive, verdictKeep(time.Now()))
	require.NoError(t, err)
	require.Len(t, page, dispatchFloorCapacity)
	require.Equal(t, controljournal.DispatchCommandLocator{TenantId: "acme", ID: healthy.ID}, page[0])
	require.Equal(t, "0-00001", page[1].TenantId, "wrap inside the same snapshot")
}

// One campaign can dwarf the entire discovery budget. Exercise the same
// migrated schema and statement as the many-tenant case.
func TestPostgresVerdictLargeCampaign(t *testing.T) {
	replicas, db := verdictReplicas(t, "dcdispatchverdictcampaign")
	const size = 100_000
	require.NoError(t, db.Exec(`INSERT INTO commands
		(tenant_id, created_at, token, device_token, name, status, origin_class, control_kind)
		SELECT 'campaign', now(), 'cmd-' || n, 'lamp-' || n, 'dim', 'QUEUED', 'MANUAL', 'DIRECT'
		FROM generate_series(1, ?::int) n`, size).Error)
	api := replicas[0]
	enforceVerdictReplicas(t, db, replicas)
	_, text := explainVerdictDiscovery(t, api, db, "campaign", "")
	require.Regexp(t, fmt.Sprintf("WindowAgg .*actual rows=%d ", dispatchFloorCapacity), text)
}

func explainVerdictDiscovery(t *testing.T, api *Api, db *gorm.DB, tenant, after string) ([]controljournal.DispatchCommandLocator, string) {
	t.Helper()
	require.NoError(t, db.Exec(`ANALYZE commands; ANALYZE control_admission_policies;
		ANALYZE control_activation_identities; ANALYZE command_control_floors; ANALYZE command_control_verdicts`).Error)

	evidence := api.ControlJournal.EvidenceDB(core.WithTenant(t.Context(), tenant))
	var query string
	const hook = "test:verdict_plan"
	require.NoError(t, evidence.Callback().Row().Before("gorm:row").Register(hook, func(tx *gorm.DB) {
		query = tx.Dialector.Explain(tx.Statement.SQL.String(), tx.Statement.Vars...)
	}))
	defer evidence.Callback().Row().Remove(hook)
	page, err := api.ControlJournal.EnforcingDispatchLocators(t.Context(), 0, after, dispatchFloorCapacity, allActive, verdictKeep(time.Now()))
	require.NoError(t, err)
	require.Len(t, page, dispatchFloorCapacity)
	var plan []string
	require.NoError(t, db.Raw("EXPLAIN (ANALYZE, BUFFERS, COSTS OFF, TIMING OFF) "+query).Scan(&plan).Error)
	text := strings.Join(plan, "\n")
	t.Log(text)
	return page, text
}

// Two replicas run the priority pass over the same tenants at the same moment. The first
// question of each waits for the other's, so the passes do overlap. A command that one
// replica is asking about is never asked about by the other, and none is left out.
func TestPostgresReplicasNeverAskTogether(t *testing.T) {
	replicas, db := verdictReplicas(t, "dcdispatchverdictrace")
	first := replicas[0]
	const tenants, each = 4, 3
	for i := range tenants {
		// Enqueued before the tenant is enforced, so no admission is needed.
		scaleCommands(t, first, fmt.Sprintf("race-%d", i), each, CommandQueued)
	}
	enforceVerdictReplicas(t, db, replicas)
	var mu sync.Mutex
	asking := make(map[string]bool)
	var together []string
	arrived := make(chan struct{}, len(replicas))
	both := make(chan struct{})
	go func() {
		for range replicas {
			<-arrived
		}
		close(both)
	}()
	for _, api := range replicas {
		var once sync.Once
		api.ControlEvidence = readerFunc(func(ctx context.Context, devices []string) (ControlEvidenceAnswer, error) {
			tenant, _ := core.TenantFromContext(ctx)
			mu.Lock()
			for _, device := range devices {
				key := tenant + "/" + device
				if asking[key] {
					together = append(together, key)
				}
				asking[key] = true
			}
			mu.Unlock()
			defer func() {
				mu.Lock()
				defer mu.Unlock()
				for _, device := range devices {
					delete(asking, tenant+"/"+device)
				}
			}()
			once.Do(func() { arrived <- struct{}{} })
			select {
			case <-both:
			case <-ctx.Done(): // The turn ended first. The next pass asks again.
				return ControlEvidenceAnswer{}, ctx.Err()
			}
			answer := ControlEvidenceAnswer{Decisions: make(map[string]control.Decision)}
			for _, device := range devices {
				now := time.Now().UTC().Truncate(time.Microsecond)
				v := commandControlVerdict{ReadAt: now, RefreshAfter: now.Add(time.Minute), Generation: 7, CoverageEpoch: 4,
					Decision: control.Decision{Result: control.OutcomeAdmitted, Reason: control.ReasonNone}}
				stampReadinessDecision(&v)
				answer.Decisions[device] = v.Decision
			}
			return answer, nil
		})
	}
	require.Eventually(t, func() bool {
		var passes sync.WaitGroup
		for _, api := range replicas {
			var scan dispatchScan
			passes.Go(func() { api.syncEnforcingVerdicts(t.Context(), 0, &scan, []string{CommandQueued.String()}) })
		}
		passes.Wait()
		var stored int64
		err := db.Model(&commandControlVerdict{}).
			Where("activation_epoch = 17 AND policy_revision = 3 AND decision::jsonb->>'Result' = 'ADMITTED'").Count(&stored).Error
		return err == nil && stored == tenants*each
	}, 30*time.Second, 50*time.Millisecond, "a replica skipped work that its peer did not do")
	select {
	case <-both:
	default:
		t.Fatal("the replicas never overlapped")
	}
	require.Empty(t, together, "two replicas asked about one command at the same time")

	// A failed read leaves a verdict that still holds, and replaces one that has lapsed.
	// This replica's clock stands still, and it has no turn to keep.
	now := time.Now().UTC().Truncate(time.Microsecond)
	first.dispatchNow = func() time.Time { return now }
	first.ControlEvidence = readerFunc(func(context.Context, []string) (ControlEvidenceAnswer, error) {
		return ControlEvidenceAnswer{}, errors.New("unavailable")
	})
	var ids []uint
	require.NoError(t, db.Model(&Command{}).Where("tenant_id = 'race-0'").Pluck("id", &ids).Error)
	for _, c := range []struct {
		expiry  time.Time
		unknown int64
	}{{now.Add(time.Microsecond), 0}, {now, each}} {
		require.NoError(t, db.Exec(`UPDATE command_control_verdicts SET decision = jsonb_set(decision::jsonb, '{Result}', '"ADMITTED"'),
			read_at = ?, refresh_after = ? WHERE tenant_id = 'race-0'`, now.Add(-time.Second), c.expiry).Error)
		asked, _ := first.syncDispatchTenant(core.WithTenant(t.Context(), "race-0"), 0, ids, now, &failedTurns{})
		require.Len(t, asked, 1)
		var unknown int64
		require.NoError(t, db.Model(&commandControlVerdict{}).Where("tenant_id = 'race-0' AND decision::jsonb->>'Result' = 'UNKNOWN'").Count(&unknown).Error)
		require.Equal(t, c.unknown, unknown, "verdicts that lapse at %s, read at %s", c.expiry, now)
	}
}

// floorReplicas are two pools on one database with n enforcing tenants and no floors.
func floorReplicas(t *testing.T, instance string, n int) (first, second *Api, db *gorm.DB) {
	t.Helper()
	first = newPostgresApiOn(t, instance)
	peer := &rdb.RdbManager{Microservice: first.RDB.Microservice, InstanceConfig: first.RDB.InstanceConfig, Migrations: Migrations}
	require.NoError(t, peer.ExecuteInitialize(t.Context()))
	second = NewApi(peer)
	scaleJournal(t, first)
	scaleJournal(t, second)
	db = first.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec(`TRUNCATE control_admission_policies, command_control_floors`).Error)
	require.NoError(t, db.Exec(`INSERT INTO control_admission_policies (tenant_id, requested, effective, revision, activation_epoch)
		SELECT 'floor-' || lpad(n::text, 3, '0'), 'ENFORCE', 'ENFORCE', 3, 17 FROM generate_series(1, ?) n`, n).Error)
	return first, second, db
}

// floorCounter counts the reads of each tenant. The hook runs inside every read.
func floorCounter(reads *sync.Map, hook func(context.Context)) floorScaleReader {
	return floorScaleReader{nil, func(ctx context.Context) (control.ClaimFloor, error) {
		tenant, _ := core.TenantFromContext(ctx)
		count, _ := reads.LoadOrStore(tenant, new(atomic.Int32))
		count.(*atomic.Int32).Add(1)
		if hook != nil {
			hook(ctx)
		}
		if err := ctx.Err(); err != nil {
			return control.ClaimFloor{}, err
		}
		return control.ClaimFloor{Tenant: tenant, Presence: control.FloorPresent, Generation: 7, ObservedAt: time.Now()}, nil
	}}
}

func requireEachFloorReadOnce(t *testing.T, db *gorm.DB, reads *sync.Map, n int) {
	t.Helper()
	var stored int64
	require.NoError(t, db.Model(&commandControlFloor{}).Where("synced_at IS NOT NULL").Count(&stored).Error)
	require.EqualValues(t, n, stored)
	reads.Range(func(tenant, count any) bool {
		require.EqualValues(t, 1, count.(*atomic.Int32).Load(), "reads of %s", tenant)
		return true
	})
}

// Two replicas run the floor pass at once, and no floor is read twice.
func TestPostgresFloorReplicasRace(t *testing.T) {
	t.Run("a peer passes while one replica reads", func(t *testing.T) {
		const n = 6
		first, second, db := floorReplicas(t, "dcdispatchfloorrace", n)
		// On a slow machine the peer's pass can outlast the read. Then start again.
		for attempt := 0; ; attempt++ {
			require.Less(t, attempt, 20, "the peer's pass always outlasted one read")
			require.NoError(t, db.Exec("TRUNCATE command_control_floors").Error)
			var reads sync.Map
			var once sync.Once
			var peerErr error
			second.ControlEvidence = floorCounter(&reads, nil)
			first.ControlEvidence = floorCounter(&reads, func(context.Context) {
				// The whole pass of the peer happens inside this replica's first read.
				once.Do(func() {
					var scan controlFloorScan
					peerErr = second.syncEnforcingFloors(t.Context(), 0, &scan)
				})
			})
			var scan controlFloorScan
			err := first.syncEnforcingFloors(t.Context(), 0, &scan)
			require.NoError(t, peerErr)
			var stored int64
			require.NoError(t, db.Model(&commandControlFloor{}).Count(&stored).Error)
			if err != nil || stored != n {
				continue
			}
			requireEachFloorReadOnce(t, db, &reads, n)
			return
		}
	})
	t.Run("a replica claims what its peer has just done", func(t *testing.T) {
		const n = 6
		first, second, db := floorReplicas(t, "dcdispatchfloorrace", n)
		var reads sync.Map
		first.ControlEvidence, second.ControlEvidence = floorCounter(&reads, nil), floorCounter(&reads, nil)
		// The second replica has ranked its work. The first does all of it before the
		// second asks for its claims, so those succeed.
		ranked, done := false, false
		store := func(tx *gorm.DB) {
			sql := tx.Statement.SQL.String()
			if strings.Contains(sql, "control_admission_policies") {
				ranked = true
			}
			if ranked && !done && strings.Contains(sql, "pg_try_advisory_xact_lock") {
				done = true
				var scan controlFloorScan
				require.NoError(t, first.syncEnforcingFloors(t.Context(), 0, &scan))
			}
		}
		require.NoError(t, second.ControlJournal.WithFloorRefresh(t.Context(), 0, func(tx *gorm.DB) error {
			return tx.Callback().Row().Before("gorm:row").Register("test:peer_first", store)
		}))
		var scan controlFloorScan
		require.NoError(t, second.syncEnforcingFloors(t.Context(), 0, &scan))
		require.True(t, done, "the replicas never met")
		requireEachFloorReadOnce(t, db, &reads, n)
	})
	t.Run("free running", func(t *testing.T) {
		const n = 3 * dispatchFloorPage
		first, second, db := floorReplicas(t, "dcdispatchfloorrace", n)
		var reads sync.Map
		var passes sync.WaitGroup
		start := make(chan struct{})
		for _, api := range []*Api{first, second} {
			api.ControlEvidence = floorCounter(&reads, nil)
			passes.Go(func() {
				<-start
				var scan controlFloorScan
				_ = api.syncEnforcingFloors(t.Context(), 0, &scan)
			})
		}
		close(start)
		passes.Wait()
		reads.Range(func(tenant, count any) bool {
			require.EqualValues(t, 1, count.(*atomic.Int32).Load(), "reads of %s", tenant)
			return true
		})
		require.Eventually(t, func() bool {
			var scan controlFloorScan
			_ = first.syncEnforcingFloors(t.Context(), 0, &scan)
			var stored int64
			err := db.Model(&commandControlFloor{}).Where("synced_at IS NOT NULL").Count(&stored).Error
			return err == nil && stored == n
		}, 30*time.Second, 10*time.Millisecond)
	})
}

// A claim covers one page, so that a peer can take the next.
func TestPostgresFloorClaimCoversOnlyItsPage(t *testing.T) {
	first, _, db := floorReplicas(t, "dcdispatchfloorpage", dispatchFloorPage+40)
	var reads sync.Map
	var once sync.Once
	var claims int64
	first.ControlEvidence = floorCounter(&reads, func(context.Context) {
		once.Do(func() {
			require.NoError(t, db.Raw(`SELECT count(*) FROM pg_locks WHERE locktype = 'advisory'
				AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&claims).Error)
		})
	})
	var scan controlFloorScan
	_ = first.syncEnforcingFloors(t.Context(), 0, &scan)
	require.EqualValues(t, dispatchFloorPage, claims)
}

// A frozen replica neither works nor ends its transaction. PostgreSQL ends it after one tick.
func TestPostgresFrozenReplicaLosesItsClaims(t *testing.T) {
	first := newPostgresApiOn(t, "dcdispatchverdictclaims")
	second := NewApi(first.RDB)
	cmd := scaleCommands(t, first, "acme", 1, CommandQueued)[0]
	ctx := core.WithTenant(t.Context(), "acme")
	claimed, thaw, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		ended <- first.withVerdictClaims(ctx, 0, []uint{cmd.ID}, func([]uint) {
			close(claimed)
			<-thaw
		})
	}()
	<-claimed
	require.Eventually(t, func() bool {
		var got []uint
		err := second.withVerdictClaims(ctx, 0, []uint{cmd.ID}, func(ids []uint) { got = ids })
		return err == nil && len(got) == 1
	}, 15*time.Second, 50*time.Millisecond)
	close(thaw)
	require.Error(t, <-ended, "its transaction was ended under it")
}

func TestPostgresExpiryPassesLockedHead(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchlockedhead")
	scaleJournal(t, api)
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec("TRUNCATE command_control_verdicts").Error)
	require.NoError(t, db.Exec(`INSERT INTO command_control_verdicts
		(tenant_id, placement_epoch, incarnation, command_id, token, created_at, status, device,
		 point, generation, coverage_epoch, source_epoch, read_at, refresh_after, decision)
		SELECT CASE WHEN n <= ? THEN 'locked' ELSE 'free-' || n END, 0, 0, n, 'cmd-' || n,
		 now(), 'QUEUED', 'lamp', 'dim', 0, 0, 0, now(), now() - interval '1 hour' + n * interval '1 second', '{}'
		FROM generate_series(1, ?::int) n`, dispatchFloorPage, 3*dispatchFloorPage).Error)
	lock := db.Begin()
	require.NoError(t, lock.Error)
	defer lock.Rollback()
	require.NoError(t, lock.Exec("SELECT 1 FROM command_control_verdicts WHERE tenant_id = 'locked' FOR UPDATE").Error)

	// Cut a page after the first delete commits, while the second still holds
	// its row. Even a fast server must exercise the next tick after cancellation.
	evidence := api.ControlJournal.EvidenceShardDB(core.WithTenant(t.Context(), "locked"), 0)
	const hook = "test:cut_expiry_page"
	deletes := 0
	var cut error
	require.NoError(t, evidence.Callback().Delete().After("gorm:delete").Before("gorm:commit_or_rollback_transaction").
		Register(hook, func(tx *gorm.DB) {
			if tx.RowsAffected != 1 {
				return
			}
			deletes++
			if deletes == 2 {
				<-tx.Statement.Context.Done()
				cut = tx.Statement.Context.Err()
			}
		}))
	defer evidence.Callback().Delete().Remove(hook)

	// A slow runner removes only a few rows per tick, so tick until none is left.
	// Several ticks in a row that remove nothing mean the page is stuck behind
	// the locked head, which is the defect this test exists to catch.
	const maxTicks, maxStalled = 60, 5
	var free, held int64
	previous, stalled := int64(2*dispatchFloorPage), 0
	for tick := range maxTicks {
		// As in production, discovery uses the auxiliary connection first.
		_, err := api.ControlJournal.DispatchCommandUpperID(t.Context(), 0)
		require.NoError(t, err)
		start := time.Now()
		ctx, stop := context.WithTimeout(t.Context(), dispatchFloorWriteTime)
		api.expireDispatchVerdicts(ctx, 0, start)
		stop()
		elapsed := time.Since(start)
		// A client deadline can return before PostgreSQL releases the cancelled
		// discovery page or delete. A plain count sees those rows even though
		// SKIP LOCKED cannot. Between ticks, wait for every non-head row and
		// release them all at statement end. Never skip one in the assertion.
		probe, cancel := context.WithTimeout(db.Statement.Context, dispatchFloorInterval)
		err = db.WithContext(probe).Raw(`SELECT count(*) FROM (
			SELECT 1 FROM command_control_verdicts WHERE tenant_id <> 'locked' FOR UPDATE
		) AS remaining`).Scan(&free).Error
		cancel()
		require.NoError(t, err)
		t.Logf("tick %d took %v, %d unlocked rows left", tick, elapsed, free)
		if free == 0 {
			break
		}
		if free >= previous {
			stalled++
			require.Less(t, stalled, maxStalled, "%d ticks in a row removed no unlocked row", maxStalled)
		} else {
			stalled = 0
		}
		previous = free
	}
	require.Zero(t, free)
	require.ErrorIs(t, cut, context.DeadlineExceeded, "the deadline must interrupt a delete")
	require.NoError(t, db.Model(&commandControlVerdict{}).Where("tenant_id = 'locked'").Count(&held).Error)
	require.EqualValues(t, dispatchFloorPage, held)
}

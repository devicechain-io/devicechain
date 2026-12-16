// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The default gate checks the generated PostgreSQL update. The integration
// suite checks the actual wait and both outcomes of the blocking transaction.
func TestRetirementLocksTheLiveBatch(t *testing.T) {
	db, _ := commandUsageDB(t)
	api := NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(t.Context(), "acme")
	sql := db.ToSQL(func(_ *gorm.DB) *gorm.DB {
		return api.releasableClaim(ctx, "id = ?", []any{1}).
			Session(&gorm.Session{DryRun: true, SkipDefaultTransaction: true}).Update("status", CommandParked.String())
	})
	require.Regexp(t, `EXISTS \(SELECT 1 FROM "command_batches" .*cancelled_at IS NULL.* FOR SHARE\)`, sql)
}

func TestCancelCommitBetweenParkCheckAndUpdate(t *testing.T) {
	testCancelDuringRetirement(t, func(t *testing.T) (*Api, *Api) {
		api := newBatchTestApi(t)
		return api, api
	})
}

func testCancelDuringRetirement(t *testing.T, replicas func(*testing.T) (*Api, *Api)) {
	for _, target := range []CommandStatus{CommandParked, CommandQueued} {
		t.Run(target.String(), func(t *testing.T) {
			a, b := replicas(t)
			ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), "A"), 10*time.Second)
			defer cancel()
			batch := seedBatchWithCommands(t, a, ctx, "fleet", map[string]string{"pump": CommandQueued.String()})
			cmd := commandRow(t, a, ctx, "cmd-pump")
			nonce, won, err := a.MarkSent(ctx, cmd.ID)
			require.NoError(t, err)
			require.True(t, won)

			// Commit cancellation after any preliminary checks, immediately before
			// the write that would make the command dispatchable again.
			var result *BatchCancellation
			hook := func(tx *gorm.DB) {
				values, _ := tx.Statement.Dest.(map[string]any)
				if tx.Statement.Table != "commands" || values["status"] != target.String() {
					return
				}
				var err error
				result, err = b.CancelCommandBatch(ctx, batch)
				if err != nil {
					tx.AddError(err)
				}
			}
			require.NoError(t, a.RDB.Database.Callback().Update().Before("gorm:begin_transaction").
				Register("test:cancel-before-retirement", hook))

			var landed CommandStatus
			var moved bool
			if target == CommandParked {
				landed, moved, err = a.ParkClaim(ctx, cmd.Token, nonce)
			} else {
				landed, moved, err = a.ReleaseClaim(ctx, cmd.ID, nonce)
			}
			require.NoError(t, err)
			require.NotNil(t, result, "cancellation did not run")
			require.Equal(t, 1, result.AlreadySent)
			assert.True(t, moved)
			assert.Equal(t, CommandCancelled, landed)
			row := commandRow(t, a, ctx, cmd.Token)
			assert.Equal(t, CommandCancelled.String(), row.Status)
			assert.Equal(t, OutcomeNotDelivered.String(), row.Outcome.String)
			assert.False(t, row.SentTime.Valid)
			drain, err := a.DrainableCommands(ctx, cmd.DeviceToken, 1)
			require.NoError(t, err)
			assert.Empty(t, drain)
			_, won, err = a.MarkSentByToken(ctx, cmd.Token)
			require.NoError(t, err)
			assert.False(t, won, "cancelled command was claimed again")
		})
	}
}

// Reproduce v1.16's two separate writes. Its cancellation check misses,
// cancellation commits while the command is SENT, then the old dispatcher
// puts it back. The successful stale UPDATE is the negative control.
func TestSweepRepairsLegacyDispatchAfterBatchCancel(t *testing.T) {
	for _, target := range []CommandStatus{CommandQueued, CommandParked, CommandHeld} {
		t.Run(target.String(), func(t *testing.T) {
			api := newBatchTestApi(t)
			api.BatchMetrics = observableBatchMetrics()
			ctx := core.WithTenant(t.Context(), "A")
			sys := core.WithSystemContext(t.Context())
			batch := seedBatchWithCommands(t, api, ctx, "fleet", map[string]string{
				"pump": CommandSent.String(), "inflight": CommandSent.String(), "done": CommandSuccessful.String(),
			})
			cmd := commandRow(t, api, ctx, "cmd-pump")
			legacy := target
			if target == CommandHeld {
				legacy = CommandQueued
			}
			where, args := "id = ?", []any{cmd.ID}
			if target == CommandParked {
				where, args = "token = ? AND dispatch_nonce = ?", []any{cmd.Token, cmd.DispatchNonce.String}
			}
			stopped, err := api.stopCancelledBatchCommand(ctx, where, args)
			require.NoError(t, err)
			require.False(t, stopped)
			result, err := api.CancelCommandBatch(ctx, batch)
			require.NoError(t, err)
			require.Equal(t, 2, result.AlreadySent)
			require.Zero(t, result.Cancelled)

			stale := api.RDB.DB(ctx).Model(&Command{}).Where(where, args...).
				Where("status = ?", CommandSent.String()).
				Updates(map[string]any{"status": legacy.String(), "sent_time": sql.NullTime{}})
			require.NoError(t, stale.Error)
			require.EqualValues(t, 1, stale.RowsAffected)
			require.Equal(t, legacy.String(), statusByToken(t, api, ctx, cmd.Token))

			// A legacy queue entry can also have been held by the presence gate.
			if target == CommandHeld {
				held, err := api.HoldCommand(ctx, cmd.ID)
				require.NoError(t, err)
				require.True(t, held)
			}

			pending, err := api.PendingCommands(sys)
			require.NoError(t, err)
			assert.Empty(t, pending)
			queued, err := api.QueuedCommandsForDevice(ctx, cmd.DeviceToken, 1)
			require.NoError(t, err)
			assert.Empty(t, queued)
			drain, err := api.DrainableCommands(ctx, cmd.DeviceToken, 1)
			require.NoError(t, err)
			assert.Empty(t, drain)

			// Even a dispatcher holding a stale candidate must lose before repair.
			_, won, err := api.MarkSent(ctx, cmd.ID)
			require.NoError(t, err)
			require.False(t, won)
			_, won, err = api.MarkSentByToken(ctx, cmd.Token)
			require.NoError(t, err)
			require.False(t, won)

			seedBatchWithCommands(t, api, ctx, "live", map[string]string{"other": target.String()})
			for range 2 {
				expired, _, err := api.ExpireStale(sys, time.Now())
				require.NoError(t, err)
				require.Zero(t, expired)
				row := commandRow(t, api, ctx, cmd.Token)
				require.Equal(t, CommandCancelled.String(), row.Status)
				assert.Equal(t, OutcomeNotDelivered.String(), row.Outcome.String)
				assert.Equal(t, 1.0, counterValue(t, api.BatchMetrics.cancels, "reconciled"))
			}
			assert.Equal(t, target.String(), statusByToken(t, api, ctx, "cmd-other"))
			assert.Equal(t, CommandSent.String(), statusByToken(t, api, ctx, "cmd-inflight"))
			assert.Equal(t, CommandSuccessful.String(), statusByToken(t, api, ctx, "cmd-done"))
			var receipt CommandBatch
			require.NoError(t, api.RDB.DB(ctx).First(&receipt, batch.ID).Error)
			assert.Equal(t, sql.NullInt32{Valid: true}, receipt.CancelledCount)
			_, won, err = api.MarkSentByToken(ctx, "cmd-other")
			require.NoError(t, err)
			require.True(t, won)
		})
	}
}

// The repair covers recent cancellations of undelivered rows only. A row the
// device was seen to have keeps its delivery, and a batch cancelled before the
// horizon is no longer walked. The undelivered recent row is the control.
func TestSweepRepairSkipsDeliveredAndOldCancellations(t *testing.T) {
	api := newBatchTestApi(t)
	api.BatchMetrics = observableBatchMetrics()
	ctx := core.WithTenant(t.Context(), "A")
	sys := core.WithSystemContext(t.Context())
	recent := seedBatchWithCommands(t, api, ctx, "recent", map[string]string{
		"plain": CommandSent.String(), "seen": CommandSent.String(),
	})
	old := seedBatchWithCommands(t, api, ctx, "old", map[string]string{"stale": CommandSent.String()})
	for _, batch := range []*CommandBatch{recent, old} {
		_, err := api.CancelCommandBatch(ctx, batch)
		require.NoError(t, err)
	}
	require.NoError(t, api.RDB.DB(ctx).Model(&CommandBatch{}).Where("id = ?", old.ID).
		Update("cancelled_at", time.Now().Add(-reconcileHorizon-time.Minute)).Error)
	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("token IN ?", []string{"cmd-plain", "cmd-seen", "cmd-stale"}).
		Updates(map[string]any{"status": CommandParked.String(), "sent_time": sql.NullTime{}}).Error)
	require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("token = ?", "cmd-seen").
		Update("delivered_time", time.Now()).Error)

	_, _, err := api.ExpireStale(sys, time.Now())
	require.NoError(t, err)
	assert.Equal(t, CommandCancelled.String(), statusByToken(t, api, ctx, "cmd-plain"))
	assert.Equal(t, CommandParked.String(), statusByToken(t, api, ctx, "cmd-seen"))
	assert.Equal(t, CommandParked.String(), statusByToken(t, api, ctx, "cmd-stale"))
	assert.Equal(t, 1.0, counterValue(t, api.BatchMetrics.cancels, "reconciled"))
	for _, token := range []string{"cmd-seen", "cmd-stale"} {
		_, won, err := api.MarkSentByToken(ctx, token)
		require.NoError(t, err)
		require.False(t, won, "an upgraded claim still refuses %s", token)
	}
}

// seedBatchWithCommands creates a batch and one command per (deviceToken, status) pair.
func seedBatchWithCommands(t *testing.T, api *Api, ctx context.Context, token string,
	statuses map[string]string) *CommandBatch {
	t.Helper()
	batch := &CommandBatch{Name: "reboot", TargetKind: BatchTargetDeviceList.String()}
	batch.Token = token
	if err := api.RDB.DB(ctx).Create(withOriginClass(batch)).Error; err != nil {
		t.Fatalf("seed batch: %v", err)
	}
	for device, status := range statuses {
		cmd := &Command{
			DeviceToken: device,
			Name:        "reboot",
			Status:      status,
			BatchId:     sql.NullInt64{Int64: int64(batch.ID), Valid: true},
			BatchToken:  sql.NullString{String: token, Valid: true},
		}
		cmd.Token = "cmd-" + device
		if status == CommandSent.String() {
			cmd.DispatchNonce = sql.NullString{String: newDispatchNonce(), Valid: true}
		}
		if err := api.RDB.DB(ctx).Create(withOriginClass(cmd)).Error; err != nil {
			t.Fatalf("seed command %s: %v", device, err)
		}
	}
	return batch
}

// statusByToken RETURNS a command's status rather than asserting it.
//
// assertStatus in api_test.go is the assert-and-abort form and is the right helper for
// most callers. This one exists because several assertions here need to explain WHY a
// particular status is wrong — "a batch cancel must not touch SENT" carries the whole
// argument, and a generic "status = X, want Y" does not — and because a test checking
// four rows should report all four rather than stopping at the first.
func statusByToken(t *testing.T, api *Api, ctx context.Context, commandToken string) string {
	t.Helper()
	matches, err := api.CommandsByToken(ctx, []string{commandToken})
	if err != nil {
		t.Fatalf("read %s: %v", commandToken, err)
	}
	if len(matches) != 1 {
		t.Fatalf("expected 1 row for %s, got %d", commandToken, len(matches))
	}
	return matches[0].Status
}

// TestCancelBatchTakesOnlyWhatHasNotGoneOut is the central contract, and it asserts on the
// ROWS as well as the counts.
//
// 🔴 THE ROW ASSERTIONS ARE THE POINT, NOT BELT-AND-BRACES. A cancel that wrongly took
// SENT would still report alreadySent=0 and cancelled=3 — internally consistent, and
// indistinguishable from correct behaviour by counts alone. The only thing that catches it
// is asking the sent row what state it is in afterwards.
func TestCancelBatchTakesOnlyWhatHasNotGoneOut(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := core.WithTenant(context.Background(), "A")

	batch := seedBatchWithCommands(t, api, ctx, "nightly-reboot", map[string]string{
		"queued-1": CommandQueued.String(),
		"held-1":   CommandHeld.String(),
		"sent-1":   CommandSent.String(),
		"done-1":   CommandSuccessful.String(),
		"gone-1":   CommandExpired.String(),
	})

	result, err := api.CancelCommandBatch(ctx, batch)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}

	if result.Cancelled != 2 {
		t.Errorf("cancelled = %d, want 2 (the queued and the held one)", result.Cancelled)
	}
	if result.AlreadySent != 1 {
		t.Errorf("alreadySent = %d, want 1", result.AlreadySent)
	}
	if result.AlreadyFinished != 2 {
		t.Errorf("alreadyFinished = %d, want 2 (successful + expired)", result.AlreadyFinished)
	}
	if result.Matched != 5 {
		t.Errorf("matched = %d, want 5", result.Matched)
	}

	// The negative control: the sent command must be UNTOUCHED. Its device already has
	// the command and will act on it; recording it as cancelled would say the fleet was
	// stopped when part of it was not.
	if got := statusByToken(t, api, ctx, "cmd-sent-1"); got != CommandSent.String() {
		t.Errorf("the sent command is now %s; a batch cancel must not touch SENT", got)
	}
	if got := statusByToken(t, api, ctx, "cmd-done-1"); got != CommandSuccessful.String() {
		t.Errorf("a finished command was rewritten to %s", got)
	}
	for _, token := range []string{"cmd-queued-1", "cmd-held-1"} {
		if got := statusByToken(t, api, ctx, token); got != CommandCancelled.String() {
			t.Errorf("%s is %s, want CANCELLED", token, got)
		}
	}
}

// TestCancelBatchStampsTheRecordFirstWins pins D8's semantics in both directions.
func TestCancelBatchStampsTheRecordFirstWins(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := core.WithTenant(context.Background(), "A")

	batch := seedBatchWithCommands(t, api, ctx, "fleet-push", map[string]string{
		"queued-1": CommandQueued.String(),
		"queued-2": CommandQueued.String(),
		"sent-1":   CommandSent.String(),
	})

	first, err := api.CancelCommandBatch(ctx, batch)
	if err != nil {
		t.Fatalf("first cancel: %v", err)
	}
	if first.Cancelled != 2 {
		t.Fatalf("first cancel took %d, want 2", first.Cancelled)
	}

	stamped := &CommandBatch{}
	if err := api.RDB.DB(ctx).First(stamped, batch.ID).Error; err != nil {
		t.Fatalf("read batch: %v", err)
	}
	if !stamped.CancelledAt.Valid {
		t.Fatal("cancelledAt was not stamped")
	}
	if !stamped.CancelledCount.Valid || stamped.CancelledCount.Int32 != 2 {
		t.Fatalf("cancelledCount = %v, want 2", stamped.CancelledCount)
	}
	firstStamp := stamped.CancelledAt.Time

	// A second cancel catches nothing and must not overwrite the record of the one that
	// actually stopped something.
	second, err := api.CancelCommandBatch(ctx, batch)
	if err != nil {
		t.Fatalf("second cancel: %v", err)
	}
	if second.Cancelled != 0 {
		t.Errorf("second cancel took %d, want 0", second.Cancelled)
	}
	if second.AlreadyFinished != 2 {
		t.Errorf("second cancel reports alreadyFinished = %d, want 2 — rows this call did "+
			"not cancel had already reached a terminal state", second.AlreadyFinished)
	}

	restamped := &CommandBatch{}
	if err := api.RDB.DB(ctx).First(restamped, batch.ID).Error; err != nil {
		t.Fatalf("re-read batch: %v", err)
	}
	if !restamped.CancelledAt.Time.Equal(firstStamp) {
		t.Errorf("cancelledAt moved from %v to %v; the stamp must be first-wins",
			firstStamp, restamped.CancelledAt.Time)
	}
	if restamped.CancelledCount.Int32 != 2 {
		t.Errorf("cancelledCount became %d; a later cancel that caught nothing overwrote "+
			"the count of the one that caught something", restamped.CancelledCount.Int32)
	}
}

// TestCancelBatchThatCatchesNothingStillStamps: pulling the brake on a fleet that has
// already gone is a fact worth recording. Without the stamp, that batch is
// indistinguishable from one nobody ever tried to stop.
func TestCancelBatchThatCatchesNothingStillStamps(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := core.WithTenant(context.Background(), "A")

	batch := seedBatchWithCommands(t, api, ctx, "too-late", map[string]string{
		"sent-1": CommandSent.String(),
		"sent-2": CommandSent.String(),
	})

	result, err := api.CancelCommandBatch(ctx, batch)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if result.Cancelled != 0 || result.AlreadySent != 2 {
		t.Fatalf("cancelled=%d alreadySent=%d, want 0 and 2", result.Cancelled, result.AlreadySent)
	}

	stamped := &CommandBatch{}
	if err := api.RDB.DB(ctx).First(stamped, batch.ID).Error; err != nil {
		t.Fatalf("read batch: %v", err)
	}
	if !stamped.CancelledAt.Valid {
		t.Error("a cancel that caught nothing left no stamp; that is not the same fact as " +
			"never having been cancelled")
	}
	if !stamped.CancelledCount.Valid || stamped.CancelledCount.Int32 != 0 {
		t.Errorf("cancelledCount = %v, want a present zero", stamped.CancelledCount)
	}
}

// TestReleaseClaimRetiresACancelledBatchsCommand is the regression test for the defect
// that made the cancel a report rather than a brake.
//
// The sequence is entirely ordinary: the sweep claims a batch's command QUEUED->SENT; the
// cancel arrives and correctly leaves it alone; the publish then fails and the dispatcher
// releases its claim. Before this, the release returned the row to QUEUED and the next
// sweep tick delivered it — to a device whose operator had been told minutes earlier that
// the fleet write was stopped.
func TestReleaseClaimRetiresACancelledBatchsCommand(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := core.WithTenant(context.Background(), "A")

	batch := seedBatchWithCommands(t, api, ctx, "stopped", map[string]string{
		"sent-1": CommandSent.String(),
	})
	if _, err := api.CancelCommandBatch(ctx, batch); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	claimed := &Command{}
	if err := api.RDB.DB(ctx).Where("token = ?", "cmd-sent-1").First(claimed).Error; err != nil {
		t.Fatalf("read command: %v", err)
	}
	landed, released, err := api.ReleaseClaim(ctx, claimed.ID, claimed.DispatchNonce.String)
	if err != nil {
		t.Fatalf("release: %v", err)
	}
	if landed != CommandCancelled {
		t.Errorf("release reported the row landed on %q; a command whose batch was called off "+
			"must be reported as CANCELLED, since the caller meters the landings apart", landed)
	}
	if !released {
		t.Fatal("the release did not land; a claimed row must always be releasable")
	}
	if got := statusByToken(t, api, ctx, "cmd-sent-1"); got != CommandCancelled.String() {
		t.Errorf("released to %s; a command whose batch was called off must be retired as "+
			"CANCELLED, not returned to the delivery queue", got)
	}
}

// TestReleaseClaimStillQueuesWhenTheBatchIsLive is the counterweight to the test above,
// and without it that fix is indistinguishable from a release that cancels everything.
func TestReleaseClaimStillQueuesWhenTheBatchIsLive(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := core.WithTenant(context.Background(), "A")

	seedBatchWithCommands(t, api, ctx, "running", map[string]string{
		"sent-1": CommandSent.String(),
	})

	claimed := &Command{}
	if err := api.RDB.DB(ctx).Where("token = ?", "cmd-sent-1").First(claimed).Error; err != nil {
		t.Fatalf("read command: %v", err)
	}
	if _, _, err := api.ReleaseClaim(ctx, claimed.ID, claimed.DispatchNonce.String); err != nil {
		t.Fatalf("release: %v", err)
	}
	if got := statusByToken(t, api, ctx, "cmd-sent-1"); got != CommandQueued.String() {
		t.Errorf("released to %s; a live batch's failed publish must go back to QUEUED for "+
			"the next tick", got)
	}
}

// TestCancelBatchPassCatchesARowPutBackBetweenPasses stages the race the pass loop exists
// for, at the only level where it can be staged.
//
// It cannot be reached through CancelCommandBatch: it needs a dispatcher to return a
// command to the queue in the instant between the cancel's UPDATE and its count. Driving
// the passes by hand reproduces exactly that, and asserts the second pass takes the row —
// which is the whole reason the cancel re-checks its own work.
func TestCancelBatchPassCatchesARowPutBackBetweenPasses(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := core.WithTenant(context.Background(), "A")

	batch := seedBatchWithCommands(t, api, ctx, "racy", map[string]string{
		"queued-1": CommandQueued.String(),
		"sent-1":   CommandSent.String(),
	})
	db := api.RDB.DB(ctx)

	cancelled, counts, err := cancelBatchPass(db, batch.ID)
	if err != nil {
		t.Fatalf("first pass: %v", err)
	}
	if cancelled != 1 {
		t.Fatalf("first pass cancelled %d, want 1", cancelled)
	}
	if counts[CommandSent.String()] != 1 {
		t.Fatalf("first pass saw %d sent, want 1", counts[CommandSent.String()])
	}

	// Stage the race: the dispatcher's publish failed and it returned the row to the
	// queue. (In production the release now retires it instead — but only once the
	// cancel has COMMITTED, and this window is inside that transaction.)
	if err := db.Model(&Command{}).Where("token = ?", "cmd-sent-1").
		Updates(forcedStatus(CommandQueued.String())).Error; err != nil {
		t.Fatalf("stage release: %v", err)
	}

	second, counts, err := cancelBatchPass(db, batch.ID)
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if second != 1 {
		t.Errorf("second pass cancelled %d, want 1 — a row returned to the queue between "+
			"the update and the count is exactly what the repeat exists to catch", second)
	}
	if left := counts[CommandQueued.String()] + counts[CommandHeld.String()]; left != 0 {
		t.Errorf("%d rows still dispatchable after the second pass", left)
	}
}

// TestCancelBatchReportsHonestlyWhenRowsStayDispatchable pins the degrade path: at the
// bound, the buckets need not sum, and that is preferred over the alternatives.
//
// Reaching the bound needs a writer that re-queues a row after EVERY pass, which is what
// the gorm callback below is. The assertion that matters is what the result then says: a
// live, dispatchable command must not be reported as finished, so matched exceeds the sum
// and the gap is the caller's signal to cancel again.
func TestCancelBatchReportsHonestlyWhenRowsStayDispatchable(t *testing.T) {
	api := newBatchTestApi(t)
	ctx := core.WithTenant(context.Background(), "A")

	batch := seedBatchWithCommands(t, api, ctx, "relentless", map[string]string{
		"queued-1": CommandQueued.String(),
		"sent-1":   CommandSent.String(),
		"sent-2":   CommandSent.String(),
		"sent-3":   CommandSent.String(),
	})

	// A dispatcher whose publish fails every time: after each cancelling UPDATE, one more
	// SENT command comes back to the queue. Registered on the shared *gorm.DB so it also
	// fires inside the cancel's transaction.
	//
	// 🔴 IT RETURNS A DIFFERENT ROW EACH PASS, AND THAT IS WHAT MAKES THIS TEST AN
	// INSTRUMENT. An earlier version put the SAME row back every time, so `cancelled`
	// counted one command three times — and the resulting arithmetic made
	// `alreadyFinished` clamp to zero no matter how it was computed. The test passed
	// against the very design it exists to rule out (folding the residue in as finished),
	// which was only caught by mutating the code and watching nothing fail.
	db := api.RDB.Database
	pass := 0
	requeue := func(tx *gorm.DB) {
		if tx.Statement == nil || tx.Statement.Table != "commands" {
			return
		}
		if tx.Error != nil || tx.RowsAffected == 0 {
			return
		}
		pass++
		if pass > 3 {
			return
		}
		tx.Session(&gorm.Session{NewDB: true, SkipHooks: true}).
			Exec(`UPDATE commands SET status = ? WHERE token = ?`,
				CommandQueued.String(), fmt.Sprintf("cmd-sent-%d", pass))
	}
	if err := db.Callback().Update().After("gorm:update").Register("test:requeue", requeue); err != nil {
		t.Fatalf("register callback: %v", err)
	}
	defer func() {
		if err := db.Callback().Update().Remove("test:requeue"); err != nil {
			t.Fatalf("remove callback: %v", err)
		}
	}()

	result, err := api.CancelCommandBatch(ctx, batch)
	if err != nil {
		t.Fatalf("reaching the pass bound must not be an error: %v", err)
	}

	// 🔴 THE INSTRUMENT CHECK COMES FIRST. Every assertion below is about a row that is
	// still dispatchable after the cancel gave up; if the staging callback failed to keep
	// it that way, they would all pass against a perfectly ordinary cancel and this test
	// would be measuring nothing.
	if got := statusByToken(t, api, ctx, "cmd-sent-3"); got != CommandQueued.String() {
		t.Fatalf("the staging callback did not leave a row dispatchable (status %s); this "+
			"test is not exercising the degrade path at all", got)
	}

	// The bound fired: the loop ran every pass rather than settling early. Each pass
	// cancelled a DIFFERENT command, so this is an honest count of rows stopped.
	//
	// 🔴 THE EXPECTATION IS A LITERAL, NOT batchCancelPasses. Written in terms of the
	// constant it is meant to pin, this assertion cannot fail when that constant moves —
	// it would agree with a loop bounded at one pass just as readily. The fixture stages
	// exactly three re-queues, so three is the answer; if the bound is ever changed
	// deliberately, this number and the fixture both have to be changed with it, which is
	// the point.
	if batchCancelPasses != 3 {
		t.Fatalf("batchCancelPasses is %d; this fixture stages 3 re-queues and its "+
			"expectations are written for 3", batchCancelPasses)
	}
	if result.Cancelled != 3 {
		t.Errorf("cancelled = %d, want 3 — the loop must run to its bound here, not settle",
			result.Cancelled)
	}
	if result.Matched != 4 {
		t.Fatalf("matched = %d, want 4", result.Matched)
	}
	// The whole point of the degrade: the surviving row is in NO bucket. Folding it into
	// alreadyFinished would report a live, dispatchable command as finished.
	if result.AlreadyFinished != 0 {
		t.Errorf("alreadyFinished = %d, want 0 — a row that is dispatchable again must be "+
			"left out of every bucket, never counted as finished", result.AlreadyFinished)
	}
	if result.AlreadySent != 0 {
		t.Errorf("alreadySent = %d, want 0", result.AlreadySent)
	}
	// Deliberately NOT asserted: that the four numbers fail to sum. Whether they do is a
	// property of how many rows this fixture happens to leave dispatchable, not of the
	// cancel — so an assertion on it would pin the fixture rather than the behaviour. The
	// behaviour worth pinning is above: the surviving row is reported in no bucket at all.
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDispatchGatePostgresWriterAndDrain(t *testing.T) {
	api := newPostgresApiOn(t, "dcdispatchgate")
	sys := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec(`TRUNCATE command_dispatch_gates, command_dispatch_reservations, control_handoff_receipts,
 command_control_verdicts, command_control_floors, control_activation_identities, control_activation_releases,
 control_activation_stages, control_admission_policies, purged_tenants`).Error)
	f := newDispatchFixture(t)
	api.commandBoundary = f.API.commandBoundary
	api.qualifyAdapterSites = true
	f.API = api
	f.db = api.RDB.DB(f.ctx)
	cmd := pgCommand(t, api, f.ctx, "command", "pump", CommandQueued, time.Time{}, time.Time{}, "")
	require.NoError(t, sys.Exec(`INSERT INTO control_admission_policies VALUES ('acme','ENFORCE','ENFORCE',3,now(),17)`).Error)
	installReleasedCommandOwner(t, f.db, 17, 3)
	releaseForTest(t, f.API, 17, 3)
	require.NoError(t, f.db.Create(&f.gate).Error)
	send := f.reserve(t)
	nonce := send.Body.Attempts[0].WinningNonce
	// A fresh, matching verdict and even the predecessor's transaction
	// marker are insufficient to confirm an existing broker grant.
	old := sys.Begin()
	require.NoError(t, old.Error)
	defer old.Rollback()
	require.NoError(t, old.Exec(`UPDATE command_control_verdicts SET status='SENT',dispatch_nonce=? WHERE command_id=?`, nonce, cmd.ID).Error)
	require.NoError(t, old.Exec("SELECT set_config('dc.dispatch_nonce','legacy',true)").Error)
	require.ErrorContains(t, old.Exec("UPDATE commands SET dispatch_nonce='legacy' WHERE id=?", cmd.ID).Error,
		"dispatch confirmation requires admission")
	require.NoError(t, old.Rollback().Error)
	_, err := f.BeginSend(f.ctx, send)
	require.NoError(t, err)
	_, err = f.Seal(f.ctx, f.seal)
	require.ErrorIs(t, err, ErrDrainPending)
	// An erasure is held, and says by which attempt.
	for _, table := range []string{"command_dispatch_reservations", "command_dispatch_gates"} {
		require.ErrorContains(t, sys.Exec("DELETE FROM "+table+" WHERE tenant_id='acme'").Error,
			h.PurgeHeldReason+": request "+send.Body.Attempts[0].Request.Binding.RequestID)
	}
	rearm := sys.Exec("UPDATE commands SET status='QUEUED' WHERE id=?", cmd.ID)
	require.NoError(t, rearm.Error)
	require.Zero(t, rearm.RowsAffected, "an unresolved command returned to the queue")
	require.NoError(t, inspectHandoffGuard(sys))
	require.Equal(t, h.InFlight, func() h.AttemptState {
		var r dispatchReservation
		require.NoError(t, f.db.Take(&r).Error)
		return r.State
	}())
	// Once drained, the purge may take the closed gate. It sends no decision.
	f.settle(t, send, h.ConfirmedHandoff, testDigest(send))
	_, err = f.Seal(f.ctx, f.seal)
	require.NoError(t, err)
	plan, err := tenantpurge.Classify(core.WithSystemContext(t.Context()), sys)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(core.WithSystemContext(t.Context()), sys, plan, "acme", time.Now().UTC(), nil)
	require.NoError(t, err)
	var left int64
	require.NoError(t, sys.Model(&dispatchGate{}).Count(&left).Error)
	require.Zero(t, left)
}

// The store, not only the model, keeps a refused command out of the queue.
func TestDispatchGatePostgresRejectedStaysSent(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchrejected", "refused")
	f.request = requests[0]
	send := f.adapterSend(t, h.LPWAN, h.SiteLPWAN)
	a := send.Body.Attempts[0]
	require.ErrorContains(t, sys.Exec("UPDATE command_dispatch_reservations SET state='HANDED_OFF', rejected=true WHERE winning_nonce=?", a.WinningNonce).Error,
		"dispatch_rejected_send")
	f.refuse(t, send)
	for _, status := range []CommandStatus{CommandQueued, CommandHeld, CommandParked} {
		rearm := sys.Exec("UPDATE commands SET status=? WHERE id=?", status.String(), a.CommandID)
		require.NoError(t, rearm.Error)
		require.Zero(t, rearm.RowsAffected, "a refused command became %s", status)
	}
	_, err := f.API.MarkResponse(f.ctx, a.Request.CommandToken, "pump", a.WinningNonce, false, ReachUnsent, nil, new("refused"))
	require.NoError(t, err)
	require.Equal(t, CommandFailed.String(), loadOrFail(t, f.API, f.ctx, a.CommandID).Status)
}

func TestDispatchGatePostgresRejectedThenAnswered(t *testing.T) {
	for _, answerFirst := range []bool{false, true} {
		database := map[bool]string{false: "dcdispatchsettled", true: "dcdispatchanswered"}[answerFirst]
		t.Run(database, func(t *testing.T) {
			f, _, requests := pgDispatchFixture(t, database, "refused")
			f.request = requests[0]
			f.rejectedAndAnswered(t, h.LPWAN, h.SiteLPWAN, answerFirst)
		})
	}
}

// Request IDs are uuid values here, so the page order and the cursor are theirs.
func TestDispatchGatePostgresListUnresolved(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcdispatchlist", "listed")
	f.request = requests[0]
	want := f.unresolvedRows(t)
	for _, limit := range []int{1, 2, h.MaxUnresolvedAttempts} {
		require.Equal(t, want, f.listAll(t, limit), "limit %d", limit)
	}
}

// The gate row is the serialization point for the reservation caps. Two
// reservations for one device count the unresolved attempts under the gate
// lock, so only one of them can take the last per-device slot. Without the
// lock both count the same fifteen rows and both commit.
func TestDispatchGatePostgresLockSerializesDeviceCap(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchcap", "cap-0", "cap-1")
	for n := range h.MaxPerDevice - 1 {
		require.NoError(t, sys.Exec(`INSERT INTO command_dispatch_reservations
 (tenant_id,incarnation,request_id,reservation_id,winning_nonce,sequence,command_id,device,attempt,original,state,start_before)
 VALUES ('acme',1,?,?,?,1,?,'pump','{}','{}','RESERVED',now()+interval '1 hour')`,
			uuid.NewString(), uuid.NewString(), uuid.NewString(), 100000+n).Error)
	}
	// Hold the gate as a concurrent transition would, then release both
	// reservations against it at once.
	blocker := sys.Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	require.NoError(t, blocker.Exec(`SELECT 1 FROM command_dispatch_gates WHERE tenant_id = 'acme' FOR UPDATE`).Error)
	// Both reads observe one DM snapshot, so neither defers to the other's
	// observation and only the gate can serialize the count.
	f.observedAt = time.Now().UTC().Truncate(time.Microsecond)
	results := make(chan error, len(requests))
	for _, in := range requests {
		go func() {
			_, err := f.ReserveDispatch(f.ctx, in)
			results <- err
		}()
	}
	waitForLockWaiters(t, sys, int64(len(requests)))
	require.NoError(t, blocker.Commit().Error)
	won := 0
	for range requests {
		select {
		case err := <-results:
			if err == nil {
				won++
			} else {
				require.ErrorIs(t, err, errControlDeferred)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("a reservation did not finish")
		}
	}
	var unresolved int64
	require.NoError(t, sys.Model(&dispatchReservation{}).Where("tenant_id = 'acme' AND device = 'pump' AND state IN ?",
		[]h.AttemptState{h.Reserved, h.InFlight, h.Unknown}).Count(&unresolved).Error)
	require.Equal(t, 1, won, "exactly one reservation may take the last per-device slot")
	require.EqualValues(t, h.MaxPerDevice, unresolved)
}

// An owner step holds the tenant's activation lock and then reads the gate.
// A reservation must queue behind it rather than hold the gate while it
// waits for that lock in the dispatch guard, which would deadlock.
func TestDispatchGatePostgresActivationLockOrder(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchorder", "order")
	in := requests[0]
	owner := sys.Begin()
	require.NoError(t, owner.Error)
	defer owner.Rollback()
	require.NoError(t, owner.Exec("SELECT pg_advisory_xact_lock(hashtextextended('acme', 20270405000106))").Error)
	done := make(chan error, 1)
	go func() {
		_, err := f.ReserveDispatch(f.ctx, in)
		done <- err
	}()
	waitForLockWaiters(t, sys, 1)
	require.NoError(t, owner.Exec("SET LOCAL lock_timeout = '5s'").Error)
	require.NoError(t, owner.Exec(`SELECT 1 FROM command_dispatch_gates WHERE tenant_id = 'acme' FOR UPDATE`).Error,
		"the owner step waited on a reservation that holds the gate")
	require.NoError(t, owner.Commit().Error)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the reservation did not finish")
	}
}

// The live confirmation and the HTTP re-pull both reserve from SENT, and a
// re-pull that never began goes back to its earlier hand-out. All of it runs
// through the real dispatch guard.
func TestDispatchGatePostgresSentPaths(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchsent", "confirm", "repull")
	f.lapse = func(t *testing.T, id uint) {
		require.NoError(t, sys.Transaction(func(tx *gorm.DB) error {
			// Age the row as time would. No writer can do this.
			return errors.Join(tx.Exec("ALTER TABLE commands DISABLE TRIGGER dc_enforce_dispatch_control_v2").Error,
				tx.Exec("UPDATE commands SET sent_time = now() - interval '2 hours' WHERE id = ?", id).Error,
				tx.Exec("ALTER TABLE commands ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control_v2").Error)
		}))
	}
	f.request = requests[0]
	broker := f.reserve(t)
	_, err := f.BeginSend(f.ctx, broker)
	require.NoError(t, err)
	f.settle(t, broker, h.ConfirmedHandoff, testDigest(broker))
	f.at(h.LPWAN, h.SiteLPWAN)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.PreviousNonce = broker.Body.Attempts[0].WinningNonce
	confirm := f.reserve(t)
	_, err = f.BeginSend(f.ctx, confirm)
	require.NoError(t, err)
	f.settle(t, confirm, h.DefinitiveNoSend, testDigest(confirm))
	require.Equal(t, CommandQueued.String(), loadOrFail(t, f.API, f.ctx, confirm.Body.Attempts[0].CommandID).Status)

	f.request = requests[1]
	before, send := f.repull(t)
	nonce := send.Body.Attempts[0].WinningNonce
	undo := "UPDATE commands SET sent_time = ?, delivery_attempts = 1 WHERE id = ?"
	require.ErrorContains(t, sys.Exec(undo, before.SentTime, before.ID).Error, "dispatch confirmation requires admission",
		"only the transaction that records the outcome may restore the hand-out")
	require.Error(t, sys.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("UPDATE command_dispatch_reservations SET state='NOT_SENT' WHERE winning_nonce = ?", nonce).Error; err != nil {
			return err
		}
		return tx.Exec(undo, time.Now(), before.ID).Error
	}), "to exactly the state before it")
	f.settle(t, send, h.DefinitiveNoSend, h.Digest{})
	after := loadOrFail(t, f.API, f.ctx, before.ID)
	require.Equal(t, CommandSent.String(), after.Status)
	require.True(t, before.SentTime.Time.Equal(after.SentTime.Time))
	require.Equal(t, before.DeliveryAttempts, after.DeliveryAttempts)
	require.Equal(t, nonce, after.DispatchNonce.String)
	require.ErrorContains(t, sys.Exec("UPDATE commands SET sent_time = ?, delivery_attempts = 0 WHERE id = ?", before.SentTime, before.ID).Error,
		"dispatch confirmation requires admission", "the recorded outcome refunded a second attempt later")
}

// A cancellation locks a batch's commands in id order. A response listing them
// the other way round must not hold one while it waits for the other.
func TestDispatchGatePostgresBeginLockOrder(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchbegin", "low", "high")
	var send h.Envelope[h.Send]
	for _, in := range requests {
		f.request = in
		f.at(h.HTTPPull, h.SiteHTTPPull)
		one := f.reserve(t)
		attempts := append(one.Body.Attempts, send.Body.Attempts...)
		send = one
		send.Body.Attempts = attempts
	}
	require.Greater(t, send.Body.Attempts[0].CommandID, send.Body.Attempts[1].CommandID)
	cancel := sys.Begin()
	require.NoError(t, cancel.Error)
	defer cancel.Rollback()
	require.NoError(t, cancel.Exec("SELECT 1 FROM commands WHERE token = 'low' FOR UPDATE").Error)
	done := make(chan error, 1)
	go func() {
		_, err := f.BeginSend(f.ctx, send)
		done <- err
	}()
	waitForLockWaiters(t, sys, 1)
	require.NoError(t, cancel.Exec("SELECT 1 FROM commands WHERE token = 'high' FOR UPDATE NOWAIT").Error,
		"the begin holds a later command while it waits for an earlier one")
	require.NoError(t, cancel.Rollback().Error)
	select {
	case err := <-done:
		// A slow machine may use up the start budget. Nothing else may refuse it.
		if err != nil {
			require.ErrorIs(t, err, errControlDeferred)
			for _, a := range send.Body.Attempts {
				if !a.StartBefore.After(time.Now()) {
					return
				}
			}
			t.Fatal("the begin was refused inside its start budget")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the begin did not finish")
	}
}

// A reopening deletes a tenant's verdicts in no particular order, so the
// expiry sweep must not wait for one while it holds another.
func TestDispatchGatePostgresExpirySkipsLockedVerdicts(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchexpiry", "held", "free")
	scaleJournal(t, f.API)
	for _, in := range requests {
		f.request = in
		f.reserve(t)
	}
	require.NoError(t, sys.Exec("UPDATE command_control_verdicts SET refresh_after = now() - interval '1 hour'").Error)
	reopen := sys.Begin()
	require.NoError(t, reopen.Error)
	defer reopen.Rollback()
	require.NoError(t, reopen.Exec("SELECT 1 FROM command_control_verdicts WHERE token = 'held' FOR UPDATE").Error)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	f.API.expireDispatchVerdicts(ctx, 0, time.Now())
	require.NoError(t, ctx.Err(), "the sweep waited for a locked verdict")
	var left []string
	require.NoError(t, sys.Raw("SELECT token FROM command_control_verdicts").Scan(&left).Error)
	require.Equal(t, []string{"held"}, left)
}

// A cancel that waits for a concurrent begin must see the begin it waited for.
func TestCancelledBatchWaitsForABeginOnPostgres(t *testing.T) {
	f, sys, cancel := batched(t, "dcdispatchcancelbegin")
	send := f.reserve(t)
	id := send.Body.Attempts[0].CommandID
	cancel()
	begin := f.db.Begin()
	require.NoError(t, begin.Error)
	defer begin.Rollback()
	require.NoError(t, begin.Exec("SELECT 1 FROM commands WHERE id = ? FOR UPDATE", id).Error)
	var r dispatchReservation
	require.NoError(t, begin.Where("command_id = ?", id).Take(&r).Error)
	digest := testDigest(send)
	require.NoError(t, transitionAttempt(begin, r, h.InFlight, map[string]any{"send_hash": digest[:]}))
	done := f.stopBatch(id)
	waitForLockWaiters(t, sys, 1)
	require.NoError(t, begin.Commit().Error)
	f.notStopped(t, done)
	// Once CD has proof that nothing was sent, the command ends as cancelled.
	f.settle(t, send, h.DefinitiveNoSend, digest)
	assertStatus(t, f.API, f.ctx, "cancelled", CommandCancelled)
}

// The update's own snapshot can predate a reservation it waited for. Locking
// the command first makes the check read the attempt that reservation stored.
func TestCancelledBatchSeesTheReservationItWaitedFor(t *testing.T) {
	f, sys, cancel := batched(t, "dcdispatchcancelreserve")
	broker := f.reserve(t)
	a := broker.Body.Attempts[0]
	_, err := f.BeginSend(f.ctx, broker)
	require.NoError(t, err)
	f.settle(t, broker, h.ConfirmedHandoff, testDigest(broker))
	f.at(h.LPWAN, h.SiteLPWAN)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.PreviousNonce = a.WinningNonce
	// The batch is called off after the reservation won, before it commits.
	var done chan batchStop
	var once atomic.Bool
	require.NoError(t, f.db.Callback().Update().After("gorm:update").Register("test:won", func(tx *gorm.DB) {
		if tx.Statement.Table == "commands" && once.CompareAndSwap(false, true) {
			cancel()
			done = f.stopBatch(a.CommandID)
			waitForLockWaiters(t, sys, 1)
		}
	}))
	f.reserve(t)
	f.notStopped(t, done)
}

// The index that allows one unresolved attempt per command is only as good as
// the states it covers.
func TestDispatchGatePostgresIndexPredicateInspected(t *testing.T) {
	_, sys, _ := pgDispatchFixture(t, "dcdispatchindex")
	tx := sys.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, inspectHandoffGuard(tx))
	require.NoError(t, tx.Exec(`DROP INDEX "command-delivery".dispatch_unresolved_command;
CREATE UNIQUE INDEX dispatch_unresolved_command ON "command-delivery".command_dispatch_reservations (tenant_id, command_id) WHERE state IN ('RESERVED','UNKNOWN')`).Error)
	require.ErrorContains(t, inspectHandoffGuard(tx), "unresolved dispatch index")
}

// A readiness read must not qualify a tenant whose gate is not at rest.
func TestDispatchGatePostgresBusyGateIsNotReady(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcdispatchready", "busy")
	scaleJournal(t, f.API)
	// Reads are throttled and bounded. A busy or late answer says nothing about the gate.
	read := func() (err error) {
		require.Eventually(t, func() bool {
			_, err = f.API.ControlReadiness(f.ctx, "acme")
			return !errors.Is(err, controljournal.ErrReadinessBusy) && !errors.Is(err, context.DeadlineExceeded)
		}, 30*time.Second, 50*time.Millisecond)
		return err
	}
	require.NoError(t, read())
	f.request = requests[0]
	send := f.reserve(t)
	require.ErrorIs(t, read(), errControlDeferred)
	f.settle(t, send, h.DefinitiveNoSend, h.Digest{})
	require.NoError(t, read(), "only the open attempt held readiness back")
}

// A send on the wire holds no owner fence. An owner step waits at most 500ms
// for the fence, so a device write that takes longer must not stand between
// it and a hold, ABORT, COMMIT or RELEASE. The attempt stays IN_FLIGHT until its
// holder settles it after the write, and that is what PREPARE and COMMIT wait for.
func TestDispatchGatePostgresSendHoldsNoOwnerFence(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchwire", "wire")
	f.request = requests[0]
	right, err := f.BeginSend(f.ctx, f.reserve(t))
	require.NoError(t, err)
	onWire, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- right.Consume(func(time.Time) error { close(onWire); <-release; return nil })
	}()
	select {
	case <-onWire:
	case err := <-done:
		t.Fatalf("the send never reached the wire: %v", err)
	}
	owner := sys.Begin()
	require.NoError(t, owner.Error)
	defer owner.Rollback()
	require.NoError(t, owner.Exec("SET LOCAL lock_timeout = '500ms'").Error)
	err = owner.Exec("SELECT pg_advisory_xact_lock(hashtextextended('acme', 20270405000106))").Error
	idle, idleErr := dispatchIdle(owner, "acme")
	close(release)
	require.NoError(t, err, "an owner step waited on a send on the wire")
	require.NoError(t, idleErr)
	require.False(t, idle, "the attempt on the wire still keeps the tenant from going idle")
	require.NoError(t, owner.Rollback().Error)
	require.NoError(t, <-done)
}

// A database whose default isolation is stricter than READ COMMITTED still
// reserves, delivers and settles on an enforcing tenant: every transaction
// that reads the activation under the owner fence opens at READ COMMITTED
// itself rather than inheriting the default, which would defer it forever.
func TestClaimsV20CDDeliveryAndSettlementUnderAStrictDefault(t *testing.T) {
	for _, level := range []string{"repeatable read", "serializable"} {
		t.Run(level, func(t *testing.T) {
			f, sys, requests := pgDispatchFixture(t, "dcdeliverystrict", "strict")
			f.request = requests[0]
			require.NoError(t, sys.Exec(`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET default_transaction_isolation = %L', current_database(), '`+level+`'); END $$`).Error)
			t.Cleanup(func() {
				_ = sys.WithContext(core.WithSystemContext(context.Background())).Exec(`DO $$ BEGIN EXECUTE format('ALTER DATABASE %I RESET default_transaction_isolation', current_database()); END $$`).Error
			})
			pool, err := sys.DB()
			require.NoError(t, err)
			pool.SetMaxIdleConns(0) // reconnect so the new default applies
			pool.SetMaxIdleConns(10)
			var got string
			require.NoError(t, sys.Raw("SHOW transaction_isolation").Scan(&got).Error)
			require.Equal(t, level, got)

			enforced, err := f.API.BrokerDispatchEnforced(f.ctx)
			require.NoError(t, err, "a read outside a transaction")
			require.True(t, enforced)
			send := f.reserve(t)
			right, err := f.BeginSend(f.ctx, send)
			require.NoError(t, err, "begin")
			wired := false
			require.NoError(t, right.Consume(func(time.Time) error { wired = true; return nil }), "delivery")
			require.True(t, wired)
			status, err := f.SettleDispatch(f.ctx, h.Envelope[h.Settlement]{Certificate: send.Certificate, Body: h.Settlement{
				Attempt: send.Body.Attempts[0], SendHash: testDigest(send), Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{1}}})
			require.NoError(t, err, "settlement")
			require.Equal(t, h.HandedOff, status.Body.State)
		})
	}
}

// The policy read must see the state the owner fence admits. Under REPEATABLE
// READ the snapshot can predate a transition the fence waited for, so a reader
// inside a transaction its caller opened at any isolation but READ COMMITTED
// defers instead of trusting it.
func TestClaimsV20CDActivationReadNeedsReadCommitted(t *testing.T) {
	f, _, _ := pgDispatchFixture(t, "dcactivationisolation")
	for _, level := range []sql.IsolationLevel{sql.LevelReadCommitted, sql.LevelRepeatableRead, sql.LevelSerializable} {
		err := f.db.Transaction(func(tx *gorm.DB) error {
			_, err := f.API.commandActivation(tx)
			return err
		}, &sql.TxOptions{Isolation: level})
		if level == sql.LevelReadCommitted {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, errControlDeferred, level.String())
		}
	}
}

// Park the transactions at the same locks as an owner hold and a seal.
// Neither can release its lock until Consume has returned.
func TestClaimsV20CDConsumeStartBudgetPostgres(t *testing.T) {
	for _, step := range []string{"hold", "seal"} {
		t.Run(step, func(t *testing.T) {
			f, sys, requests := pgDispatchFixture(t, "dcdispatchbudget"+step, "budget")
			f.request = requests[0]
			send := f.reserve(t)
			// The reservation fixes the start budget, under dispatchVerdictFreshness:
			// setup has to fit in it, and the wait is judged against the same instant.
			deadline := send.Body.Attempts[0].StartBefore
			right, err := f.BeginSend(f.ctx, send)
			require.NoError(t, err)
			blocker := sys.Begin()
			require.NoError(t, blocker.Error)
			defer blocker.Rollback()
			if step == "hold" {
				require.NoError(t, blocker.Exec("SELECT pg_advisory_xact_lock(hashtextextended('acme', 20270405000106))").Error)
			} else {
				require.NoError(t, blocker.Exec("SELECT pg_advisory_xact_lock_shared(hashtextextended('acme', 20270405000106))").Error)
				require.NoError(t, blocker.Exec("SELECT 1 FROM command_dispatch_gates WHERE tenant_id = 'acme' FOR UPDATE").Error)
			}
			done := make(chan error, 1)
			go func() {
				done <- right.Consume(func(time.Time) error { t.Error("blocked send reached wire"); return nil })
			}()
			waitForLockWaiters(t, sys, 1)
			require.True(t, time.Now().Before(deadline), "Consume was not seen blocked inside its start budget")
			select {
			case err := <-done:
				require.ErrorIs(t, err, errControlDeferred)
				require.ErrorIs(t, err, context.DeadlineExceeded)
			case <-time.After(time.Until(deadline) + time.Second):
				t.Fatal("Consume waited beyond its start budget")
			}
			require.NoError(t, blocker.Rollback().Error)
			f.settle(t, send, h.DefinitiveNoSend, testDigest(send))
		})
	}
}

// A recorded prior HTTP handout keeps the alternative route eligible to
// re-pull after the wait. It still cannot replace this same command's nonce
// while the LoRaWAN network-server enqueue is unresolved.
func TestDispatchGatePostgresUncertainLoRaWANCannotChangeTransport(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dclorawancrossroute", "command")
	f.request = requests[0]
	send := f.adapterSend(t, h.LPWAN, h.SiteLPWAN)
	a := send.Body.Attempts[0]
	f.settle(t, send, h.Indeterminate, testDigest(send))
	require.NoError(t, sys.Transaction(func(tx *gorm.DB) error {
		// Seed the old handout and age the nonce without waiting out PullAckWait.
		require.NoError(t, tx.Exec("ALTER TABLE commands DISABLE TRIGGER dc_enforce_dispatch_control_v2").Error)
		require.NoError(t, tx.Exec("UPDATE commands SET delivery_attempts=1, sent_time=? WHERE id=?",
			time.Now().Add(-2*PullAckWait), a.CommandID).Error)
		return tx.Exec("ALTER TABLE commands ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control_v2").Error
	}))

	f.at(h.HTTPPull, h.SiteHTTPPull)
	f.request.Body.Binding.RequestID = uuid.NewString()
	f.request.Body.PreviousNonce = a.WinningNonce
	_, err := f.ReserveDispatch(f.ctx, f.request)
	require.ErrorIs(t, err, errControlDeferred)
	require.NotContains(t, err.Error(), "dispatch_unresolved_command", "reject the competing request before it tries to insert")
	require.Equal(t, a.WinningNonce, loadOrFail(t, f.API, f.ctx, a.CommandID).DispatchNonce.String)
	rearm := sys.Exec("UPDATE commands SET status='QUEUED' WHERE id=?", a.CommandID)
	require.NoError(t, rearm.Error)
	require.Zero(t, rearm.RowsAffected, "unknown LoRaWAN enqueue was rearmed")

	report := reconciled(a, h.DefinitiveNoSend)
	_, err = f.ReconcileAttempt(f.ctx, report)
	require.NoError(t, err)
	f.reserve(t) // The same HTTP request wins once non-delivery is proven.
}

func TestBrokerProofsPostgres(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcdispatchproofs", "mqtt")
	f.duringRead = func() {
		tx := sys.Begin()
		defer tx.Rollback()
		require.NoError(t, tx.Exec("SELECT 1 FROM command_dispatch_gates FOR UPDATE NOWAIT").Error)
	}
	exerciseBrokerProofs(t, f, requests[0].Body)
}

func TestGateAnswersWithLiveEvidencePostgres(t *testing.T) {
	f, _, _ := pgDispatchFixture(t, "dcdispatchanswers")
	exerciseGateAnswers(t, f)
}

func TestDispatchCancellationOfALostSealPostgres(t *testing.T) {
	f, _, _ := pgDispatchFixture(t, "dcdispatchlostseal")
	exerciseLostSeal(t, f)
}

func TestBrokerSettlementProofPostgres(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcdispatchsettle", "mqtt")
	exerciseBrokerSettlement(t, f, requests[0].Body, h.ConfirmedHandoff)
}

func TestBrokerStoppedBeforeWirePostgres(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcdispatchstopped", "mqtt")
	exerciseBrokerStoppedBeforeWire(t, f, requests[0].Body)
}

func TestBrokerRefusedAuthorizationPostgres(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcdispatchrefused", "mqtt")
	exerciseBrokerRefusedAuthorization(t, f, requests[0].Body)
}

func TestLiveSendOverARealBrokerPostgres(t *testing.T) {
	for name, run := range liveSends {
		t.Run(name, func(t *testing.T) {
			f, _, requests := pgDispatchFixture(t, "dcdispatchlive", "mqtt")
			exerciseLiveSend(t, f, requests[0].Body, run)
		})
	}
}

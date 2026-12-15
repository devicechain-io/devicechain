// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The first device's lines run low operation to high, the second's high to
// low. Pause the first erasure after one UPDATE until the second is blocked
// on its counter. In line-ID chunk order it would already own the high one.
func TestFleetExecutionV2PostgresErasureChunks(t *testing.T) {
	mgr := newPostgresRdbManager(t)
	ctx, cancel := context.WithTimeout(attributeTestTenant(fmt.Sprintf("erase%d", time.Now().UnixNano())), 30*time.Second)
	defer cancel()
	db := mgr.DB(ctx)
	var ops []int64
	for _, token := range []string{"low", "high"} {
		op := FleetOperation{Token: token, Name: token, Kind: FleetKindConfigSet, DriverProtocol: 2,
			Dispatch: "DISPATCHED", TargetKind: "DEVICE_LIST", TargetCount: 2, Intent: "{}", Initiator: "test"}
		require.NoError(t, db.Create(&op).Error)
		ops = append(ops, int64(op.ID))
	}
	for i, op := range []int64{ops[0], ops[1], ops[1], ops[0]} {
		device := int64(i/2 + 1)
		require.NoError(t, db.Create(&FleetOperationLine{OperationId: op, Ordinal: int32(device), Posting: "PLANNED",
			TargetId: sql.NullInt64{Int64: device, Valid: true}}).Error)
	}
	previous := fleetErasureChunk
	fleetErasureChunk = 1
	defer func() { fleetErasureChunk = previous }()
	first, second := db.Begin(), db.Begin()
	require.NoError(t, first.Error)
	defer first.Rollback()
	require.NoError(t, second.Error)
	defer second.Rollback()
	var waiter int
	require.NoError(t, second.Raw("SELECT pg_backend_pid()").Scan(&waiter).Error)
	var done chan error
	const hook = "test:erasure-counter-wait"
	require.NoError(t, db.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.ConnPool != first.Statement.ConnPool || done != nil || tx.Error != nil {
			return
		}
		done = make(chan error, 1)
		go func() {
			err := redactFleetDeviceOnTx(second, 2)
			if err == nil {
				err = second.Commit().Error
			} else {
				_ = second.Rollback()
			}
			done <- err
		}()
		attributePoll(t, func() (bool, error) {
			var blocked bool
			err := first.Raw("SELECT pg_backend_pid() = ANY(pg_blocking_pids(?))", waiter).Scan(&blocked).Error
			return blocked, err
		})
	}))
	defer func() { _ = db.Callback().Update().Remove(hook) }()
	require.NoError(t, redactFleetDeviceOnTx(first, 1))
	require.NotNil(t, done)
	require.NoError(t, first.Commit().Error)
	require.NoError(t, <-done)
	for _, op := range ops {
		var n int64
		require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = 'SKIPPED' AND redacted_at IS NOT NULL", op).Count(&n).Error)
		require.EqualValues(t, 2, n)
		var total FleetOperationCounter
		require.NoError(t, db.Where("operation_id = ?", op).Take(&total).Error)
		require.Equal(t, FleetOperationCountBuckets{Skipped: n}, total.FleetOperationCountBuckets)
	}
}

// Two devices have disjoint lines, but share resolutions in two operations.
// Force opposite event scan plans and hold the lowest event: both deletions
// must wait there without owning the higher event, then both must commit.
func TestFleetTwoDeletionsOrderSharedEventLocksOnPostgres(t *testing.T) {
	p := newPostPG(t, "v1")
	db := p.api.RDB.DB(p.ctx)
	other := *p.op
	other.ID, other.Token = 0, "shared-event-other"
	require.NoError(t, db.Create(&other).Error)
	t.Cleanup(func() {
		// other is a hand-made fixture with no runtime row, so it cannot go through
		// AbortFleetOperation; remove its rows so nothing live is left behind.
		require.NoError(t, db.Where("operation_id = ?", other.ID).Delete(&FleetOperationEvent{}).Error)
		require.NoError(t, db.Where("operation_id = ?", other.ID).Delete(&FleetOperationLine{}).Error)
		require.NoError(t, db.Unscoped().Delete(&other).Error)
	})
	otherLines := append([]FleetOperationLine(nil), p.lines...)
	for i := range otherLines {
		otherLines[i].ID, otherLines[i].OperationId = 0, int64(other.ID)
	}
	require.NoError(t, db.Create(&otherLines).Error)
	notes := []FleetOperationEvent{
		{OperationId: int64(p.op.ID), Kind: "RESOLUTION", At: time.Now(), Note: sql.NullString{String: "first shared note", Valid: true}},
		{OperationId: int64(other.ID), Kind: "RESOLUTION", At: time.Now(), Note: sql.NullString{String: "second shared note", Valid: true}},
	}
	require.NoError(t, db.Create(&notes).Error)
	for _, note := range notes {
		require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ?", note.OperationId).
			Updates(map[string]any{"resolution_id": note.ID, "posting": "POSTED", "settlement": "RESOLVED_CONFIRMED"}).Error)
	}
	// Move the lower event behind the higher one in heap order.
	require.NoError(t, db.Model(&notes[0]).Update("note", "move first event to heap tail").Error)
	held := db.Begin()
	require.NoError(t, held.Error)
	defer held.Rollback()
	var low FleetOperationEvent
	require.NoError(t, held.Clauses(clause.Locking{Strength: "UPDATE"}).First(&low, notes[0].ID).Error)
	var holder int
	require.NoError(t, held.Raw("SELECT pg_backend_pid()").Scan(&holder).Error)

	type deletionRole struct{}
	pids := []chan int{make(chan int, 1), make(chan int, 1)}
	name := "test:shared-event-deletions"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(name, func(tx *gorm.DB) {
		role, ok := tx.Statement.Context.Value(deletionRole{}).(int)
		if !ok || tx.Error != nil || tx.Statement.Schema == nil || tx.Statement.Schema.Name != "FleetOperationLine" || tx.RowsAffected == 0 {
			return
		}
		connection := tx.Session(&gorm.Session{NewDB: true})
		var pid int
		if err := connection.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
			tx.AddError(err)
			return
		}
		if role == 0 {
			tx.AddError(connection.Exec("SET LOCAL enable_indexscan = off").Error)
		} else {
			tx.AddError(connection.Exec("SET LOCAL enable_seqscan = off").Error)
		}
		tx.AddError(connection.Exec("SET LOCAL enable_bitmapscan = off").Error)
		pids[role] <- pid
	}))
	defer func() { _ = db.Callback().Query().Remove(name) }()
	type deletionResult struct {
		deleted bool
		err     error
	}
	results := make(chan deletionResult, 2)
	var waiters []int
	for i := range p.devs {
		go func(i int) {
			deleted, err := p.api.DeleteDevice(context.WithValue(p.ctx, deletionRole{}, i), p.devs[i].Token)
			results <- deletionResult{deleted, err}
		}(i)
		waiter := deleteRacePID(t, p.ctx, pids[i])
		blocker := holder
		if i != 0 {
			// PostgreSQL may queue the second waiter behind the first one's
			// tuple lock rather than directly behind the external transaction.
			blocker = waiters[0]
		}
		require.Eventually(t, func() bool {
			var blocked bool
			err := db.Raw("SELECT ? = ANY(pg_blocking_pids(?)) OR ? = ANY(pg_blocking_pids(?))", holder, waiter, blocker, waiter).Scan(&blocked).Error
			return err == nil && blocked
		}, 5*time.Second, 10*time.Millisecond)
		waiters = append(waiters, waiter)
	}
	probe := db.Begin()
	require.NoError(t, probe.Error)
	defer probe.Rollback()
	var high FleetOperationEvent
	err := probe.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).First(&high, notes[1].ID).Error
	require.NoError(t, probe.Rollback().Error)
	require.NoError(t, held.Commit().Error)
	for range p.devs {
		select {
		case result := <-results:
			require.NoError(t, result.err)
			require.True(t, result.deleted)
		case <-p.ctx.Done():
			t.Fatal(p.ctx.Err())
		}
	}
	require.NoError(t, err, "deletions waiting for the first shared event must not hold the second")
	var erased []FleetOperationLine
	require.NoError(t, db.Where("operation_id IN ?", []uint{p.op.ID, other.ID}).Find(&erased).Error)
	require.Len(t, erased, 4)
	for _, line := range erased {
		require.True(t, line.RedactedAt.Valid)
	}
	var redacted []FleetOperationEvent
	require.NoError(t, db.Where("id IN ?", []uint{notes[0].ID, notes[1].ID}).Find(&redacted).Error)
	require.Len(t, redacted, 2)
	for _, note := range redacted {
		require.Empty(t, note.Note.String)
		require.True(t, note.NoteRedactedAt.Valid)
	}
}

func TestFleetAbortWaitsForLastPageBeforeUpdatingOnPostgres(t *testing.T) {
	p := newPostPG(t, "v1")
	db := p.api.RDB.DB(p.ctx)
	more := make([]FleetOperationLine, 2*fleetAbortChunk+1-len(p.lines))
	for i := range more {
		more[i] = FleetOperationLine{OperationId: int64(p.op.ID), Ordinal: int32(len(p.lines) + i + 1), Posting: FleetPostingPlanned}
	}
	require.NoError(t, db.CreateInBatches(&more, 200).Error)
	held := db.Begin()
	require.NoError(t, held.Error)
	defer held.Rollback()
	var last FleetOperationLine
	require.NoError(t, held.Clauses(clause.Locking{Strength: "UPDATE"}).Where("operation_id = ?", p.op.ID).Last(&last).Error)

	// A rollback would hide earlier updates. Observe them on the writer
	// connection while its last lock request runs into the blocker.
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, writer.Exec("SET LOCAL lock_timeout = '250ms'").Error)
	updated := false
	const hook = "test:abort-last-page"
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.ConnPool == writer.Statement.ConnPool && tx.Statement.Table == "fleet_operation_lines" {
			updated = true
		}
	}))
	defer func() { _ = db.Callback().Update().Remove(hook) }()
	_, _, err := fleetAbortChanges(writer, p.op, time.Now(), "test", "", fleetEventAbort)
	require.True(t, rdb.IsLockNotAvailable(err), "want lock_not_available, got %v", err)
	require.False(t, updated, "abort must wait on the final page before updating the first")
	require.NoError(t, writer.Rollback().Error)
	require.NoError(t, held.Rollback().Error)
	_, err = p.api.AbortFleetOperation(p.ctx, p.op.Token, "test")
	require.NoError(t, err)
}

// Hold the lowest ID, then prove a bulk writer waits without owning the next
// line. Reverse heap order and disable index scans so an unordered bulk UPDATE
// or DELETE cannot accidentally pass by choosing the primary-key index.
func TestFleetBulkLineLockOrderOnPostgres(t *testing.T) {
	for _, path := range []string{"erase", "abort", "purge"} {
		t.Run(path, func(t *testing.T) {
			p := newPostPG(t, "v1")
			db := p.api.RDB.DB(p.ctx)
			low, high := p.lines[0], p.lines[1]
			require.Less(t, low.ID, high.ID)
			if path == "erase" {
				// The same target in two operations: erasure spans operations.
				other := *p.op
				other.ID, other.Token = 0, "erase-other"
				require.NoError(t, db.Create(&other).Error)
				t.Cleanup(func() {
					// A hand-made copy with no runtime row cannot be aborted; remove it.
					require.NoError(t, db.Where("operation_id = ?", other.ID).Delete(&FleetOperationEvent{}).Error)
					require.NoError(t, db.Where("operation_id = ?", other.ID).Delete(&FleetOperationLine{}).Error)
					require.NoError(t, db.Unscoped().Delete(&other).Error)
				})
				require.NoError(t, db.Model(&high).Updates(map[string]any{"operation_id": other.ID, "target_id": low.TargetId}).Error)
			}
			require.NoError(t, db.Model(&low).Update("detail", "move lowest ID to the heap tail").Error)
			held := db.Begin()
			require.NoError(t, held.Error)
			defer held.Rollback()
			var line FleetOperationLine
			require.NoError(t, held.Clauses(clause.Locking{Strength: "UPDATE"}).First(&line, low.ID).Error)
			var holder int
			require.NoError(t, held.Raw("SELECT pg_backend_pid()").Scan(&holder).Error)
			writer := db.Begin()
			require.NoError(t, writer.Error)
			defer func() {
				_ = held.Rollback() // Release the blocker before waiting for the writer.
				_ = writer.Rollback()
			}()
			require.NoError(t, writer.Exec("SET LOCAL enable_indexscan = off").Error)
			require.NoError(t, writer.Exec("SET LOCAL enable_bitmapscan = off").Error)
			var waiter int
			require.NoError(t, writer.Raw("SELECT pg_backend_pid()").Scan(&waiter).Error)
			done := make(chan error, 1)
			go func() {
				var err error
				switch path {
				case "erase":
					err = redactFleetDeviceLinesOnTx(writer, uint(low.TargetId.Int64), false, nil)
				case "abort":
					_, _, err = fleetAbortChanges(writer, p.op, time.Now(), "test", "", fleetEventAbort)
				default:
					err = fleetPurgeEvidenceChunk(writer, p.op, nil)
				}
				if err == nil {
					err = writer.Commit().Error
				}
				done <- err
			}()
			require.Eventually(t, func() bool {
				var blocked bool
				err := db.Raw("SELECT ? = ANY(pg_blocking_pids(?))", holder, waiter).Scan(&blocked).Error
				return err == nil && blocked
			}, 5*time.Second, 10*time.Millisecond)
			probe := db.Begin()
			require.NoError(t, probe.Error)
			defer probe.Rollback()
			var next FleetOperationLine
			err := probe.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).First(&next, high.ID).Error
			require.NoError(t, probe.Rollback().Error)
			require.NoError(t, held.Commit().Error)
			select {
			case writeErr := <-done:
				require.NoError(t, writeErr)
			case <-p.ctx.Done():
				t.Fatal(p.ctx.Err())
			}
			require.NoError(t, err, "a writer waiting for the first ID must not hold the second ID")
		})
	}
}

// Shared resolution notes across chunks. The first device's lines span three operations and
// two chunks: the first chunk resolves through R2 and R1, the second through R3, the lowest ID.
// The second device fits one chunk and shares R2 and R3. Hold R2 so the first erasure queues on
// it before the second; once released, an erasure that locked notes per chunk owns R2 and then
// waits for R3, which the second already holds while it waits for R2. Locking every note once,
// in ID order after the last chunk, cannot close that cycle.
func TestFleetErasureSharedNotesAcrossChunksOnPostgres(t *testing.T) {
	mgr := newPostgresRdbManager(t)
	ctx, cancel := context.WithTimeout(attributeTestTenant(fmt.Sprintf("notes%d", time.Now().UnixNano())), 30*time.Second)
	defer cancel()
	db := mgr.DB(ctx)
	var ops []int64
	for _, token := range []string{"o1", "o2", "o3"} {
		op := FleetOperation{Token: token, Name: token, Kind: FleetKindConfigSet, DriverProtocol: 1,
			Dispatch: "DISPATCHED", TargetKind: "DEVICE_LIST", TargetCount: 2, Intent: "{}", Initiator: "test"}
		require.NoError(t, db.Create(&op).Error)
		ops = append(ops, int64(op.ID))
	}
	// Created R3, R2, R1, so R3 has the lowest ID and R1 the highest.
	notes := map[int64]int64{}
	for _, op := range []int64{ops[2], ops[1], ops[0]} {
		note := FleetOperationEvent{OperationId: op, Kind: "RESOLUTION", At: time.Now(), Note: sql.NullString{String: "shared", Valid: true}}
		require.NoError(t, db.Create(&note).Error)
		notes[op] = int64(note.ID)
	}
	line := func(op, device int64) {
		require.NoError(t, db.Create(&FleetOperationLine{OperationId: op, Ordinal: int32(device), Posting: "POSTED",
			Settlement: sql.NullString{String: "RESOLVED_CONFIRMED", Valid: true}, ResolutionId: sql.NullInt64{Int64: notes[op], Valid: true},
			TargetId: sql.NullInt64{Int64: device, Valid: true}}).Error)
	}
	for _, op := range ops {
		line(op, 1)
	}
	line(ops[1], 2)
	line(ops[2], 2)
	previous := fleetErasureChunk
	fleetErasureChunk = 2
	defer func() { fleetErasureChunk = previous }()
	// One note per statement: the batches must still lock in ascending event ID across the pass.
	previousBatch := fleetErasureNoteBatch
	fleetErasureNoteBatch = 1
	defer func() { fleetErasureNoteBatch = previousBatch }()

	held := db.Begin()
	require.NoError(t, held.Error)
	defer held.Rollback()
	var r2 FleetOperationEvent
	require.NoError(t, held.Clauses(clause.Locking{Strength: "UPDATE"}).First(&r2, notes[ops[1]]).Error)
	var holder int
	require.NoError(t, held.Raw("SELECT pg_backend_pid()").Scan(&holder).Error)

	erase := func(device uint) (int, chan error) {
		tx := db.Begin()
		require.NoError(t, tx.Error)
		var pid int
		require.NoError(t, tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
		done := make(chan error, 1)
		go func() {
			err := redactFleetDeviceOnTx(tx, device)
			if err == nil {
				err = tx.Commit().Error
			} else {
				_ = tx.Rollback()
			}
			done <- err
		}()
		return pid, done
	}
	blocked := func(pid int) {
		attributePoll(t, func() (bool, error) {
			var n int
			err := db.Raw("SELECT cardinality(pg_blocking_pids(?))", pid).Scan(&n).Error
			return n > 0, err
		})
	}
	firstPid, first := erase(1)
	blocked(firstPid)
	secondPid, second := erase(2)
	blocked(secondPid)
	require.NoError(t, held.Commit().Error)
	for _, done := range []chan error{first, second} {
		select {
		case err := <-done:
			require.NoError(t, err, "neither erasure may be the deadlock victim")
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	var cleared int64
	require.NoError(t, db.Model(&FleetOperationEvent{}).Where("kind = 'RESOLUTION' AND note_redacted_at IS NOT NULL").Count(&cleared).Error)
	require.EqualValues(t, 3, cleared)
}

// A device whose lines hold more distinct retained resolutions than one statement can bind
// (65,535 parameters) is still erased: the notes are bound in sorted batches.
func TestFleetErasureRedactsMoreNotesThanOneStatementBinds(t *testing.T) {
	mgr := newPostgresRdbManager(t)
	ctx, cancel := context.WithTimeout(attributeTestTenant(fmt.Sprintf("manynotes%d", time.Now().UnixNano())), 5*time.Minute)
	defer cancel()
	db := mgr.DB(ctx)
	const n = 65536
	ops := make([]FleetOperation, n)
	for i := range ops {
		token := fmt.Sprintf("op%d", i)
		ops[i] = FleetOperation{Token: token, Name: token, Kind: FleetKindConfigSet, DriverProtocol: 1,
			Dispatch: "DISPATCHED", TargetKind: "DEVICE_LIST", TargetCount: 1, Intent: "{}", Initiator: "test"}
	}
	require.NoError(t, db.CreateInBatches(&ops, 1000).Error)
	notes := make([]FleetOperationEvent, n)
	for i := range notes {
		notes[i] = FleetOperationEvent{OperationId: int64(ops[i].ID), Kind: "RESOLUTION", At: time.Now(),
			Note: sql.NullString{String: "shared", Valid: true}}
	}
	require.NoError(t, db.CreateInBatches(&notes, 1000).Error)
	lines := make([]FleetOperationLine, n)
	for i := range lines {
		lines[i] = FleetOperationLine{OperationId: int64(ops[i].ID), Ordinal: 1, Posting: "POSTED",
			Settlement:   sql.NullString{String: "RESOLVED_CONFIRMED", Valid: true},
			ResolutionId: sql.NullInt64{Int64: int64(notes[i].ID), Valid: true},
			TargetId:     sql.NullInt64{Int64: 1, Valid: true}}
	}
	require.NoError(t, db.CreateInBatches(&lines, 1000).Error)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return redactFleetDeviceOnTx(tx, 1) }))

	var left int64
	require.NoError(t, db.Model(&FleetOperationEvent{}).Where("kind = 'RESOLUTION' AND (note <> '' OR note_redacted_at IS NULL)").Count(&left).Error)
	require.Zero(t, left, "every retained resolution note is redacted")
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("redacted_at IS NULL").Count(&left).Error)
	require.Zero(t, left)
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const fleetMaintenanceChunk = 10000

// A variable so tests can cross a foreground erasure chunk boundary with two lines.
var fleetErasureChunk = fleetMaintenanceChunk

// fleetErasureNoteBatch bounds the resolution notes one statement binds. A variable only so a test
// can cross a batch boundary with a handful of notes.
var fleetErasureNoteBatch = rdb.MaxLookupKeys

// fleetErasureRepairWindow is how many of one tenant's lines one repair pass reads. A variable only
// so a test can walk a window through a handful of lines.
var fleetErasureRepairWindow = fleetMaintenanceChunk

// fleetErasureRepairChunk is how many candidate lines one repair pass takes from its window. A
// variable only so a test can fill it with a handful of orphans.
var fleetErasureRepairChunk = fleetMaintenanceChunk

// fleetErasureCursor is, per tenant, the last device the repair pass has examined the lines of.
// Like the maintenance cursor it is advisory, process-local state: a replica that takes the pass
// over starts its tenants from the beginning, which costs one cycle, never a missed line.
type fleetErasureCursor struct {
	sync.Mutex
	after map[string]int64
}

func (c *fleetErasureCursor) get(tenant string) int64 {
	c.Lock()
	defer c.Unlock()
	return c.after[tenant]
}

func (c *fleetErasureCursor) set(tenant string, after int64) {
	c.Lock()
	defer c.Unlock()
	if c.after == nil {
		c.after = map[string]int64{}
	}
	c.after[tenant] = after
}

// redactFleetDeviceOnTx runs after K_dev, never K_op: taking the fence here
// would invert the posting lock order. The row UPDATE is the last line lock.
// Erasure deliberately also covers records from newer driver protocols.
func redactFleetDeviceOnTx(tx *gorm.DB, deviceID uint) error {
	return redactFleetDeviceLinesOnTx(tx, deviceID, false, nil)
}

type fleetErasureLine struct {
	ID        uint
	Remaining int
}

// counts, when not nil, receives the rows redacted by table (the repair pass reports them).
func redactFleetDeviceLinesOnTx(tx *gorm.DB, deviceID uint, repair bool, counts fleetRowCounts) error {
	query := tx.Model(&FleetOperationLine{}).Select("id").Where("target_id = ? AND redacted_at IS NULL", deviceID)
	if repair {
		query = query.Where("operation_id IN (?)", fleetErasureScope(tx.Model(&FleetOperation{}).Select("id")))
	}
	query = query.Limit(fleetErasureChunk).Session(&gorm.Session{})
	var lines []fleetErasureLine
	if err := query.Scopes(fleetLineLockOrder).Find(&lines).Error; err != nil {
		return err
	}
	if len(lines) == 0 {
		return nil
	}
	// A single UPDATE (including repair) gets counter order from the trigger.
	// For a full foreground chunk, finish locking this device's lines by ID
	// under K_dev before taking ANY counter lock. Keep both passes bounded.
	remaining := len(lines)
	for !repair && len(lines) == fleetErasureChunk {
		after := lines[len(lines)-1].ID
		if err := query.Where("id > ?", after).Scopes(fleetLineLockOrder).Find(&lines).Error; err != nil {
			return err
		}
		remaining += len(lines)
	}
	// Collected across chunks and locked once, after the last one.
	seen := map[int64]bool{}
	var notes []int64
	// Defer journal INSERTs until the last chunk has taken its accounting
	// locks. Keep only the keys and timestamp, not the full line images.
	type redaction struct {
		tenant    string
		operation int64
		line      uint
		at        time.Time
	}
	var pending []redaction
	var now time.Time
	for {
		if len(lines) != remaining || remaining == 0 {
			// Feed consecutive counter ranges to the trigger. The unique
			// (operation_id, target_id) index allows one wave per device per
			// operation. Locked rows cannot disappear, so count in the same
			// snapshot to catch a planner inserting a line without K_dev.
			if err := query.Select("id, count(*) OVER () AS remaining").
				Order("tenant_id, operation_id, id").Find(&lines).Error; err != nil {
				return err
			}
			if len(lines) == 0 && remaining == 0 {
				break
			}
			if len(lines) == 0 || lines[0].Remaining != remaining {
				return errors.New("bulk-change lines changed during device erasure")
			}
		}
		ids := make([]uint, len(lines))
		for i := range lines {
			ids[i] = lines[i].ID
		}
		var err error
		now, err = fleetMaintenanceNow(tx)
		if err != nil {
			return err
		}
		// A reservation handed to another service may have been carried out there with its answer lost, so
		// it ends uncertain, as an unanswered one does, and never as "not sent".
		const handedOver = "(posting = 'DISPATCHING' AND ota_source_instance IS NOT NULL)"
		const uncertain = "(" + handedOver + " OR (posting = 'POSTED' AND (settlement IS NULL OR settlement = 'AMBIGUOUS')))"
		// Every expression uses the locked row's current state. A resolution or
		// settlement which committed after the hint read must not be overwritten.
		changes := map[string]any{
			"target_key": "", "prior": nil, "posted_value": nil, "claim_verdict": nil, "detail": "", "redacted_at": now,
			"ota_source_instance": nil, "ota_assignment_token": nil, "ota_attempt_token": nil, "ota_tenant_epoch": nil,
			"posting":    gorm.Expr("CASE WHEN posting = 'PLANNED' THEN 'SKIPPED' WHEN " + handedOver + " THEN 'POSTED' ELSE posting END"),
			"code":       gorm.Expr("CASE WHEN posting = 'PLANNED' OR " + uncertain + " THEN 'TARGET_ERASED' ELSE code END"),
			"settlement": gorm.Expr("CASE WHEN " + uncertain + " THEN 'AMBIGUOUS' ELSE settlement END"),
			"settled_at": gorm.Expr("CASE WHEN "+uncertain+" THEN ? ELSE settled_at END", now),
		}
		var updated []FleetOperationLine
		update := tx.Model(&updated).Clauses(clause.Returning{Columns: []clause.Column{
			{Name: "id"}, {Name: "tenant_id"}, {Name: "operation_id"}, {Name: "resolution_id"},
		}}).Where("id IN ? AND redacted_at IS NULL", ids)
		if repair {
			update = update.Where("operation_id IN (?)", fleetErasureScope(tx.Model(&FleetOperation{}).Select("id")))
		}
		if err := update.Updates(changes).Error; err != nil {
			return err
		}
		counts.add("lines", int64(len(updated)))
		// RETURNING captures the resolution reference after any line-lock wait.
		// Clearing one shared note also removes it from surviving targets' views.
		for _, current := range updated {
			if current.ResolutionId.Valid && !seen[current.ResolutionId.Int64] {
				notes = append(notes, current.ResolutionId.Int64)
				seen[current.ResolutionId.Int64] = true
			}
			pending = append(pending, redaction{current.TenantId, current.OperationId, current.ID, now})
		}
		if repair {
			break
		}
		remaining -= len(ids)
		lines = lines[:0]
	}
	for batch := range slices.Chunk(pending, fleetLinesPerInsert) {
		events := make([]FleetOperationEvent, len(batch))
		for i, r := range batch {
			events[i] = FleetOperationEvent{TenantId: r.tenant, OperationId: r.operation,
				LineId: sql.NullInt64{Int64: int64(r.line), Valid: true}, At: r.at, Kind: "REDACTED"}
		}
		if err := tx.Create(&events).Error; err != nil {
			return err
		}
	}
	return redactFleetResolutionNotesOnTx(tx, notes, now, counts)
}

// redactFleetResolutionNotesOnTx clears the shared resolution notes once, after the last chunk.
//
// 🔴 ONE ORDERED LOCK PASS PER TRANSACTION, NOT ONE PER CHUNK. A resolution note is shared by
// every line it resolved, so two erasures over disjoint lines meet on the same event rows. Each
// pass is ordered by event ID, but chunks follow operation order, so locking per chunk would take
// a later chunk's lower IDs after an earlier chunk's higher ones while an erasure whose lines fit
// one chunk takes them in ID order: a cycle (40P01). Locking them all here, after every line and
// counter lock, keeps the order lines, counters, events that retention uses too.
//
// The notes are bound in batches of fleetErasureNoteBatch because a device can hold more distinct
// retained resolutions than one statement can bind (Postgres allows 65,535 parameters). The IDs
// are sorted first and the batches taken in ascending order, so the pass as a whole still locks
// in event-ID order, the same order a single statement would have used.
func redactFleetResolutionNotesOnTx(tx *gorm.DB, notes []int64, now time.Time, counts fleetRowCounts) error {
	notes = slices.Clone(notes)
	slices.Sort(notes)
	for batch := range slices.Chunk(notes, fleetErasureNoteBatch) {
		var locked []FleetOperationEvent
		if err := tx.Select("id").Where("id IN ? AND kind = 'RESOLUTION'", batch).
			Scopes(fleetEventLockOrder).Find(&locked).Error; err != nil {
			return err
		}
		res := tx.Model(&FleetOperationEvent{}).Where("id IN ? AND kind = 'RESOLUTION'", batch).
			Updates(map[string]any{"note": "", "note_redacted_at": now})
		if res.Error != nil {
			return res.Error
		}
		counts.add("events", res.RowsAffected)
	}
	return nil
}

func fleetMaintenanceNow(tx *gorm.DB) (time.Time, error) {
	if tx.Dialector.Name() != "postgres" {
		return time.Now().UTC(), nil
	}
	var now time.Time
	err := tx.Raw("SELECT clock_timestamp()").Scan(&now).Error
	return now, err
}

// RepairFleetErasure covers deletes by previous-minor pods. The correlated
// NOT EXISTS is an anti-join, including the tenant and soft-deletion predicate;
// a nullable target_id is an unresolved input, not a deleted device.
//
// 🔴 ONE PASS READS A WINDOW OF THE TENANT'S LINES, NOT ALL OF THEM. An orphan is a line whose
// device a previous-minor pod deleted, so it can be any line, however old, and nothing marks it:
// finding them is an anti-join of the lines against the devices. Run over every line, with no
// orphan to stop at, that read every retained line of the tenant on every maintenance pass. Each
// pass instead reads the next fleetErasureRepairWindow lines in device order, from the tenant's
// cursor, along the (tenant_id, target_id) index, and the cursor wraps at the end: every line is
// examined once a cycle, so an orphan made at any time, of a line of any age, is repaired within
// one cycle of the tenant's passes. The window ends at a whole device, so a device's lines are
// never split between passes. The cursor does not move past a window whose candidates filled a
// whole chunk, since the pass did not reach all of them; it does move past a device whose repair
// failed. That failure is the pass's error (the maintenance task reports it), and the device is
// tried again when the cursor next reaches it, one cycle later: a device that keeps failing must
// not hold the cursor and leave every orphan after it unvisited.
func (api *Api) RepairFleetErasure(ctx context.Context) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) {
		return errors.New("bulk-change erasure repair requires a tenant context")
	}
	db := api.passDB(ctx)
	after := api.fleetErasureCursor.get(tenant)
	// The window's last device: the device of the window-th line after the cursor. None means
	// fewer lines than a window remain, and this pass reads to the end and wraps.
	var bounds []int64
	if err := db.Model(&FleetOperationLine{}).Where("target_id > ?", after).Order("target_id").
		Offset(fleetErasureRepairWindow-1).Limit(1).Pluck("target_id", &bounds).Error; err != nil {
		return err
	}
	q := func(model string) string { return db.Statement.Quote(db.NamingStrategy.TableName(model)) }
	lines := q("FleetOperationLine")
	devices := db.Model(&Device{}).Select("1").Where(q("Device") + ".id = " + lines + ".target_id").
		Where(q("Device") + ".tenant_id = " + lines + ".tenant_id")
	ops := fleetErasureScope(db.Model(&FleetOperation{}).Select("1")).
		Where(q("FleetOperation") + ".id = " + lines + ".operation_id").Where(q("FleetOperation") + ".tenant_id = " + lines + ".tenant_id")
	window := db.Where("target_id > ?", after)
	next := int64(0) // the cursor after a finished window: the window's last device, or the start again
	if len(bounds) != 0 {
		next = bounds[0]
		window = window.Where("target_id <= ?", next)
	}
	var candidates []FleetOperationLine
	if err := window.Select("id", "target_id").Where("redacted_at IS NULL AND target_id IS NOT NULL").
		Where("NOT EXISTS (?)", devices).Where("EXISTS (?)", ops).Order("target_id, id").Limit(fleetErasureRepairChunk).Find(&candidates).Error; err != nil {
		return err
	}
	var failures []error
	seen := map[int64]bool{}
	for _, line := range candidates {
		if seen[line.TargetId.Int64] {
			continue
		}
		seen[line.TargetId.Int64] = true
		var counts fleetRowCounts
		err := api.runDeviceAttributeTx(ctx, "bulk-change-erasure-repair", func(tx *gorm.DB) error {
			counts = fleetRowCounts{} // a retried transaction starts its count again
			id := uint(line.TargetId.Int64)
			if err := lockDeviceAttributes(ctx, tx, id); err != nil {
				return err
			}
			var n int64
			if err := tx.Model(&Device{}).Where("id = ?", id).Count(&n).Error; err != nil {
				return err
			}
			if n != 0 {
				return nil
			}
			return redactFleetDeviceLinesOnTx(tx, id, true, counts)
		})
		if err != nil {
			failures = append(failures, err)
			continue
		}
		for table, n := range counts {
			bulkMetrics.maintained(bulkMetrics.repairs, table, n)
		}
	}
	if len(candidates) < fleetErasureRepairChunk {
		api.fleetErasureCursor.set(tenant, next)
	}
	// Report rows a previous-minor delete leaves behind are not this pass's:
	// MaintainDeviceConfigurationReports already removes orphans on every replica.
	return errors.Join(failures...)
}

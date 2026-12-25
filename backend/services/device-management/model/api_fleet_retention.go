// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	fleetClosedRetention    = 90 * 24 * time.Hour
	fleetOpenRetention      = 180 * 24 * time.Hour
	fleetRetentionWarning   = 14 * 24 * time.Hour
	fleetTombstoneRetention = 400 * 24 * time.Hour
	fleetRetentionExpired   = "RETENTION_EXPIRED"
)

// RetainFleetOperations runs only in the caller's tenant. Each chunk has its own
// exclusive operation fence, shared with reversal creation and posting. Re-read
// the header and reversal predicate after acquiring it, not from a stale hint.
func (api *Api) RetainFleetOperations(ctx context.Context, now time.Time) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return errors.New("bulk-change retention requires a tenant")
	}
	var failures []error
	var after uint
	db := api.passDB(ctx)
	operations := db.Statement.Quote(db.NamingStrategy.TableName("FleetOperation"))
	lines := db.Statement.Quote(db.NamingStrategy.TableName("FleetOperationLine"))
	postedLines := db.Model(&FleetOperationLine{}).Select("1").
		Where(lines + ".operation_id = " + operations + ".id AND " + lines + ".tenant_id = " + operations + ".tenant_id").
		Where("posting = 'POSTED'")
	for {
		var ops []FleetOperation
		// Old pods do not increment posted_line_count during a rolling upgrade,
		// so even new-pod increments could not make zero prove "never posted".
		// Check actual lines in the abort hint to avoid repeatedly taking the
		// exclusive fence for posted aborts before their warning/expiry window.
		// Eligibility is still re-read under that fence below.
		err := fleetRetentionProtocol(db).Select("id").Where("id > ?", after).
			Where("lines_purged_at <= ? OR (lines_purged_at IS NULL AND (pause_reason = ? OR (dispatch = 'ABORTED' AND posted_line_count = 0 AND NOT EXISTS (?)) OR (evidence = 'CLOSED' AND closed_at <= ?) OR (evidence = 'OPEN' AND created_at <= ?)))", now.Add(-fleetTombstoneRetention), fleetRetentionExpired, postedLines, now.Add(-fleetClosedRetention), now.Add(-fleetOpenRetention+fleetRetentionWarning)).
			Order("id").Limit(100).Find(&ops).Error
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
		if len(ops) == 0 {
			break
		}
		for _, hint := range ops {
			after = hint.ID
			var counts fleetRowCounts
			aborted := false
			err := api.passDB(ctx).Transaction(func(tx *gorm.DB) error {
				counts, aborted = fleetRowCounts{}, false
				if err := fleetSetLockTimeout(tx, fleetFenceWait); err != nil {
					return err
				}
				if err := fleetFence(tx, fleetOpKey(tenant, hint.ID), false, "RETENTION"); err != nil {
					return err
				}
				var op FleetOperation
				err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&op, hint.ID).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				if err != nil {
					return err
				}
				tx = fleetOperationAudit(tx, op.Kind)
				if !fleetOperationMaintainable(&op) && !fleetRetainSnapshot(&op) && !fleetHandedOver(&op) {
					// A dropped snapshot plan holds no lines and no charge; only its tombstone ages out.
					if fleetDroppedSnapshotPlan(&op) && !now.Before(op.LinesPurgedAt.Time.Add(fleetTombstoneRetention)) {
						return fleetDeleteTombstone(tx, &op, counts)
					}
					return nil
				}
				var live int64
				if err := tx.Model(&FleetOperation{}).Where("reversal_of = ?", op.ID).
					Where("dispatch IN ('PLANNING','READY','RUNNING','PAUSED') OR evidence = 'OPEN'").Count(&live).Error; err != nil {
					return err
				}
				if live != 0 {
					return nil
				}
				if op.LinesPurgedAt.Valid {
					if now.Before(op.LinesPurgedAt.Time.Add(fleetTombstoneRetention)) {
						return nil
					}
					return fleetDeleteTombstone(tx, &op, counts)
				}
				// A due expiry may also owe the warning. Queue both until
				// the chunk has acquired line and accounting locks.
				var journal []FleetOperationEvent
				flush := func() error {
					if len(journal) == 0 {
						return nil
					}
					return tx.Create(&journal).Error
				}
				if op.Evidence == "OPEN" && !now.Before(op.CreatedAt.Add(fleetOpenRetention-fleetRetentionWarning)) {
					var n int64
					if err := tx.Model(&FleetOperationEvent{}).Where("operation_id = ? AND kind = 'RETENTION_WARNING'", op.ID).Count(&n).Error; err != nil {
						return err
					}
					if n == 0 {
						journal = append(journal, FleetOperationEvent{OperationId: int64(op.ID), At: now, Kind: "RETENTION_WARNING"})
					}
				}
				var posted int64
				if fleetHandedOver(&op) {
					var unresolved int64
					if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND "+fleetOTAUnresolved, op.ID).Count(&unresolved).Error; err != nil {
						return err
					}
					if unresolved != 0 {
						return flush()
					}
				}
				if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = 'POSTED'", op.ID).Count(&posted).Error; err != nil {
					return err
				}
				neverPosted := op.Dispatch == "ABORTED" && op.PostedLineCount == 0 && posted == 0
				closedDue := op.Evidence == "CLOSED" && op.ClosedAt.Valid && !now.Before(op.ClosedAt.Time.Add(fleetClosedRetention))
				// A durable marker carries an OPEN expiry across chunks. The
				// reconciler may close evidence as soon as the lines disappear;
				// that must not restart a 90-day wait for remaining line events.
				openDue := op.PauseReason == fleetRetentionExpired || (op.Evidence == "OPEN" && !now.Before(op.CreatedAt.Add(fleetOpenRetention)))
				if !neverPosted && !closedDue && !openDue {
					return flush()
				}
				// Fence off a still-dispatching operation before removing its work.
				if openDue && op.PauseReason != fleetRetentionExpired {
					changes := map[string]any{"pause_reason": fleetRetentionExpired}
					if op.Dispatch != "DISPATCHED" && op.Dispatch != "ABORTED" {
						changes["dispatch"] = "ABORTED"
						changes["execution_epoch"] = op.ExecutionEpoch + 1
						changes["dispatched_at"] = now
						changes["state_changed_at"] = now
						changes["state_changed_by"] = ""
						aborted = true
					}
					if err := tx.Model(&op).Updates(changes).Error; err != nil {
						return err
					}
					journal = append(journal, FleetOperationEvent{OperationId: int64(op.ID), At: now, Kind: "EXPIRE", Reason: fleetRetentionExpired})
				}
				if err := fleetPurgeEvidenceChunk(tx, &op, counts); err != nil {
					return err
				}
				if err := flush(); err != nil {
					return err
				}
				var remaining int64
				if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ?", op.ID).Count(&remaining).Error; err != nil {
					return err
				}
				if remaining != 0 {
					return nil
				}
				if err := tx.Model(&FleetOperationEvent{}).Where("operation_id = ? AND (line_id IS NOT NULL OR kind IN ('RESOLUTION','VERDICT','CONTRADICTING_EVIDENCE','OVERRIDE_CHANGED','REDACTED'))", op.ID).Count(&remaining).Error; err != nil {
					return err
				}
				if remaining != 0 {
					return nil
				}
				if err := tx.Model(&FleetOperationContract{}).Where("operation_id = ? AND body <> ''", op.ID).Count(&remaining).Error; err != nil {
					return err
				}
				if remaining != 0 {
					return nil
				}
				changes := map[string]any{"lines_purged_at": now, "evidence": "CLOSED"}
				if !op.ClosedAt.Valid {
					changes["closed_at"] = now
				}
				return tx.Model(&op).Updates(changes).Error
			})
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if aborted {
				bulkMetrics.transition(FleetDispatchAborted, fleetRetentionExpired)
			}
			for table, n := range counts {
				bulkMetrics.maintained(bulkMetrics.deleted, table, n)
			}
		}
	}
	return errors.Join(failures...)
}

// A variable so a test can make retention take several passes over a few lines.
var fleetRetentionChunk = fleetMaintenanceChunk

func fleetPurgeEvidenceChunk(tx *gorm.DB, op *FleetOperation, counts fleetRowCounts) error {
	id := op.ID
	var lines []uint
	if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ?", id).Scopes(fleetLineLockOrder).
		Limit(fleetRetentionChunk).Pluck("id", &lines).Error; err != nil {
		return err
	}
	// Capture contra identities before deletion, journal them only after
	// the DELETE statement trigger has applied all accounting deltas.
	eventsToRecord, err := fleetPurgedContras(tx, op, lines)
	if err != nil {
		return err
	}
	res := tx.Where("id IN ?", lines).Delete(&FleetOperationLine{})
	if res.Error != nil {
		return res.Error
	}
	if len(eventsToRecord) != 0 {
		if err := tx.CreateInBatches(&eventsToRecord, fleetLinesPerInsert).Error; err != nil {
			return err
		}
	}
	counts.add("lines", res.RowsAffected)
	// In the same transaction as the delete: admission reads the lines an operation still holds as
	// target_count - purged_line_count, so the two must never disagree.
	if res.RowsAffected != 0 {
		if err := tx.Model(&FleetOperation{ID: id}).
			UpdateColumn("purged_line_count", gorm.Expr("purged_line_count + ?", res.RowsAffected)).Error; err != nil {
			return err
		}
	}
	var events []uint
	if err := tx.Model(&FleetOperationEvent{}).Where("operation_id = ? AND (line_id IS NOT NULL OR kind IN ('RESOLUTION','VERDICT','CONTRADICTING_EVIDENCE','OVERRIDE_CHANGED','REDACTED'))", id).
		Scopes(fleetEventLockOrder).Limit(fleetMaintenanceChunk).Pluck("id", &events).Error; err != nil {
		return err
	}
	res = tx.Where("id IN ?", events).Delete(&FleetOperationEvent{})
	if res.Error != nil {
		return res.Error
	}
	counts.add("events", res.RowsAffected)
	// Keep the sealed body while any line survives: settlement validates a keyed
	// line's image against it, and a later chunk removes those lines.
	var left []uint
	if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ?", id).Limit(1).Pluck("id", &left).Error; err != nil {
		return err
	}
	if len(left) != 0 {
		return nil
	}
	contracts := tx.Model(&FleetOperationContract{}).Select("id").Where("operation_id = ? AND body <> ''", id).Order("id").Limit(fleetMaintenanceChunk)
	return tx.Model(&FleetOperationContract{}).Where("id IN (?)", contracts).Update("body", "").Error
}

func fleetDeleteTombstone(tx *gorm.DB, op *FleetOperation, counts fleetRowCounts) error {
	for _, step := range []struct {
		model any
		table string
	}{{&FleetOperationEvent{}, "events"}, {&FleetOperationContract{}, "contracts"}} {
		model := step.model
		var ids []uint
		query := tx.Model(model).Where("operation_id = ?", op.ID).Order("id").Limit(fleetMaintenanceChunk)
		if _, events := model.(*FleetOperationEvent); events {
			query = query.Scopes(fleetEventLockOrder)
		}
		if err := query.Pluck("id", &ids).Error; err != nil {
			return err
		}
		res := tx.Where("id IN ?", ids).Delete(model)
		if res.Error != nil {
			return res.Error
		}
		counts.add(step.table, res.RowsAffected)
		var n int64
		if err := tx.Model(model).Where("operation_id = ?", op.ID).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return nil
		}
	}
	res := tx.Where("operation_id = ?", op.ID).Delete(&FleetOperationRuntime{})
	if res.Error != nil {
		return res.Error
	}
	counts.add("runtime", res.RowsAffected)
	res = tx.Delete(op)
	counts.add("operations", res.RowsAffected)
	return res.Error
}

// Only post-planning v2 operations enter regular retention. Earlier plans
// remain the planner's responsibility until reduced to a tombstone.
func fleetRetainSnapshot(op *FleetOperation) bool {
	return fleetSnapshotV2(op) && (op.Dispatch == FleetDispatchRunning || op.Dispatch == FleetDispatchPaused ||
		op.Dispatch == FleetDispatchDispatched || op.Dispatch == FleetDispatchAborted)
}

func fleetRetentionProtocol(db *gorm.DB) *gorm.DB {
	return db.Where("("+fleetMaintenanceSQL()+") OR "+fleetHandoffSQL+" OR ("+fleetSnapshotV2SQL+" AND dispatch IN ('RUNNING','PAUSED','DISPATCHED','ABORTED')) OR ("+fleetSnapshotPlanSQL+" AND dispatch = ? AND lines_purged_at IS NOT NULL)", FleetDispatchAborted)
}

func fleetDroppedSnapshotPlan(op *FleetOperation) bool {
	return fleetIsSnapshotPlan(op) && op.Dispatch == FleetDispatchAborted && op.LinesPurgedAt.Valid
}

// Like the expiry sweep's cursor, this is advisory, process-local state. A new
// replica starts at the beginning; an interrupted pass resumes after its last
// attempted tenant, so one tenant cannot consume every pass's budget.
type fleetMaintenanceCursor struct {
	sync.Mutex
	after string
}

// MaintainFleetOperations is a nonblocking singleton per pass, not a leader.
// Discovery is the shared tenant-ID listing, so no row content crosses tenants
// and no new isolation bypass is needed; repair and retention each run under
// that tenant's own context and apply their own driver-protocol filter.
func (api *Api) MaintainFleetOperations(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	pass := func(ctx context.Context) error {
		store := &rdb.RdbManager{Database: api.passDB(ctx)}
		tenants, err := store.TenantsWith(ctx, &FleetOperation{})
		if err != nil {
			return err
		}
		api.fleetMaintenanceCursor.Lock()
		after := api.fleetMaintenanceCursor.after
		api.fleetMaintenanceCursor.Unlock()
		if i := slices.Index(tenants, after); i >= 0 {
			tenants = append(tenants[i+1:], tenants[:i+1]...)
		}
		// If the cursor's tenant disappeared, restart in discovery order. With
		// a stable tenant set and budget to start at least one tenant per pass,
		// every tenant is attempted within at most len(tenants) acquired passes.
		_, err = core.ForEachTenant(ctx, tenants, func(tctx context.Context, tenant string) error {
			// Advance before work: repair or retention can exhaust the deadline.
			api.fleetMaintenanceCursor.Lock()
			api.fleetMaintenanceCursor.after = tenant
			api.fleetMaintenanceCursor.Unlock()
			repairErr := api.RepairFleetErasure(tctx)
			now, err := fleetMaintenanceNow(api.passDB(tctx))
			if err != nil {
				return errors.Join(repairErr, err)
			}
			return errors.Join(repairErr, api.RetainFleetOperations(tctx, now))
		})
		return err
	}
	return api.runSingletonPass(ctx, "device-management-bulk-change-maintenance", pass)
}

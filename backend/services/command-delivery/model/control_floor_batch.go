// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const (
	dispatchPriorityBudget = dispatchFloorInterval / 2
	dispatchFloorWriteTime = 50 * time.Millisecond
	dispatchFloorReadTime  = 100 * time.Millisecond
	enforcingFloorKeys     = `FROM control_admission_policies p
		LEFT JOIN control_activation_identities i ON i.tenant_id = p.tenant_id
		LEFT JOIN command_control_floors f ON f.tenant_id = p.tenant_id
			AND f.placement_epoch = COALESCE(i.placement_epoch, 0)
			AND f.incarnation = COALESCE(i.erasure_epoch, 0)`
	enforcingFloorAge = `CASE WHEN f.observed_at < f.synced_at THEN f.observed_at ELSE f.synced_at END`
)

// syncEnforcingFloors ranks overdue floors before dividing them into replica
// claims. The read deadline is shared by every page and leaves time to persist
// healthy observations. Retrying last tick's failures after other overdue
// tenants prevents one failing primary from monopolizing the next pass.
func (api *Api) syncEnforcingFloors(ctx context.Context, group int, scan *controlFloorScan) error {
	ctx, cancel := context.WithTimeout(ctx, dispatchPriorityBudget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	readCtx, stopReads := context.WithDeadline(ctx, deadline.Add(-dispatchFloorWriteTime))
	defer stopReads()
	cutoff := api.dispatchClock().Add(-dispatchPriorityBudget)
	var due []string
	if err := api.ControlJournal.WithFloorRefresh(readCtx, group, func(tx *gorm.DB) error {
		return tx.Raw(`SELECT p.tenant_id `+enforcingFloorKeys+`
			WHERE p.effective = ? AND (f.synced_at IS NULL OR (`+enforcingFloorAge+`) <= ?)
			ORDER BY CASE WHEN p.tenant_id IN ? THEN 1 ELSE 0 END,
				(`+enforcingFloorAge+`) NULLS FIRST, p.tenant_id LIMIT ?`,
			control.ModeEnforce, cutoff, scan.failed, dispatchFloorCapacity).Scan(&due).Error
	}); err != nil {
		return err
	}
	scan.failed = nil
	var passErr error
	for page := range slices.Chunk(due, dispatchFloorPage) {
		if err := readCtx.Err(); err != nil {
			return errors.Join(passErr, err)
		}
		var failed []string
		err := api.ControlJournal.WithFloorRefresh(ctx, group, func(tx *gorm.DB) error {
			owned := page
			if tx.Dialector.Name() == "postgres" {
				owned = nil
				if err := tx.Model(&controljournal.Policy{}).Where("tenant_id IN ? AND effective = ?", page, control.ModeEnforce).
					Where("pg_try_advisory_xact_lock(hashtextextended('dispatch-floor/' || tenant_id, 0))").
					Pluck("tenant_id", &owned).Error; err != nil || len(owned) == 0 {
					return err
				}
			}
			// A new snapshot after the claims sees a peer's refresh even when
			// it committed while we were acquiring the advisory locks.
			var stale []string
			if err := tx.Raw(`SELECT p.tenant_id `+enforcingFloorKeys+`
				WHERE p.tenant_id IN ? AND p.effective = ? AND (f.synced_at IS NULL OR (`+enforcingFloorAge+`) <= ?)`,
				owned, control.ModeEnforce, cutoff).Scan(&stale).Error; err != nil || len(stale) == 0 {
				return err
			}
			// Keep the original ranking, including the penalty for failures.
			tenants := slices.DeleteFunc(slices.Clone(page), func(tenant string) bool { return !slices.Contains(stale, tenant) })
			facts := api.readFloorBatch(readCtx, group, tenants)
			for i, fact := range facts {
				if !fact.Valid() || fact.Tenant != tenants[i] {
					failed = append(failed, tenants[i])
				}
			}
			_, err := api.writeFloorBatch(ctx, tx, group, tenants, facts)
			return err
		})
		if err != nil {
			// A failed page has no committed refreshes. Let later pages use
			// the remaining budget and put the failed page behind them next tick.
			passErr = errors.Join(passErr, err)
			failed = page
		}
		scan.failed = append(scan.failed, failed...)
	}
	return passErr
}

// DM reads are tenant-scoped. Never hold a purge or floor lock across one.
func (api *Api) readFloorBatch(ctx context.Context, group int, tenants []string) []control.ClaimFloor {
	facts := make([]control.ClaimFloor, len(tenants))
	// The existing device-management evidence pool admits two reads at once.
	const concurrency = 2
	var workers sync.WaitGroup
	for worker := range min(concurrency, len(tenants)) {
		workers.Go(func() {
			for i := worker; i < len(tenants) && ctx.Err() == nil; i += concurrency {
				tctx := core.WithTenant(ctx, tenants[i])
				if api.RDB.EvidencePlacementOf(tctx).Group != group {
					continue
				}
				call, cancel := context.WithTimeout(tctx, dispatchFloorReadTime)
				fact, err := api.readControlFloor(call)
				cancel()
				if err == nil {
					facts[i] = fact
				}
			}
		})
	}
	workers.Wait()
	return facts
}

func (api *Api) writeFloorBatch(ctx context.Context, tx *gorm.DB, group int, tenants []string, facts []control.ClaimFloor) (int, error) {
	// Take the same fence as WithCapture, once for the batch. Resolve the
	// incarnation under it and reject observations predating a completed purge.
	if tx.Dialector.Name() == "postgres" {
		if err := tx.Exec("LOCK TABLE purged_tenants IN SHARE MODE NOWAIT").Error; err != nil {
			return 0, err
		}
	}
	var purges []rdb.PurgedTenant
	if err := tx.Where("token IN ?", tenants).Order("(completed_at IS NULL), epoch").Find(&purges).Error; err != nil {
		return 0, err
	}
	latest := make(map[string]rdb.PurgedTenant)
	for _, purge := range purges {
		latest[purge.Token] = purge
	}
	var busy []string
	if tx.Dialector.Name() == "postgres" {
		// Lock only existing, available keys. Keep first inserts eligible.
		// Bound the residual race with a concurrent first broker insert.
		if err := tx.Exec("SET LOCAL lock_timeout = '20ms'").Error; err != nil {
			return 0, err
		}
		if err := tx.Raw(`WITH available AS (
			SELECT tenant_id, placement_epoch, incarnation FROM command_control_floors
			WHERE tenant_id IN ? FOR NO KEY UPDATE SKIP LOCKED)
			SELECT tenant_id FROM command_control_floors WHERE tenant_id IN ?
			AND (tenant_id, placement_epoch, incarnation) NOT IN (SELECT * FROM available)`, tenants, tenants).Scan(&busy).Error; err != nil {
			return 0, err
		}
	}
	rows := make([]commandControlFloor, 0, len(facts))
	for i, fact := range facts {
		tenant := tenants[i]
		placement := api.RDB.EvidencePlacementOf(core.WithTenant(ctx, tenant))
		if !fact.Valid() || fact.Tenant != tenant || fact.Group != group || placement.Group != group ||
			fact.Placement != placement.Generation || slices.Contains(busy, tenant) {
			continue
		}
		var epoch int64
		if purge, found := latest[tenant]; found {
			if purge.CompletedAt == nil || !fact.ObservedAt.After(*purge.CompletedAt) {
				continue
			}
			epoch = purge.Epoch.UnixMicro()
		}
		rows = append(rows, observedFloor(fact, epoch, true))
	}
	if len(rows) == 0 {
		return 0, nil
	}
	result := tx.Clauses(floorConflict(true)).Create(&rows)
	return int(result.RowsAffected), result.Error
}

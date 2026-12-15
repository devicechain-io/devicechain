// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"slices"
	"sync"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// syncEnforcingFloors is the priority lane of an enforcing build: every
// ENFORCE tenant of the shard, in pages of one transaction each, before the
// general scan spends what is left of the tick. It starts from the first
// tenant every tick; tenants a replica refreshed within the last half tick
// are skipped, so the lane still progresses through a long tail. Every
// tenant it lists is recorded in owned, so the general scan never queues
// behind a busy enforcing tenant's row locks on the shared evidence
// connection. It reports whether it reached the end of the lane.
func (api *Api) syncEnforcingFloors(ctx context.Context, group int, owned map[string]bool) (complete bool) {
	after := ""
	cutoff := api.dispatchClock().Add(-dispatchFloorInterval / 2)
	for ctx.Err() == nil {
		var page []string
		err := api.ControlJournal.WithFloorRefresh(ctx, group, func(tx *gorm.DB) error {
			if err := tx.Model(&controljournal.Policy{}).Where("effective = ? AND tenant_id > ?", control.ModeEnforce, after).
				Order("tenant_id").Limit(dispatchFloorPage).Pluck("tenant_id", &page).Error; err != nil || len(page) == 0 {
				return err
			}
			after = page[len(page)-1]
			for _, tenant := range page {
				owned[tenant] = true
			}
			// Claim before remote I/O. A late replica also skips work just
			// committed by a peer. Claims disappear on rollback or pod loss.
			claim := ""
			if tx.Dialector.Name() == "postgres" {
				claim = " AND pg_try_advisory_xact_lock(hashtextextended('dispatch-floor/' || p.tenant_id, 0))"
			}
			var tenants []string
			if err := tx.Raw(`SELECT p.tenant_id FROM control_admission_policies p
				WHERE p.tenant_id IN ? AND p.effective = ? AND NOT EXISTS (
					SELECT 1 FROM command_control_floors f WHERE f.tenant_id = p.tenant_id AND f.synced_at > ?)`+claim,
				page, control.ModeEnforce, cutoff).Scan(&tenants).Error; err != nil || len(tenants) == 0 {
				return err
			}
			// Leave time to persist healthy peers if a remote call stalls.
			readCtx, cancel := context.WithTimeout(ctx, dispatchFloorInterval/2)
			facts := api.readFloorBatch(readCtx, group, tenants)
			cancel()
			_, err := api.writeFloorBatch(ctx, tx, group, tenants, facts)
			return err
		})
		if err != nil {
			return false
		}
		if len(page) < dispatchFloorPage {
			return true
		}
	}
	return false
}

// DM reads are tenant-scoped. Never hold a purge or floor lock across one.
func (api *Api) readFloorBatch(ctx context.Context, group int, tenants []string) []control.ClaimFloor {
	facts := make([]control.ClaimFloor, len(tenants))
	const concurrency = 8
	var workers sync.WaitGroup
	for worker := range min(concurrency, len(tenants)) {
		workers.Go(func() {
			for i := worker; i < len(tenants) && ctx.Err() == nil; i += concurrency {
				tctx := core.WithTenant(ctx, tenants[i])
				if api.RDB.EvidencePlacementOf(tctx).Group != group {
					continue
				}
				if fact, err := api.readControlFloor(tctx); err == nil {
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

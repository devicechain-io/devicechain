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
// healthy observations. Retrying earlier failures after other overdue
// tenants prevents one failing primary from monopolizing the next pass.
//
// Each page keeps its claims, and so its transaction, while it reads. That is what stops a
// peer from repeating the reads. It costs no one else: the connection serves this worker
// alone, and the claims are only ever tried. The row and purge locks that others do wait for
// are taken in writeFloorBatch, after the last read.
func (api *Api) syncEnforcingFloors(ctx context.Context, group int, scan *controlFloorScan) error {
	ctx, cancel := context.WithTimeout(ctx, dispatchPriorityBudget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	readCtx, stopReads := context.WithDeadline(ctx, deadline.Add(-dispatchFloorWriteTime))
	defer stopReads()
	cutoff := api.dispatchClock().UTC().Add(-dispatchPriorityBudget)
	var due []string
	if err := api.ControlJournal.WithFloorRefresh(readCtx, group, func(tx *gorm.DB) error {
		return tx.Raw(`SELECT p.tenant_id `+enforcingFloorKeys+`
			WHERE p.effective = ? AND (f.synced_at IS NULL OR (`+enforcingFloorAge+`) <= ?)
			ORDER BY (`+enforcingFloorAge+`) NULLS FIRST, p.tenant_id LIMIT ?`,
			control.ModeEnforce, cutoff, dispatchFloorCapacity).Scan(&due).Error
	}); err != nil {
		return err
	}
	scan.failed.next()
	slices.SortStableFunc(due, scan.failed.rank(due))
	var passErr error
	for page := range slices.Chunk(due, dispatchFloorPage) {
		if err := readCtx.Err(); err != nil {
			return errors.Join(passErr, err)
		}
		// Tenants that were tried, and whether that went well. One that the pass had no time
		// for, or that a peer owns, keeps its rank.
		tried := make(map[string]bool)
		var refused []string
		err := api.ControlJournal.WithFloorRefresh(ctx, group, func(tx *gorm.DB) error {
			owned, err := claimDispatchKeys(tx, "dispatch-floor/", page)
			if err != nil || len(owned) == 0 {
				return err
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
			facts, attempts := api.readFloorBatch(readCtx, group, tenants)
			for i, attempt := range attempts {
				if attempt != floorNotTried {
					tried[tenants[i]] = attempt == floorRead
				}
			}
			refused, err = api.writeFloorBatch(ctx, tx, group, tenants, facts)
			return err
		})
		for tenant, ok := range tried {
			// Without a commit nothing was stored, which is no tenant's fault.
			if !ok || err == nil {
				scan.failed.record(tenant, !ok || slices.Contains(refused, tenant))
			}
		}
		// Let later pages use the remaining budget.
		passErr = errors.Join(passErr, err)
	}
	return passErr
}

type floorAttempt int

const (
	floorNotTried floorAttempt = iota
	floorRead
	floorFailed
)

// readFloorBatch reads each tenant's floor from device-management until ctx ends.
func (api *Api) readFloorBatch(ctx context.Context, group int, tenants []string) ([]floorObservation, []floorAttempt) {
	facts := make([]floorObservation, len(tenants))
	signed, _ := api.ControlEvidence.(continuityFloorReader)
	attempts := make([]floorAttempt, len(tenants))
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
				obs, err := api.readFloorObservation(call, signed)
				cancel()
				switch {
				case err == nil && obs.fact.Valid() && obs.fact.Tenant == tenants[i] && (signed == nil || obs.evidence != nil):
					facts[i], attempts[i] = obs, floorRead
				case ctx.Err() == nil: // Otherwise the pass ended, not this tenant's own time.
					attempts[i] = floorFailed
				}
			}
		})
	}
	workers.Wait()
	return facts, attempts
}

// writeFloorBatch stores the facts in one statement. If that fails it stores them one by
// one, and returns the tenants whose own row was refused.
func (api *Api) writeFloorBatch(ctx context.Context, tx *gorm.DB, group int, tenants []string, facts []floorObservation) (refused []string, err error) {
	// Take the same fence as WithCapture, once for the batch. Resolve the
	// incarnation under it and reject observations predating a completed purge.
	if tx.Dialector.Name() == "postgres" {
		if err := tx.Exec("LOCK TABLE purged_tenants IN SHARE MODE NOWAIT").Error; err != nil {
			return nil, err
		}
	}
	var purges []rdb.PurgedTenant
	if err := tx.Where("token IN ?", tenants).Order("(completed_at IS NULL), epoch").Find(&purges).Error; err != nil {
		return nil, err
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
			return nil, err
		}
		if err := tx.Raw(`WITH available AS (
			SELECT tenant_id, placement_epoch, incarnation FROM command_control_floors
			WHERE tenant_id IN ? FOR NO KEY UPDATE SKIP LOCKED)
			SELECT tenant_id FROM command_control_floors WHERE tenant_id IN ?
			AND (tenant_id, placement_epoch, incarnation) NOT IN (SELECT * FROM available)`, tenants, tenants).Scan(&busy).Error; err != nil {
			return nil, err
		}
	}
	// All statements must still be current after the locks. One clock
	// round trip per row would consume the page's reserved write budget.
	now, err := api.floorRouteTime(tx)
	if err != nil {
		return nil, err
	}
	rows := make([]commandControlFloor, 0, len(facts))
	for i, obs := range facts {
		fact := obs.fact
		tenant := tenants[i]
		if !fact.Valid() || slices.Contains(busy, tenant) {
			// Failed reads are ranked by the caller. A locked row is still pending.
			continue
		}
		tctx := core.WithTenant(ctx, tenant)
		placement := api.RDB.EvidencePlacementOf(tctx)
		if fact.Tenant != tenant || fact.Group != group || placement.Group != group {
			refused = append(refused, tenant)
			continue
		}
		var epoch int64
		if purge, found := latest[tenant]; found {
			if purge.CompletedAt == nil || !fact.ObservedAt.After(*purge.CompletedAt) {
				refused = append(refused, tenant)
				continue
			}
			epoch = purge.Epoch.UnixMicro()
		}
		if obs.evidence != nil {
			tctx = obs.evidence
		}
		route, err := api.floorRouteAt(tctx, dispatchTenantEpoch{tenant: tenant, epoch: epoch, placement: placement}, now)
		if err != nil || obs.evidence != nil && route.Floors == nil || !acceptsFloor(route, fact) {
			refused = append(refused, tenant)
			continue
		}
		row := observedFloor(fact, epoch, true)
		row.PlacementEpoch = route.Pin
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return refused, nil
	}
	store := func(rows []commandControlFloor) error {
		// A savepoint, so that a refusal costs no more than its own rows.
		return tx.Transaction(func(tx *gorm.DB) error { return tx.Clauses(floorConflict(true)).Create(&rows).Error })
	}
	if store(rows) == nil {
		return refused, nil
	}
	for _, row := range rows {
		if err := store([]commandControlFloor{row}); err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			refused = append(refused, row.TenantId)
		}
	}
	return refused, nil
}

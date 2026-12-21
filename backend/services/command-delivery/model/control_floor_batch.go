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
		var tenants []string
		var outcomes []floorOutcome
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
			tenants = slices.DeleteFunc(slices.Clone(page), func(tenant string) bool { return !slices.Contains(stale, tenant) })
			var facts []floorObservation
			facts, outcomes = api.readFloorBatch(readCtx, group, tenants)
			return api.writeFloorBatch(ctx, tx, group, tenants, facts, outcomes)
		})
		for i, outcome := range outcomes {
			// Without a commit nothing was stored, which is no tenant's fault. One that the
			// pass had no time for, or that a peer owns, keeps its rank.
			if outcome == floorNotTried || err != nil && outcome != floorFailed {
				continue
			}
			// A busy or superseded tenant is still overdue. It goes behind the others as a
			// failure does: at the front, a page of them would use up every pass.
			scan.failed.record(tenants[i], outcome != floorStored)
		}
		// Let later pages use the remaining budget.
		passErr = errors.Join(passErr, err)
	}
	return passErr
}

// floorOutcome is what one tenant's turn in a pass came to.
type floorOutcome int

const (
	floorNotTried   floorOutcome = iota
	floorRead                    // read, and not written yet
	floorStored                  // the observation is in this transaction
	floorFailed                  // the read failed
	floorRefused                 // the observation or its evidence was not acceptable
	floorBusy                    // another writer holds the stored floor
	floorSuperseded              // the stored floor is ahead of the observation
)

// readFloorBatch reads each tenant's floor from device-management until ctx ends.
func (api *Api) readFloorBatch(ctx context.Context, group int, tenants []string) ([]floorObservation, []floorOutcome) {
	facts := make([]floorObservation, len(tenants))
	signed, _ := api.ControlEvidence.(continuityFloorReader)
	outcomes := make([]floorOutcome, len(tenants))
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
					facts[i], outcomes[i] = obs, floorRead
				case ctx.Err() == nil: // Otherwise the pass ended, not this tenant's own time.
					outcomes[i] = floorFailed
				}
			}
		})
	}
	workers.Wait()
	return facts, outcomes
}

// errFloorEvidenceLapsed rolls back rows whose evidence did not last until they were stored.
var errFloorEvidenceLapsed = errors.New("claim floor evidence lapsed while it was stored")

type floorWrite struct {
	turn int // index of the tenant's outcome
	row  commandControlFloor
}

// writeFloorBatch stores what was read in one statement, or one by one if that fails, and
// settles the outcome of every tenant that was read.
func (api *Api) writeFloorBatch(ctx context.Context, tx *gorm.DB, group int, tenants []string, facts []floorObservation, outcomes []floorOutcome) error {
	// Take the same fence as WithCapture, once for the batch. Resolve the
	// incarnation under it and reject observations predating a completed purge.
	if tx.Dialector.Name() == "postgres" {
		if err := tx.Exec("LOCK TABLE purged_tenants IN SHARE MODE NOWAIT").Error; err != nil {
			return err
		}
	}
	var purges []rdb.PurgedTenant
	if err := tx.Where("token IN ?", tenants).Order("(completed_at IS NULL), epoch").Find(&purges).Error; err != nil {
		return err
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
			return err
		}
		if err := tx.Raw(`WITH available AS (
			SELECT tenant_id, placement_epoch, incarnation FROM command_control_floors
			WHERE tenant_id IN ? FOR NO KEY UPDATE SKIP LOCKED)
			SELECT tenant_id FROM command_control_floors WHERE tenant_id IN ?
			AND (tenant_id, placement_epoch, incarnation) NOT IN (SELECT * FROM available)`, tenants, tenants).Scan(&busy).Error; err != nil {
			return err
		}
	}
	// certify builds the row of one observation if its evidence is good at now.
	certify := func(turn int, now time.Time) (row commandControlFloor, ok bool) {
		tenant, fact, evidence := tenants[turn], facts[turn].fact, facts[turn].evidence
		tctx := core.WithTenant(ctx, tenant)
		placement := api.RDB.EvidencePlacementOf(tctx)
		if fact.Tenant != tenant || fact.Group != group || placement.Group != group {
			return row, false
		}
		var epoch int64
		if purge, found := latest[tenant]; found {
			if purge.CompletedAt == nil || !fact.ObservedAt.After(*purge.CompletedAt) {
				return row, false
			}
			epoch = purge.Epoch.UnixMicro()
		}
		if evidence != nil {
			tctx = evidence
		}
		route, err := api.floorRouteAt(tctx, dispatchTenantEpoch{tenant: tenant, epoch: epoch, placement: placement}, now)
		if err != nil || evidence != nil && route.Floors == nil || !acceptsFloor(route, fact) {
			return row, false
		}
		row = observedFloor(fact, epoch, true)
		row.PlacementEpoch = route.Pin
		return row, true
	}
	// One clock round trip per row would consume the page's reserved write budget.
	now, err := api.floorRouteTime(tx)
	if err != nil {
		return err
	}
	var writes []floorWrite
	for i, outcome := range outcomes {
		if outcome != floorRead {
			continue
		}
		if slices.Contains(busy, tenants[i]) {
			outcomes[i] = floorBusy
		} else if row, ok := certify(i, now); ok {
			writes = append(writes, floorWrite{turn: i, row: row})
		} else {
			outcomes[i] = floorRefused
		}
	}
	// An upsert can still wait for a writer whose first insert was not visible above. Read
	// the clock again after the last wait: evidence that lapsed meanwhile takes its rows
	// back, and the others are stored again. Every round drops a tenant, and ctx ends them.
	for len(writes) != 0 {
		err := tx.Transaction(func(tx *gorm.DB) error {
			if err := upsertFloors(ctx, tx, writes, outcomes); err != nil {
				return err
			}
			now, err := api.floorRouteTime(tx)
			if err != nil {
				return err
			}
			var lapsed error
			for _, write := range writes {
				if outcomes[write.turn] != floorStored {
					continue
				}
				if row, ok := certify(write.turn, now); !ok || row.PlacementEpoch != write.row.PlacementEpoch {
					outcomes[write.turn], lapsed = floorRefused, errFloorEvidenceLapsed
				}
			}
			return lapsed
		})
		if !errors.Is(err, errFloorEvidenceLapsed) {
			return err
		}
		writes = slices.DeleteFunc(writes, func(write floorWrite) bool { return outcomes[write.turn] == floorRefused })
	}
	return nil
}

func upsertFloors(ctx context.Context, tx *gorm.DB, writes []floorWrite, outcomes []floorOutcome) error {
	store := func(writes []floorWrite) error {
		rows := make([]commandControlFloor, len(writes))
		tenants := make([]string, len(writes))
		for i, write := range writes {
			rows[i], tenants[i] = write.row, write.row.TenantId
		}
		// A savepoint, so that a refusal costs no more than its own rows.
		return tx.Transaction(func(tx *gorm.DB) error {
			res := tx.Clauses(floorConflict(true)).Create(&rows)
			if res.Error != nil {
				return res.Error
			}
			// The conflict clause keeps a stored floor that is ahead, without an error.
			var stored []commandControlFloor
			if res.RowsAffected != int64(len(rows)) {
				if err := rdb.FindByKeys(tx, &stored, "tenant_id", tenants); err != nil {
					return err
				}
			}
			for _, write := range writes {
				outcomes[write.turn] = floorStored
				if slices.ContainsFunc(stored, write.row.supersededBy) {
					outcomes[write.turn] = floorSuperseded
				}
			}
			return nil
		})
	}
	if store(writes) == nil {
		return nil
	}
	for i, write := range writes {
		if err := store(writes[i : i+1]); err != nil {
			if ctx.Err() != nil {
				return err
			}
			outcomes[write.turn] = floorRefused
		}
	}
	return nil
}

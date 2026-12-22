// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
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
	dispatchFloorLockWait  = 10 * time.Millisecond
	enforcingFloorKeys     = `FROM control_admission_policies p
		LEFT JOIN control_activation_identities i ON i.tenant_id = p.tenant_id
		LEFT JOIN command_control_floors f ON f.tenant_id = p.tenant_id
			AND f.placement_epoch = COALESCE(i.placement_epoch, 0)
			AND f.incarnation = COALESCE(i.erasure_epoch, 0)`
	enforcingFloorAge = `CASE WHEN f.observed_at < f.synced_at THEN f.observed_at ELSE f.synced_at END`
)

// syncEnforcingFloors refreshes the overdue floors of the ENFORCE tenants, in tenant order
// from where the last pass stopped. A pass moves on over every tenant whose turn is over,
// whatever came of it: stored, refused, busy, superseded, read by a peer, or rolled back with
// its page. Nothing that a tenant did before decides when its next turn comes.
//
// The bound: a pass gives at least 8 turns even if every read uses its full time (two at
// once, dispatchFloorReadTime each, while the pass's own queries leave 400 ms for them), so
// with n overdue tenants each has a turn within n/8 passes, rounded up. A tenant that the end of a pass interrupts
// has not had its turn, and is the first of the next pass. The first tenant of a pass had all
// of it, so its turn is over even then and each pass moves on by one at the very least.
//
// The price is that a healthy tenant waits for its place in the round behind stalled ones.
//
// Each page keeps its claims, and so its transaction, while it reads. That is what stops a
// peer from repeating the reads. It costs no one else: the connection serves this worker
// alone, and the claims are only ever tried. The row and purge locks that others do wait for
// are taken in writeFloorBatch, after the last read.
func (api *Api) syncEnforcingFloors(ctx context.Context, group int, scan *controlFloorScan) error {
	ctx, cancel := context.WithTimeout(ctx, dispatchPriorityBudget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	// The read deadline is shared by every page and leaves time to store what was read.
	readCtx, stopReads := context.WithDeadline(ctx, deadline.Add(-dispatchFloorWriteTime))
	defer stopReads()
	cutoff := api.dispatchClock().UTC().Add(-dispatchPriorityBudget)
	var due []string
	if err := api.ControlJournal.WithFloorRefresh(readCtx, group, func(tx *gorm.DB) error {
		return tx.Raw(`SELECT p.tenant_id `+enforcingFloorKeys+`
			WHERE p.effective = ? AND (f.synced_at IS NULL OR (`+enforcingFloorAge+`) <= ?)
			ORDER BY p.tenant_id <= ?, p.tenant_id LIMIT ?`,
			control.ModeEnforce, cutoff, scan.enforcing, dispatchFloorCapacity).Scan(&due).Error
	}); err != nil {
		return err
	}
	var passErr error
	first := true
	for page := range slices.Chunk(due, dispatchFloorPage) {
		if err := readCtx.Err(); err != nil {
			return errors.Join(passErr, err)
		}
		var tenants []string
		var turns int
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
			tenants = slices.DeleteFunc(slices.Clone(page), func(tenant string) bool { return !slices.Contains(stale, tenant) })
			var observed []floorObservation
			observed, turns = api.readFloorBatch(readCtx, group, tenants)
			return api.writeFloorBatch(ctx, tx, group, observed)
		})
		over := len(page)
		if turns < len(tenants) {
			over = slices.Index(page, tenants[turns])
		} else if err != nil && tenants == nil && readCtx.Err() != nil {
			over = 0 // The pass ended before the page's first read.
		}
		if first {
			over = max(over, 1)
		}
		first = false
		if over > 0 {
			scan.enforcing = page[over-1]
		}
		// Let later pages use the remaining budget.
		passErr = errors.Join(passErr, err)
	}
	return passErr
}

// readFloorBatch reads the tenants' floors from device-management, in order, until ctx ends.
// It returns what may be stored, and how many leading tenants have had their turn.
func (api *Api) readFloorBatch(ctx context.Context, group int, tenants []string) (observed []floorObservation, turns int) {
	facts := make([]floorObservation, len(tenants))
	over := make([]bool, len(tenants))
	signed, _ := api.ControlEvidence.(continuityFloorReader)
	// The existing device-management evidence pool admits two reads at once.
	const concurrency = 2
	var next atomic.Int64
	var workers sync.WaitGroup
	for range min(concurrency, len(tenants)) {
		workers.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= len(tenants) {
					return
				}
				tctx := core.WithTenant(ctx, tenants[i])
				if api.RDB.EvidencePlacementOf(tctx).Group != group {
					over[i] = true
					continue
				}
				call, cancel := context.WithTimeout(tctx, dispatchFloorReadTime)
				obs, err := api.readFloorObservation(call, signed)
				cancel()
				if err == nil && obs.fact.Valid() && obs.fact.Tenant == tenants[i] && (signed == nil || obs.evidence != nil) {
					facts[i] = obs
				}
				// If the pass ended, the read may have had less than its own time.
				over[i] = err == nil || ctx.Err() == nil
			}
		})
	}
	workers.Wait()
	if turns = slices.Index(over, false); turns < 0 {
		turns = len(tenants)
	}
	return slices.DeleteFunc(facts, func(obs floorObservation) bool { return obs.fact.Tenant == "" }), turns
}

// errFloorEvidenceLapsed rolls back rows whose evidence did not last until they were stored.
var errFloorEvidenceLapsed = errors.New("claim floor evidence lapsed while it was stored")

type floorWrite struct {
	obs floorObservation
	row commandControlFloor
}

// writeFloorBatch stores the observations that are acceptable. The other tenants stay overdue.
func (api *Api) writeFloorBatch(ctx context.Context, tx *gorm.DB, group int, observed []floorObservation) error {
	if len(observed) == 0 {
		return nil
	}
	tenants := make([]string, len(observed))
	for i, obs := range observed {
		tenants[i] = obs.fact.Tenant
	}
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
	// certify builds the row of one observation if its evidence is good at now.
	certify := func(obs floorObservation, now time.Time) (row commandControlFloor, ok bool) {
		tctx := core.WithTenant(ctx, obs.fact.Tenant)
		placement := api.RDB.EvidencePlacementOf(tctx)
		if obs.fact.Group != group || placement.Group != group {
			return row, false
		}
		var epoch int64
		if purge, found := latest[obs.fact.Tenant]; found {
			if purge.CompletedAt == nil || !obs.fact.ObservedAt.After(*purge.CompletedAt) {
				return row, false
			}
			epoch = purge.Epoch.UnixMicro()
		}
		if obs.evidence != nil {
			tctx = obs.evidence
		}
		route, err := api.floorRouteAt(tctx, dispatchTenantEpoch{tenant: obs.fact.Tenant, epoch: epoch, placement: placement}, now)
		if err != nil || obs.evidence != nil && route.Floors == nil || !acceptsFloor(route, obs.fact) {
			return row, false
		}
		row = observedFloor(obs.fact, epoch, true)
		row.PlacementEpoch = route.Pin
		return row, true
	}
	// One clock round trip per row would consume the page's reserved write budget.
	now, err := api.floorRouteTime(tx)
	if err != nil {
		return err
	}
	var writes []floorWrite
	for _, obs := range observed {
		if row, ok := certify(obs, now); ok {
			writes = append(writes, floorWrite{obs: obs, row: row})
		}
	}
	held, writes, err := api.lockStoredFloors(tx, writes)
	if err != nil {
		return err
	}
	// The upsert of a first insert can still wait for another writer's. Read the clock again
	// after the last wait: evidence that lapsed meanwhile takes its rows back, and the others
	// are stored again. Every round drops a tenant, and ctx ends them.
	for len(held)+len(writes) != 0 {
		lapsed := make(map[string]bool)
		err := tx.Transaction(func(tx *gorm.DB) error {
			stored, err := upsertFloors(ctx, tx, held)
			if err != nil {
				return err
			}
			// Rows that can wait come last, so that they cost the others nothing.
			waited, err := upsertFloors(ctx, tx, writes)
			if err != nil {
				return err
			}
			now, err := api.floorRouteTime(tx)
			if err != nil {
				return err
			}
			for _, write := range append(stored, waited...) {
				if row, ok := certify(write.obs, now); !ok || row.PlacementEpoch != write.row.PlacementEpoch {
					lapsed[write.row.TenantId] = true
				}
			}
			if len(lapsed) != 0 {
				return errFloorEvidenceLapsed
			}
			return nil
		})
		if !errors.Is(err, errFloorEvidenceLapsed) {
			return err
		}
		drop := func(write floorWrite) bool { return lapsed[write.row.TenantId] }
		held, writes = slices.DeleteFunc(held, drop), slices.DeleteFunc(writes, drop)
	}
	return nil
}

// lockStoredFloors locks, without waiting, the stored floors that the writes replace. It
// splits off the writes whose floor it holds: those can wait for nobody. A write whose floor
// another writer holds is dropped. The rest are first inserts, and those can still meet one
// that is uncommitted.
func (api *Api) lockStoredFloors(tx *gorm.DB, writes []floorWrite) (held, first []floorWrite, err error) {
	if len(writes) == 0 || tx.Dialector.Name() != "postgres" {
		return nil, writes, nil
	}
	wait := cmp.Or(api.floorLockWait, dispatchFloorLockWait)
	if err := tx.Exec("SELECT set_config('lock_timeout', ?, true)", fmt.Sprintf("%dms", wait.Milliseconds())).Error; err != nil {
		return nil, nil, err
	}
	keys := make([][]any, len(writes))
	for i, write := range writes {
		keys[i] = []any{write.row.TenantId, write.row.PlacementEpoch, write.row.Incarnation}
	}
	var stored []struct {
		TenantId string
		Held     bool
	}
	if err := tx.Raw(`WITH held AS (
		SELECT tenant_id, placement_epoch, incarnation FROM command_control_floors
		WHERE (tenant_id, placement_epoch, incarnation) IN ? FOR NO KEY UPDATE SKIP LOCKED)
		SELECT tenant_id, (tenant_id, placement_epoch, incarnation) IN (SELECT * FROM held) AS held
		FROM command_control_floors WHERE (tenant_id, placement_epoch, incarnation) IN ?`, keys, keys).Scan(&stored).Error; err != nil {
		return nil, nil, err
	}
	state := make(map[string]bool, len(stored))
	for _, row := range stored {
		state[row.TenantId] = row.Held
	}
	for _, write := range writes {
		if free, found := state[write.row.TenantId]; !found {
			first = append(first, write)
		} else if free {
			held = append(held, write)
		}
	}
	return held, first, nil
}

// upsertFloors stores the writes in one statement, or one by one if that fails, and returns
// those that no error or lack of time kept out. The conflict clause keeps a stored floor that
// is ahead of the observation.
func upsertFloors(ctx context.Context, tx *gorm.DB, writes []floorWrite) ([]floorWrite, error) {
	if len(writes) == 0 {
		return nil, nil
	}
	// A savepoint, so that a refusal costs no more than its own rows.
	store := func(writes []floorWrite) error {
		rows := make([]commandControlFloor, len(writes))
		for i, write := range writes {
			rows[i] = write.row
		}
		return tx.Transaction(func(tx *gorm.DB) error { return tx.Clauses(floorConflict(true)).Create(&rows).Error })
	}
	if store(writes) == nil {
		return writes, nil
	}
	var stored []floorWrite
	deadline, bounded := ctx.Deadline()
	// In random order: a row that waits every time must not always come before the same others.
	for _, i := range rand.Perm(len(writes)) {
		// Stop while there is time for one more wait and the commit. What is stored so far
		// must not be lost with the page.
		if bounded && time.Until(deadline) < 2*dispatchFloorLockWait {
			break
		}
		if err := store(writes[i : i+1]); err == nil {
			stored = append(stored, writes[i])
		} else if ctx.Err() != nil {
			return nil, err
		}
	}
	return stored, nil
}

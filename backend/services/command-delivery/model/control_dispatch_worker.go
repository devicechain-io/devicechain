// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/prometheus/client_golang/prometheus"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DispatchFloorMetrics are the corrective claim floor sync gauges. They register on the
// Microservice's registry, so they are built once, in the initializer, and reused by every
// start of the dispatch evidence workers.
type DispatchFloorMetrics struct {
	age     *prometheus.GaugeVec
	pending prometheus.Gauge
}

// NewDispatchFloorMetrics registers the floor sync gauges and records the sync interval.
func NewDispatchFloorMetrics(ms *core.Microservice) *DispatchFloorMetrics {
	ms.NewGauge("control_floor_sync_interval_seconds", "Interval between corrective claim floor sync ticks.").Set(dispatchFloorInterval.Seconds())
	return &DispatchFloorMetrics{
		age:     ms.NewGaugeVec("control_floor_sync_age_seconds", "Time since a populated shard completed corrective claim floor sync.", []string{"shard"}),
		pending: ms.NewGauge("control_floor_pending", "Populated shards awaiting their first complete corrective claim floor sync."),
	}
}

// StartDispatchEvidence gives each shard independent corrective and re-verdict
// workers. A stalled command observation cannot delay floor reconciliation.
func (api *Api) StartDispatchEvidence(ctx context.Context, metrics *DispatchFloorMetrics) func() {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	for group := range api.RDB.EvidenceStores() {
		gauge := metrics.age.WithLabelValues(strconv.Itoa(group))
		workers.Go(func() { api.runControlFloorSync(ctx, group, gauge, metrics.pending) })
		workers.Go(func() {
			var scan dispatchScan
			runDispatchTicks(ctx, func() { api.syncDispatchEvidence(ctx, group, &scan) })
		})
	}
	return func() {
		cancel()
		workers.Wait()
	}
}

func runDispatchTicks(ctx context.Context, tick func()) {
	ticker := time.NewTicker(dispatchFloorInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		tick()
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

func (api *Api) runControlFloorSync(ctx context.Context, group int, age, pending prometheus.Gauge) {
	var scan controlFloorScan
	var last time.Time
	var waiting bool
	cycleOK := true
	runDispatchTicks(ctx, func() {
		populated, complete, ok := api.syncControlFloors(ctx, group, &scan)
		cycleOK = cycleOK && ok
		if populated && last.IsZero() && !waiting {
			pending.Inc()
			waiting = true
		}
		if complete {
			if cycleOK && populated {
				last = time.Now()
				if waiting {
					pending.Dec()
					waiting = false
				}
			}
			cycleOK = true
		}
		if !last.IsZero() {
			age.Set(time.Since(last).Seconds())
		}
	})
}

// controlFloorScan is one shard's progress: the last tenant of the general scan, and the last
// one that had its turn in the pass over the ENFORCE tenants.
type controlFloorScan struct {
	after, enforcing string
}

// Each shard retains at most one unfinished ID page. Its ENFORCE cursor
// is independent of both that page and the enforcing floor worker.
type dispatchScan struct {
	finishAfter string
	after       uint
	upper       uint // Fixed for the sweep, even while new commands arrive.
	through     uint // Upper bound of this page, reduced on discovery errors.
	retrying    bool
	page        []controljournal.DispatchCommandLocator
	next        int
	enforcing   string
	cut         bool // The first turn of the page was cut short once already.
	questions   failedTurns
	verdicts    controljournal.DispatchVerdictCursor
}

// dispatchTenants preserves discovery order for both tenants and commands.
func dispatchTenants(page []controljournal.DispatchCommandLocator) ([]string, map[string][]uint) {
	var order []string
	ids := make(map[string][]uint)
	for _, d := range page {
		if ids[d.TenantId] == nil {
			order = append(order, d.TenantId)
		}
		ids[d.TenantId] = append(ids[d.TenantId], d.ID)
	}
	return order, ids
}

// syncControlFloors advances a tenant cursor independently of the command
// cursor. Previously seen floors remain in the pass after all commands settle.
func (api *Api) syncControlFloors(ctx context.Context, group int, scan *controlFloorScan) (populated, complete, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, dispatchFloorInterval)
	defer cancel()
	// An enforcing build refreshes its ENFORCE tenants first. The general
	// scan below still covers every other tenant with what is left of the
	// tick: readiness needs a current floor before a tenant can activate.
	priorityOK := true
	if api.checksControl() {
		priorityOK = api.syncEnforcingFloors(ctx, group, scan) == nil
	}
	page, err := api.ControlJournal.ControlFloorTenants(ctx, group, scan.after, dispatchFloorPage)
	if err != nil {
		return false, false, false
	}
	var total int
	tenants := make([]string, 0, len(page))
	for _, row := range page {
		tenants = append(tenants, row.TenantId)
		total = row.Total
	}
	directoryOK := true
	if api.ControlFloorTenants != nil {
		active, err := api.ControlFloorTenants(ctx)
		directoryOK = err == nil
		for _, tenant := range active {
			if tenant > scan.after && api.RDB.EvidencePlacementOf(core.WithTenant(ctx, tenant)).Group == group {
				tenants = append(tenants, tenant)
				total++ // A tenant in both sources only makes the estimate more conservative.
			}
		}
		slices.Sort(tenants)
		tenants = slices.Compact(tenants)
		tenants = tenants[:min(len(tenants), dispatchFloorPage)]
	}
	if scan.after == "" && directoryOK {
		// A full final page needs one more tick to detect the end of the scan.
		// Allow an additional tick for jitter and work within a page.
		api.dispatchFloor.setScanFreshness(group, time.Duration(total/dispatchFloorPage+2)*dispatchFloorInterval)
	}
	populated, ok = len(tenants) != 0 || scan.after != "", directoryOK && priorityOK
	var enforcing []controljournal.Policy
	if api.checksControl() && len(tenants) != 0 {
		if err := api.ControlJournal.WithFloorRefresh(ctx, group, func(tx *gorm.DB) error {
			query := tx.Select("tenant_id").Where("effective = ?", control.ModeEnforce)
			return rdb.FindByKeys(query, &enforcing, "tenant_id", tenants)
		}); err != nil {
			return populated, false, false
		}
	}
	for _, tenant := range tenants {
		if ctx.Err() != nil {
			return populated, false, ok
		}
		scan.after = tenant
		tctx := core.WithTenant(ctx, tenant)
		if slices.ContainsFunc(enforcing, func(policy controljournal.Policy) bool { return policy.TenantId == tenant }) ||
			api.RDB.EvidencePlacementOf(tctx).Group != group {
			continue
		}
		fact, err := api.readControlFloor(tctx)
		if err == nil {
			err = api.ingestControlFloor(tctx, fact, true)
		}
		ok = ok && err == nil
	}
	complete = len(tenants) < dispatchFloorPage
	if complete {
		scan.after = ""
	}
	return populated, complete, ok
}

// syncDispatchEvidence aims to revisit every active command once per tick.
// A sweep ends at the high key sampled at its start, even under sustained ingress.
//
// 🔴 THE REVISIT MUST BE SHORTER THAN THE VERDICT'S LIFE. A dispatch reads only this replica's
// cached verdict and never asks device-management, so a verdict that lapses before the worker
// comes back answers VERDICT_EXPIRED for a hold that is plainly still in force. The scan therefore
// starts over on the tick after reaching the high key, and pages on within the tick while
// half of it is left. If the shard falls behind, dispatches defer (fail closed).
//
// An enforcing build first spends the half-tick budget on ENFORCE tenants, fairly across
// tenants and by expiry within small turns, so a SHADOW backlog cannot starve them. The ID scan then
// continues with what is left: SHADOW verdicts still gate readiness before activation.
func (api *Api) syncDispatchEvidence(ctx context.Context, group int, scan *dispatchScan) {
	ctx, cancel := context.WithTimeout(ctx, dispatchFloorInterval)
	defer cancel()
	started := api.dispatchClock()
	active := []string{CommandQueued.String(), CommandHeld.String(), CommandParked.String(), CommandSent.String()}
	if api.checksControl() {
		api.syncEnforcingVerdicts(ctx, group, scan, active)
		// Even a full priority pass leaves the other half for SHADOW and
		// legacy receipts. The outer deadline still bounds the whole tick.
		started = api.dispatchClock()
	}
	api.syncShadowVerdicts(ctx, group, scan, active, started)
	// Expiry gets only unused time. A full-cost discovery must still have
	// exactly the same deadline as a tick with no cleanup backlog.
	if ctx.Err() == nil {
		cleanup, stop := context.WithTimeout(ctx, cmp.Or(api.dispatchCleanup, dispatchFloorWriteTime))
		defer stop()
		api.expireDispatchVerdicts(cleanup, group, started)
	}
	api.finishTurn(ctx, group, &scan.finishAfter)
}

// Only spend the remainder of this shard's tick. A busy sender defers
// its batch until a later turn, with a fresh read and drain.
func (api *Api) finishTurn(ctx context.Context, group int, after *string) {
	if control.Enforced && ctx.Err() == nil {
		if db := api.RDB.EvidenceStores()[group]; db != nil {
			_ = api.finishShard(ctx, group, db, after)
		}
	}
}

func (api *Api) syncShadowVerdicts(ctx context.Context, group int, scan *dispatchScan, active []string, started time.Time) {
	if scan.upper == 0 {
		upper, err := api.ControlJournal.DispatchCommandUpperID(ctx, group)
		if err != nil {
			return
		}
		scan.upper, scan.through = upper, upper
	}
	first := true
	for ctx.Err() == nil {
		if scan.page == nil && scan.after < scan.through {
			page, err := api.ControlJournal.DispatchCommandLocators(ctx, group, scan.after, scan.through, dispatchFloorPage, active)
			if err != nil {
				// Retry once with a fresh tick before bisecting the range.
				// A failed page may only have had a fraction of a tick left.
				if !scan.retrying {
					scan.retrying = true
					return
				}
				// Skip an isolated bad ID for this sweep only. No receipt
				// or verdict is inferred. Every sweep starts again at zero.
				if scan.through-scan.after > 1 {
					scan.through = scan.after + (scan.through-scan.after)/2
				} else {
					scan.after = scan.through
					scan.through = scan.upper
					scan.retrying = false
				}
				return
			}
			scan.retrying = false
			scan.page = page
		}
		// IDs can interleave. Keep the unvisited turns on this page until
		// every tenant has had a chance, then advance the ID cursor once.
		order, ids := dispatchTenants(scan.page)
		at := api.dispatchClock()
		for scan.next < len(order) {
			if ctx.Err() != nil {
				return
			}
			tenant := order[scan.next]
			api.dispatchScanRotation.Begin(group, tenant)
			api.syncDispatchTenant(core.WithTenant(ctx, tenant), group, ids[tenant], at, nil)
			// A turn the end of the tick cut short is not done. The first of a tick
			// is guaranteed progress, so it gets one retry on a fresh tick before
			// the scan moves on; a second cut moves on, so that a tenant that is
			// always slow cannot hold up the others.
			if ctx.Err() != nil && (!first || !scan.cut) {
				if first && !scan.cut {
					api.dispatchScanRotation.Undo(group, tenant) // The retry starts with the same question.
				}
				scan.cut = scan.cut || first
				return
			}
			first = false
			scan.cut = false
			scan.next++
		}
		page := scan.page
		scan.page, scan.next = nil, 0
		if len(page) == dispatchFloorPage {
			scan.after = page[len(page)-1].ID
		} else {
			scan.after = scan.through
		}
		scan.through = scan.upper
		if scan.after == scan.upper {
			scan.after, scan.through, scan.upper = 0, 0, 0
			api.dispatchScanRotation.EndCycle(group)
			return
		}
		if api.dispatchClock().Sub(started) >= dispatchFloorInterval/2 {
			return
		}
	}
}

// The first round follows SQL tenant order. With N continuously due tenants
// each gets a turn in at most N productive passes, even when N exceeds the
// locator limit. Extra pages use leftover time without moving the cursor.
func (api *Api) syncEnforcingVerdicts(ctx context.Context, group int, scan *dispatchScan, active []string) {
	budget := cmp.Or(api.dispatchBudget, dispatchPriorityBudget)
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	scan.verdicts.Turn = dispatchFloorPage
	due, err := api.ControlJournal.EnforcingDispatchLocators(ctx, group, scan.enforcing, dispatchFloorCapacity, active, verdictKeep(api.dispatchClock()), &scan.verdicts)
	if err != nil {
		return
	}
	if len(due) == 0 {
		scan.enforcing = scan.verdicts.EmptyThrough
	}
	scan.questions.next()
	order, pending := dispatchTenants(due)
	pass := tenantPass{after: &scan.enforcing}
	firstRound := len(order)
	var paused map[string]bool
	for i := 0; i < len(order) && ctx.Err() == nil; i++ {
		tenant := order[i]
		ids := pending[tenant]
		n := min(len(ids), dispatchFloorPage)
		pending[tenant] = ids[n:]
		ids = ids[:n]
		turn, stop := context.WithTimeout(core.WithTenant(ctx, tenant), budget/4)
		var asked map[string]bool
		var stored []uint
		_ = api.withVerdictClaims(turn, group, ids, func(claimed []uint) {
			asked, stored = api.syncDispatchTenant(turn, group, claimed, api.dispatchClock(), &scan.questions)
		})
		spent := turn.Err() != nil
		stop()
		interrupted := ctx.Err() != nil
		// A cut turn yields only its first position. Later pages can
		// still use spare time but must not skip the unfinished suffix.
		if !paused[tenant] && (!interrupted || i == 0) {
			last := ids[len(ids)-1]
			if spent {
				last = ids[0]
			}
			scan.verdicts.Advance(tenant, last)
		}
		if i < firstRound {
			over := 1
			if interrupted {
				over = 0
			}
			pass.advance(order[i:i+1], over)
		}
		if interrupted {
			return
		}
		failed := spent && len(stored) == 0
		for question, ok := range asked {
			scan.questions.record(question, !ok)
			failed = failed || !ok
		}
		if spent || failed {
			if paused == nil {
				paused = make(map[string]bool)
			}
			paused[tenant] = true
		}
		// A slow store made progress. Give its remaining IDs another
		// turn behind the pages already waiting.
		if spent && !failed {
			for _, id := range ids {
				if !slices.Contains(stored, id) {
					pending[tenant] = append(pending[tenant], id)
				}
			}
		}
		if len(pending[tenant]) != 0 {
			order = append(order, tenant)
		}
	}
}

// Borrow one routed connection for the work claims only. The evidence and
// floor stores each have a single connection and must remain available during
// the read. Transaction locks disappear on cancellation or replica loss.
// The claims have to last as long as the read they keep a peer from repeating. Each shard
// has one worker, so this holds one pooled connection for a turn (an eighth of a tick).
// A claim only saves work. A replica that lost its own may still write, and
// saveDispatchVerdict alone decides what may be stored.
func (api *Api) withVerdictClaims(ctx context.Context, group int, ids []uint, run func([]uint)) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || api.RDB.EvidencePlacementOf(ctx).Group != group {
		return controljournal.ErrStoreUnavailable
	}
	db := api.RDB.DB(ctx)
	if db.Dialector.Name() == "sqlite" {
		run(ids)
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		keys := make([]string, len(ids))
		for i, id := range ids {
			keys[i] = strconv.FormatUint(uint64(id), 10)
		}
		claimed, err := claimDispatchKeys(tx, "dispatch-verdict/", keys)
		if err != nil {
			return err
		}
		owned := slices.DeleteFunc(slices.Clone(ids), func(id uint) bool {
			return !slices.Contains(claimed, strconv.FormatUint(uint64(id), 10))
		})
		if len(owned) != 0 {
			run(owned)
		}
		return nil
	})
}

// syncDispatchTenant refreshes one page of a tenant's commands. The general scan rotates the
// tenant's questions (see scanRotation). The priority pass gives its memory of failed
// questions instead, and gets back each question it asked, whether that went well, and the
// commands whose verdict was stored.
func (api *Api) syncDispatchTenant(ctx context.Context, group int, ids []uint, at time.Time, failed *failedTurns) (asked map[string]bool, stored []uint) {
	general := failed == nil
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) {
		return nil, nil
	}
	placement := api.RDB.EvidencePlacementOf(ctx)
	if placement.Group != group {
		return nil, nil
	}
	db := api.ControlJournal.EvidenceDB(ctx, placement)
	if db == nil {
		return nil, nil
	}
	// Sample the tenant's incarnation before reading its commands. The write fence rechecks it.
	incarnation, err := controljournal.EvidenceIncarnation(db, tenant, at)
	if err != nil {
		return nil, nil
	}
	capture := dispatchScanCapture{at: at, placement: placement, incarnation: incarnation, general: general}
	var commands []Command
	if err := db.Select("id", "created_at", "tenant_id", "token", "device_token", "name", "status", "dispatch_nonce",
		"origin_class", "control_kind", "control_writer", "batch_id").
		Where("tenant_id = ? AND id IN ?", tenant, ids).Find(&commands).Error; err != nil {
		return nil, nil
	}
	type question struct {
		point  string
		effect ControlEffect
	}
	groups := make(map[question][]Command)
	byID := make(map[uint]Command, len(commands))
	for _, cmd := range commands {
		byID[cmd.ID] = cmd
	}
	var order []question
	for _, id := range ids {
		cmd, found := byID[id]
		if !found {
			continue
		}
		q := question{cmd.Name, dispatchControlEffect(cmd)}
		if _, exists := groups[q]; !exists {
			order = append(order, q)
		}
		groups[q] = append(groups[q], cmd)
	}
	if n := len(order); general && n > 0 {
		// Compare question names in canonical order regardless of command IDs.
		names := make(map[question]string, n)
		for _, q := range order {
			names[q] = questionName(q.point, q.effect)
		}
		slices.SortFunc(order, func(a, b question) int { return strings.Compare(names[a], names[b]) })
		sorted := make([]string, n)
		for i, q := range order {
			sorted[i] = names[q]
		}
		k := api.dispatchScanRotation.Next(group, tenant, sorted)
		order = append(order[k:], order[:k]...)
	}
	if general {
		for _, q := range order {
			api.syncDispatchGroup(ctx, tenant, q.point, q.effect, groups[q], capture)
		}
		return nil, nil
	}
	name := func(q question) string { return tenant + "\x1f" + questionName(q.point, q.effect) }
	names := make([]string, len(order))
	for i, q := range order {
		names[i] = name(q)
	}
	rank := failed.rank(names)
	slices.SortStableFunc(order, func(a, b question) int { return rank(name(a), name(b)) })
	asked = make(map[string]bool)
	for _, q := range order {
		// A question that failed on an earlier page of this pass would fail again here, and
		// keep the turn from the tenant's other questions.
		if ctx.Err() != nil || failed.failedNow(name(q)) {
			continue
		}
		ok, saved := api.syncDispatchGroup(ctx, tenant, q.point, q.effect, groups[q], capture)
		asked[name(q)] = ok && (ctx.Err() == nil || len(saved) != 0)
		stored = append(stored, saved...)
	}
	return asked, stored
}

type dispatchScanCapture struct {
	at          time.Time
	placement   rdb.EvidencePlacement
	incarnation rdb.TenantIncarnation
	general     bool
}

func (api *Api) expireDispatchVerdicts(ctx context.Context, group int, now time.Time) {
	cutoff := now.Add(-time.Minute)
	// A writer can take a lock between discovery and deletion. Exclude
	// unproductive tenants only for this tick, at most one per locator.
	var skip []string
	for remaining := dispatchFloorCapacity; remaining > 0 && ctx.Err() == nil; remaining -= dispatchFloorPage {
		tenants, err := api.ControlJournal.StaleDispatchVerdictTenants(ctx, group, cutoff, dispatchFloorPage, skip)
		if err != nil {
			return
		}
		counts := make(map[string]int)
		for _, tenant := range tenants {
			counts[tenant]++
		}
		for tenant, limit := range counts {
			if ctx.Err() != nil {
				return
			}
			db := api.ControlJournal.EvidenceShardDB(core.WithTenant(ctx, tenant), group)
			if db == nil {
				skip = append(skip, tenant)
				continue
			}
			// Skip what another writer holds. A gate reopening deletes the same
			// rows in no particular order, and waiting here could deadlock it.
			stale := db.Session(&gorm.Session{NewDB: true}).Model(&commandControlVerdict{}).
				Select("placement_epoch", "incarnation", "command_id").
				Where("tenant_id = ? AND refresh_after < ?", tenant, cutoff).
				Order("refresh_after").Limit(limit).
				Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
			result := db.Where("tenant_id = ? AND refresh_after < ?", tenant, cutoff).
				Where("(placement_epoch, incarnation, command_id) IN (?)", stale).
				Delete(&commandControlVerdict{})
			if result.Error != nil || result.RowsAffected == 0 {
				skip = append(skip, tenant)
			}
		}
		if len(tenants) < dispatchFloorPage {
			return
		}
	}
}

// verdictKeep is the expiry beyond which a verdict needs no refresh at this visit.
func verdictKeep(at time.Time) time.Time { return at.UTC().Add(dispatchVerdictRefreshLead) }

// syncDispatchGroup reports false when device-management did not answer. A command that it
// left alone, because a peer or a later tick will do it, is no failure. It also returns the
// commands whose verdict it stored.
func (api *Api) syncDispatchGroup(ctx context.Context, tenant, point string, effect ControlEffect, commands []Command, capture dispatchScanCapture) (ok bool, stored []uint) {
	ctx = core.WithTenant(ctx, tenant)
	placement, incarnation, captured := capture.placement, capture.incarnation, capture.at
	db := api.ControlJournal.EvidenceDB(ctx, placement)
	if db == nil {
		return true, nil
	}
	key := dispatchEpoch(tenant, placement, incarnation)
	route, err := api.floorRoute(ctx, db, key)
	if err != nil {
		return true, nil
	}
	key.pin = route.Pin
	var pending []Command
	var ids []uint
	for _, cmd := range commands {
		// Receipt repair stays in the ID scan, including terminal commands.
		if capture.general && !cmd.ControlKind.Valid {
			api.ControlJournal.Try(controljournal.Row{TenantId: tenant, Stage: controljournal.StageCommandEnqueue,
				EffectID: cmd.Token, Attempt: int64(cmd.ID), Point: cmd.Name, Device: cmd.DeviceToken, Baseline: controljournal.BaselineCommitted,
				Decision:   control.Decision{Result: control.OutcomeNoEvidence, Reason: control.ReasonNone},
				CapturedAt: captured, Placement: placement, Incarnation: incarnation})
		}
		if dispatchClaimableStatus(cmd.Status) || cmd.Status == CommandSent.String() {
			pending = append(pending, cmd)
			ids = append(ids, cmd.ID)
		}
	}
	if len(pending) == 0 || api.ControlEvidence == nil {
		return true, nil
	}
	var floor commandControlFloor
	if err := floorAt(db, key).Take(&floor).Error; err != nil || floor.SyncedAt == nil || route.Floors != nil && floor.SourceEpoch != route.Floors.Device {
		return true, nil
	}
	// Recheck the projection after discovery. Only the priority pass may
	// refresh ENFORCE verdicts, and it must never take over SHADOW work.
	active, err := api.commandActivation(db)
	if err != nil || active.Verified == capture.general {
		return true, nil
	}
	api.dispatchFloor.publishHead(key, floor)
	// Fill this replica from a peer's idempotent CAS before spending a DM call.
	var kept []commandControlVerdict
	// A stored verdict is kept only if it outlives the next visit and that visit's own refresh;
	// one that would lapse first is read again now, while it still answers dispatches.
	if err := floorAt(db, key).Where("command_id IN ? AND refresh_after > ?", ids, verdictKeep(captured)).Find(&kept).Error; err != nil {
		return true, nil
	}
	byID := make(map[uint]commandControlVerdict, len(kept))
	for _, v := range kept {
		byID[v.CommandId] = v
	}
	var devices []string
	due := pending[:0]
	for _, cmd := range pending {
		v, found := byID[cmd.ID]
		if found && v.matchesActivation(active) && v.matchesFloor(floor) && v.matchesEffect(&cmd) && v.Status == cmd.Status && v.DispatchNonce == cmd.DispatchNonce {
			api.dispatchFloor.publishVerdict(dispatchFloorKey{key, cmd.ID}, v)
			continue
		}
		due = append(due, cmd)
		devices = append(devices, cmd.DeviceToken)
	}
	if len(due) == 0 {
		return true, nil
	}
	answer, readErr := api.readControlEvidenceChunk(ctx, dedupeBatchTokens(devices), point, effect, true)
	current, err := controljournal.EvidenceIncarnation(db, tenant, captured)
	if err != nil || current != incarnation || api.RDB.EvidencePlacementOf(ctx) != placement {
		return true, nil
	}
	for _, cmd := range due {
		decision := answer.Decisions[cmd.DeviceToken]
		readAt := api.dispatchClock()
		switch {
		case errors.Is(readErr, errEvidenceReaderPanic):
			decision = control.UnknownDecision(control.ReasonReaderPanic)
		case readErr != nil:
			decision = controljournal.ClaimReadFailure(readErr)
		case decision.Result == control.OutcomeUnknown && decision.Generation == nil:
		case decision.Generation == nil || *decision.Generation != floor.Generation || decision.ObservedAt == nil:
			continue
		case decision.FloorCoverageEpoch != nil && *decision.FloorCoverageEpoch != floor.CoverageEpoch:
			continue
		default:
			readAt = *decision.ObservedAt
		}
		refreshAfter := readAt.Add(dispatchVerdictFreshness)
		if decision.ValidUntil != nil && decision.ValidUntil.Before(refreshAfter) {
			refreshAfter = *decision.ValidUntil
		}
		v := commandControlVerdict{TenantId: tenant, PlacementEpoch: key.pin, Incarnation: key.epoch,
			CommandId: cmd.ID, Token: cmd.Token, CreatedAt: cmd.CreatedAt, Status: cmd.Status, DispatchNonce: cmd.DispatchNonce,
			Device: cmd.DeviceToken, Point: cmd.Name, Class: effect.Class, Kind: effect.Kind, Writer: effect.Writer,
			Generation: floor.Generation, CoverageEpoch: floor.CoverageEpoch, SourceEpoch: floor.SourceEpoch,
			ReadAt: readAt, RefreshAfter: refreshAfter, Decision: decision}
		if active.Verified {
			v.ActivationEpoch, v.PolicyRevision = &active.Epoch, &active.Revision
		}
		if api.saveDispatchVerdict(ctx, key, cmd, floor, v) {
			stored = append(stored, cmd.ID)
			api.dispatchFloor.publishVerdict(dispatchFloorKey{key, cmd.ID}, v)
		}
	}
	return readErr == nil, stored
}

func (api *Api) saveDispatchVerdict(ctx context.Context, key dispatchTenantEpoch, cmd Command,
	floor commandControlFloor, verdict commandControlVerdict) bool {
	encoded, err := json.Marshal(verdict.Decision)
	if err != nil {
		return false
	}
	saved := false
	// The run reads the activation, so an enforcing build pins READ COMMITTED.
	// A dormant one reads none and keeps the database default, as before.
	capture := api.ControlJournal.WithCapture
	if api.checksControl() {
		capture = api.ControlJournal.WithActivationCapture
	}
	err = capture(ctx, key.tenant, key.placement, func(tx *gorm.DB, survives func(time.Time, rdb.TenantIncarnation) bool) error {
		if !survives(verdict.ReadAt, rdb.TenantIncarnation{Epoch: timeFromDispatchEpoch(key.epoch), Known: key.known}) {
			return nil
		}
		active, err := api.commandActivation(tx)
		if err != nil || !verdict.matchesActivation(active) {
			return err
		}
		// A read that failed learned nothing. Dated by this replica's own clock, it must not
		// replace what a peer has just read: a stored verdict stands until it lapses.
		// SHADOW keeps the rule that the previous release shares.
		replaces := "command_control_verdicts.read_at <= excluded.read_at"
		if active.Verified && verdict.Decision.Result == control.OutcomeUnknown && verdict.Decision.Generation == nil {
			replaces += " AND command_control_verdicts.refresh_after <= excluded.read_at"
		}
		// The command and floor predicates are read in the INSERT snapshot.
		// The worker never locks the command or advances its business state.
		res := tx.Exec(`INSERT INTO command_control_verdicts
			(tenant_id, placement_epoch, incarnation, command_id, token, created_at, status, dispatch_nonce,
			 device, point, class, kind, writer, generation, coverage_epoch, source_epoch, read_at, refresh_after, decision, activation_epoch, policy_revision)
			SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
			WHERE EXISTS (SELECT 1 FROM commands WHERE tenant_id = ? AND id = ? AND deleted_at IS NULL
				AND token = ? AND created_at = ? AND status = ? AND dispatch_nonce IS NOT DISTINCT FROM ?
				AND device_token = ? AND name = ? AND origin_class IS NOT DISTINCT FROM ?
				AND control_kind IS NOT DISTINCT FROM ? AND control_writer IS NOT DISTINCT FROM ?
				AND batch_id IS NOT DISTINCT FROM ?)
			AND EXISTS (SELECT 1 FROM command_control_floors WHERE tenant_id = ? AND placement_epoch = ?
				AND incarnation = ? AND presence = ? AND generation = ? AND coverage_epoch = ? AND source_epoch = ?)
			ON CONFLICT (tenant_id, placement_epoch, incarnation, command_id) DO UPDATE
			SET token = excluded.token, created_at = excluded.created_at, status = excluded.status,
				dispatch_nonce = excluded.dispatch_nonce, device = excluded.device, point = excluded.point,
				class = excluded.class, kind = excluded.kind, writer = excluded.writer, generation = excluded.generation,
				coverage_epoch = excluded.coverage_epoch, source_epoch = excluded.source_epoch, read_at = excluded.read_at,
				refresh_after = excluded.refresh_after, decision = excluded.decision,
			activation_epoch = excluded.activation_epoch, policy_revision = excluded.policy_revision
			WHERE `+replaces,
			verdict.TenantId, verdict.PlacementEpoch, verdict.Incarnation, verdict.CommandId, verdict.Token, verdict.CreatedAt,
			verdict.Status, verdict.DispatchNonce, verdict.Device, verdict.Point, verdict.Class, verdict.Kind, verdict.Writer,
			verdict.Generation, verdict.CoverageEpoch, verdict.SourceEpoch, verdict.ReadAt, verdict.RefreshAfter, string(encoded),
			verdict.ActivationEpoch, verdict.PolicyRevision,
			key.tenant, cmd.ID, cmd.Token, cmd.CreatedAt, cmd.Status, cmd.DispatchNonce, cmd.DeviceToken, cmd.Name,
			cmd.OriginClass, cmd.ControlKind, cmd.ControlWriter, cmd.BatchId,
			key.tenant, key.pin, key.epoch, floor.Presence, floor.Generation, floor.CoverageEpoch, floor.SourceEpoch)
		if control.Enforced && active.Verified && res.Error == nil {
			route, err := api.floorRoute(ctx, tx, key)
			if err != nil || route.Floors == nil || route.Pin != key.pin || route.Floors.Device != floor.SourceEpoch {
				return errControlDeferred
			}
		}
		saved = res.RowsAffected == 1
		return res.Error
	})
	return err == nil && saved && api.RDB.EvidencePlacementOf(ctx) == key.placement
}

func (api *Api) dispatchClock() time.Time {
	if api.dispatchNow != nil {
		return api.dispatchNow()
	}
	return time.Now()
}

func timeFromDispatchEpoch(epoch int64) time.Time {
	if epoch == 0 {
		return time.Time{}
	}
	return time.UnixMicro(epoch)
}

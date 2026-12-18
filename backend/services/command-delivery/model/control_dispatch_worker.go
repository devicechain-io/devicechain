// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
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
			var cursor, legacy uint
			runDispatchTicks(ctx, func() {
				api.syncDispatchEvidence(ctx, group, &cursor)
				api.repairLegacyEnqueues(ctx, group, &legacy)
			})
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

type controlFloorScan struct {
	after  string
	failed []string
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
		call, cancel := context.WithTimeout(tctx, dispatchFloorReadTime)
		fact, err := api.readControlFloor(call)
		cancel()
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

const dispatchLegacyBudget = 100 * time.Millisecond

// PARKED commands are claimable on wake. They require on-demand evidence and
// do not contribute to the continuous verdict refresh or readiness set.
var dispatchRefreshStatuses = []string{CommandQueued.String(), CommandHeld.String(), CommandSent.String()}

// syncDispatchEvidence refreshes verdicts before their two-second lifetime
// elapses. The priority pass ranks tenant turns and nearest expiry. The general
// scan then uses the remaining budget for the tenants still in SHADOW.
func (api *Api) syncDispatchEvidence(ctx context.Context, group int, cursor *uint) {
	enforcing := api.checksControl()
	budget := dispatchPriorityBudget
	if enforcing {
		budget = dispatchFloorInterval - dispatchLegacyBudget
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	started := api.dispatchClock()
	if enforcing {
		api.syncEnforcingVerdicts(ctx, group)
	}
	// Rotate each tenant's pages independently so a question that exhausts the
	// tick cannot keep the same later questions waiting on every pass.
	for {
		candidates, err := api.ControlJournal.DispatchCommandLocators(ctx, group, *cursor, dispatchFloorPage, dispatchRefreshStatuses, enforcing)
		if err != nil {
			return
		}
		if len(candidates) != 0 {
			*cursor = candidates[len(candidates)-1].ID
			at := api.dispatchClock()
			byTenant := make(map[string][]uint)
			for _, candidate := range candidates {
				byTenant[candidate.TenantId] = append(byTenant[candidate.TenantId], candidate.ID)
			}
			for tenant, ids := range byTenant {
				api.refreshDispatchBatch(core.WithTenant(ctx, tenant), group, ids, at, true)
			}
		}
		if len(candidates) < dispatchFloorPage {
			*cursor = 0
			api.dispatchScanRotation.EndCycle(group)
			api.expireDispatchVerdicts(ctx, group, api.dispatchClock())
			return
		}
		if ctx.Err() != nil || api.dispatchClock().Sub(started) >= budget {
			return
		}
	}
}

func (api *Api) syncEnforcingVerdicts(ctx context.Context, group int) {
	ctx, cancel := context.WithTimeout(ctx, dispatchPriorityBudget)
	defer cancel()
	due, err := api.ControlJournal.EnforcingDispatchLocators(ctx, group, dispatchFloorCapacity, dispatchRefreshStatuses)
	if err != nil {
		return
	}
	for len(due) > 0 && ctx.Err() == nil {
		tenant := due[0].TenantId
		var ids []uint
		for len(due) > 0 && due[0].TenantId == tenant && len(ids) < dispatchFloorPage {
			ids = append(ids, due[0].ID)
			due = due[1:]
		}
		api.refreshDispatchBatch(core.WithTenant(ctx, tenant), group, ids, api.dispatchClock(), false)
	}
}

func (api *Api) refreshDispatchBatch(ctx context.Context, group int, ids []uint, at time.Time, rotate bool) {
	budget, cancel := context.WithTimeout(ctx, dispatchPriorityBudget/4)
	defer cancel()
	_ = api.ControlJournal.WithDispatchRefresh(budget, group, ids, func(claimed []uint) {
		api.syncDispatchTenant(budget, group, claimed, at, rotate)
	})
}

func (api *Api) repairLegacyEnqueues(ctx context.Context, group int, cursor *uint) {
	ctx, cancel := context.WithTimeout(ctx, dispatchLegacyBudget)
	defer cancel()
	page, err := api.ControlJournal.LegacyDispatchCommandLocators(ctx, group, *cursor, dispatchFloorPage)
	if err != nil {
		return
	}
	if len(page) < dispatchFloorPage {
		*cursor = 0
	} else {
		*cursor = page[len(page)-1].ID
	}
	at := api.dispatchClock()
	for _, candidate := range page {
		tctx := core.WithTenant(ctx, candidate.TenantId)
		commands, capture := api.dispatchScanCommands(tctx, group, []uint{candidate.ID}, at)
		for _, cmd := range commands {
			if !cmd.ControlKind.Valid {
				api.ControlJournal.Try(controljournal.Row{TenantId: candidate.TenantId, Stage: controljournal.StageCommandEnqueue,
					EffectID: cmd.Token, Attempt: int64(cmd.ID), Point: cmd.Name, Device: cmd.DeviceToken, Baseline: controljournal.BaselineCommitted,
					Decision:   control.Decision{Result: control.OutcomeNoEvidence, Reason: control.ReasonNone},
					CapturedAt: capture.at, Placement: capture.placement, Incarnation: capture.incarnation})
			}
		}
	}
}

// rotate asks the tenant's questions in a rotating order (see scanRotation); the ENFORCE lane
// passes false to keep its nearest-expiry order.
func (api *Api) syncDispatchTenant(ctx context.Context, group int, ids []uint, at time.Time, rotate bool) {
	tenant, _ := core.TenantFromContext(ctx)
	commands, capture := api.dispatchScanCommands(ctx, group, ids, at)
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
		if !found || !slices.Contains(dispatchRefreshStatuses, cmd.Status) {
			continue
		}
		q := question{cmd.Name, dispatchControlEffect(cmd)}
		if _, exists := groups[q]; !exists {
			order = append(order, q)
		}
		groups[q] = append(groups[q], cmd)
	}
	if n := len(order); rotate && n > 0 {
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
	for _, q := range order {
		if ctx.Err() != nil {
			return
		}
		api.syncDispatchGroup(ctx, tenant, q.point, q.effect, groups[q], capture)
	}
}

func (api *Api) dispatchScanCommands(ctx context.Context, group int, ids []uint, at time.Time) ([]Command, dispatchScanCapture) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) {
		return nil, dispatchScanCapture{}
	}
	placement := api.RDB.EvidencePlacementOf(ctx)
	if placement.Group != group {
		return nil, dispatchScanCapture{}
	}
	db := api.ControlJournal.EvidenceDB(ctx, placement)
	if db == nil {
		return nil, dispatchScanCapture{}
	}
	// Sample the tenant's incarnation before reading its commands. The write fence rechecks it.
	incarnation, err := controljournal.EvidenceIncarnation(db, tenant, at)
	if err != nil {
		return nil, dispatchScanCapture{}
	}
	capture := dispatchScanCapture{at: at, placement: placement, incarnation: incarnation}
	var commands []Command
	if err := db.Select("id", "created_at", "tenant_id", "token", "device_token", "name", "status", "dispatch_nonce",
		"origin_class", "control_kind", "control_writer", "batch_id").
		Where("tenant_id = ? AND id IN ?", tenant, ids).Find(&commands).Error; err != nil {
		return nil, dispatchScanCapture{}
	}
	return commands, capture
}

type dispatchScanCapture struct {
	at          time.Time
	placement   rdb.EvidencePlacement
	incarnation rdb.TenantIncarnation
}

func (api *Api) expireDispatchVerdicts(ctx context.Context, group int, now time.Time) {
	cutoff := now.Add(-time.Minute)
	tenants, err := api.ControlJournal.StaleDispatchVerdictTenants(ctx, group, cutoff, dispatchFloorPage)
	if err != nil {
		return
	}
	counts := make(map[string]int)
	for _, tenant := range tenants {
		counts[tenant]++
	}
	for tenant, limit := range counts {
		db := api.ControlJournal.EvidenceShardDB(core.WithTenant(ctx, tenant), group)
		if db == nil {
			continue
		}
		stale := db.Session(&gorm.Session{NewDB: true}).Model(&commandControlVerdict{}).
			Select("placement_epoch", "incarnation", "command_id").
			Where("tenant_id = ? AND refresh_after < ?", tenant, cutoff).
			Order("refresh_after").Limit(limit)
		_ = db.Where("tenant_id = ? AND refresh_after < ?", tenant, cutoff).
			Where("(placement_epoch, incarnation, command_id) IN (?)", stale).
			Delete(&commandControlVerdict{}).Error
	}
}

func (api *Api) syncDispatchGroup(ctx context.Context, tenant, point string, effect ControlEffect, commands []Command, capture dispatchScanCapture) {
	ctx = core.WithTenant(ctx, tenant)
	placement, incarnation, captured := capture.placement, capture.incarnation, capture.at
	db := api.ControlJournal.EvidenceDB(ctx, placement)
	if db == nil {
		return
	}
	key := dispatchEpoch(tenant, placement, incarnation)
	var pending []Command
	var ids []uint
	for _, cmd := range commands {
		if slices.Contains(dispatchRefreshStatuses, cmd.Status) {
			pending = append(pending, cmd)
			ids = append(ids, cmd.ID)
		}
	}
	if len(pending) == 0 || api.ControlEvidence == nil {
		return
	}
	var floor commandControlFloor
	if err := floorAt(db, key).Take(&floor).Error; err != nil || floor.SyncedAt == nil {
		return
	}
	active, err := api.commandActivation(db)
	if err != nil {
		return
	}
	api.dispatchFloor.publishHead(key, floor)
	// Fill this replica from a peer's idempotent CAS before spending a DM call.
	var stored []commandControlVerdict
	// A stored verdict is kept only if it outlives the next visit and that visit's own refresh;
	// one that would lapse first is read again now, while it still answers dispatches.
	keep := captured.Add(dispatchVerdictRefreshLead)
	if err := floorAt(db, key).Where("command_id IN ? AND refresh_after > ?", ids, keep).Find(&stored).Error; err != nil {
		return
	}
	byID := make(map[uint]commandControlVerdict, len(stored))
	for _, v := range stored {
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
		return
	}
	answer, readErr := api.readControlEvidenceChunk(ctx, dedupeBatchTokens(devices), point, effect, true)
	current, err := controljournal.EvidenceIncarnation(db, tenant, captured)
	if err != nil || current != incarnation || api.RDB.EvidencePlacementOf(ctx) != placement {
		return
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
		v := commandControlVerdict{TenantId: tenant, PlacementEpoch: placement.Generation, Incarnation: key.epoch,
			CommandId: cmd.ID, Token: cmd.Token, CreatedAt: cmd.CreatedAt, Status: cmd.Status, DispatchNonce: cmd.DispatchNonce,
			Device: cmd.DeviceToken, Point: cmd.Name, Class: effect.Class, Kind: effect.Kind, Writer: effect.Writer,
			Generation: floor.Generation, CoverageEpoch: floor.CoverageEpoch, SourceEpoch: floor.SourceEpoch,
			ReadAt: readAt, RefreshAfter: refreshAfter, Decision: decision}
		if active.Verified {
			v.ActivationEpoch, v.PolicyRevision = &active.Epoch, &active.Revision
		}
		if api.saveDispatchVerdict(ctx, key, cmd, floor, v) {
			api.dispatchFloor.publishVerdict(dispatchFloorKey{key, cmd.ID}, v)
		}
	}
}

func (api *Api) saveDispatchVerdict(ctx context.Context, key dispatchTenantEpoch, cmd Command,
	floor commandControlFloor, verdict commandControlVerdict) bool {
	encoded, err := json.Marshal(verdict.Decision)
	if err != nil {
		return false
	}
	saved := false
	err = api.ControlJournal.WithCapture(ctx, key.tenant, key.placement, func(tx *gorm.DB, survives func(time.Time, rdb.TenantIncarnation) bool) error {
		if !survives(verdict.ReadAt, rdb.TenantIncarnation{Epoch: timeFromDispatchEpoch(key.epoch), Known: key.known}) {
			return nil
		}
		active, err := api.commandActivation(tx)
		if err != nil || !verdict.matchesActivation(active) {
			return err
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
			WHERE command_control_verdicts.read_at <= excluded.read_at`,
			verdict.TenantId, verdict.PlacementEpoch, verdict.Incarnation, verdict.CommandId, verdict.Token, verdict.CreatedAt,
			verdict.Status, verdict.DispatchNonce, verdict.Device, verdict.Point, verdict.Class, verdict.Kind, verdict.Writer,
			verdict.Generation, verdict.CoverageEpoch, verdict.SourceEpoch, verdict.ReadAt, verdict.RefreshAfter, string(encoded),
			verdict.ActivationEpoch, verdict.PolicyRevision,
			key.tenant, cmd.ID, cmd.Token, cmd.CreatedAt, cmd.Status, cmd.DispatchNonce, cmd.DeviceToken, cmd.Name,
			cmd.OriginClass, cmd.ControlKind, cmd.ControlWriter, cmd.BatchId,
			key.tenant, key.placement.Generation, key.epoch, floor.Presence, floor.Generation, floor.CoverageEpoch, floor.SourceEpoch)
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

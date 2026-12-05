// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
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
			var cursor uint
			runDispatchTicks(ctx, func() { api.syncDispatchEvidence(ctx, group, &cursor) })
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
	var after string
	var last time.Time
	var waiting bool
	cycleOK := true
	runDispatchTicks(ctx, func() {
		populated, complete, ok := api.syncControlFloors(ctx, group, &after)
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

// syncControlFloors advances a tenant cursor independently of the command
// cursor. Previously seen floors remain in the pass after all commands settle.
func (api *Api) syncControlFloors(ctx context.Context, group int, after *string) (populated, complete, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, dispatchFloorInterval)
	defer cancel()
	db := api.ControlJournal.EvidenceShardDB(ctx, group)
	if db == nil {
		return false, false, false
	}
	var page []struct {
		TenantId string
		Total    int
	}
	err := db.Raw(`SELECT tenant_id, count(*) OVER () AS total FROM (
		SELECT DISTINCT tenant_id FROM commands WHERE deleted_at IS NULL AND tenant_id > ?
		UNION SELECT DISTINCT tenant_id FROM command_control_floors WHERE tenant_id > ?
	) AS tenants ORDER BY tenant_id LIMIT ?`, *after, *after, dispatchFloorPage).Scan(&page).Error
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
			if tenant > *after && api.RDB.EvidencePlacementOf(core.WithTenant(ctx, tenant)).Group == group {
				tenants = append(tenants, tenant)
				total++ // A tenant in both sources only makes the estimate more conservative.
			}
		}
		slices.Sort(tenants)
		tenants = slices.Compact(tenants)
		tenants = tenants[:min(len(tenants), dispatchFloorPage)]
	}
	if *after == "" && directoryOK {
		// A full final page needs one more tick to detect the end of the scan.
		// Allow an additional tick for jitter and work within a page.
		api.dispatchFloor.setScanFreshness(group, time.Duration(total/dispatchFloorPage+2)*dispatchFloorInterval)
	}
	populated, ok = len(tenants) != 0 || *after != "", directoryOK
	for _, tenant := range tenants {
		if ctx.Err() != nil {
			return populated, false, ok
		}
		*after = tenant
		tctx := core.WithTenant(ctx, tenant)
		if api.RDB.EvidencePlacementOf(tctx).Group != group {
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
		*after = ""
	}
	return populated, complete, ok
}

func (api *Api) syncDispatchEvidence(ctx context.Context, group int, cursor *uint) {
	ctx, cancel := context.WithTimeout(ctx, dispatchFloorInterval)
	defer cancel()
	db := api.ControlJournal.EvidenceShardDB(ctx, group)
	if db == nil {
		return
	}
	var candidates []Command
	active := []string{CommandQueued.String(), CommandHeld.String(), CommandParked.String(), CommandSent.String()}
	legacy := db.Session(&gorm.Session{NewDB: true}).Table("control_admission_journal AS j").Select("1").
		Where("j.tenant_id = commands.tenant_id AND j.effect_id = commands.token AND j.attempt = commands.id AND j.stage = ?",
			controljournal.StageCommandEnqueue)
	err := db.Select("id", "tenant_id").
		Where("id > ?", *cursor).
		Where("status IN ? OR (control_kind IS NULL AND NOT EXISTS (?))", active, legacy).
		Order("id").Limit(dispatchFloorPage).Find(&candidates).Error
	if err != nil {
		return
	}
	if len(candidates) == 0 {
		*cursor = 0
		api.expireDispatchVerdicts(db, time.Now())
		return
	}
	*cursor = candidates[len(candidates)-1].ID
	// Select only row locators first. Sample each tenant's exact incarnation
	// before reading its evidence, and let the append fence recheck it.
	at := time.Now()
	captures := make(map[string]dispatchScanCapture)
	var ids []uint
	for _, candidate := range candidates {
		capture, seen := captures[candidate.TenantId]
		if !seen {
			capture = api.captureDispatchScan(ctx, db, group, candidate.TenantId, at)
			captures[candidate.TenantId] = capture
		}
		if !capture.at.IsZero() {
			ids = append(ids, candidate.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	var commands []Command
	if err := db.Select("id", "created_at", "tenant_id", "token", "device_token", "name", "status", "dispatch_nonce",
		"origin_class", "control_kind", "control_writer", "batch_id").
		Where("id IN ?", ids).Find(&commands).Error; err != nil {
		return
	}
	type question struct {
		tenant, point string
		effect        ControlEffect
	}
	groups := make(map[question][]Command)
	for _, cmd := range commands {
		q := question{cmd.TenantId, cmd.Name, dispatchControlEffect(cmd)}
		groups[q] = append(groups[q], cmd)
	}
	for q, commands := range groups {
		capture := captures[q.tenant]
		if !capture.at.IsZero() {
			api.syncDispatchGroup(ctx, q.tenant, q.point, q.effect, commands, capture)
		}
	}
}

type dispatchScanCapture struct {
	at          time.Time
	placement   rdb.EvidencePlacement
	incarnation rdb.TenantIncarnation
}

func (api *Api) captureDispatchScan(ctx context.Context, db *gorm.DB, group int, tenant string, at time.Time) dispatchScanCapture {
	placement := api.RDB.EvidencePlacementOf(core.WithTenant(ctx, tenant))
	if placement.Group != group {
		return dispatchScanCapture{}
	}
	incarnation, err := controljournal.EvidenceIncarnation(db, tenant, at)
	if err != nil {
		return dispatchScanCapture{}
	}
	return dispatchScanCapture{at: at, placement: placement, incarnation: incarnation}
}

func (api *Api) expireDispatchVerdicts(db *gorm.DB, now time.Time) {
	stale := db.Session(&gorm.Session{NewDB: true}).Model(&commandControlVerdict{}).
		Select("tenant_id", "placement_epoch", "incarnation", "command_id").
		Where("refresh_after < ?", now.Add(-time.Minute)).Order("refresh_after").Limit(dispatchFloorPage)
	_ = db.Where("(tenant_id, placement_epoch, incarnation, command_id) IN (?)", stale).
		Delete(&commandControlVerdict{}).Error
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
		if !cmd.ControlKind.Valid {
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
		return
	}
	var floor commandControlFloor
	if err := floorAt(db, key).Take(&floor).Error; err != nil || floor.SyncedAt == nil {
		return
	}
	api.dispatchFloor.publishHead(key, floor)
	// Fill this replica from a peer's idempotent CAS before spending a DM call.
	var stored []commandControlVerdict
	if err := floorAt(db, key).Where("command_id IN ? AND refresh_after > ?", ids, captured).Find(&stored).Error; err != nil {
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
		if found && v.matchesFloor(floor) && v.matchesEffect(&cmd) && v.Status == cmd.Status && v.DispatchNonce == cmd.DispatchNonce {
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
		readAt := time.Now()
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
		// The command and floor predicates are read in the INSERT snapshot.
		// The worker never locks the command or advances its business state.
		res := tx.Exec(`INSERT INTO command_control_verdicts
			(tenant_id, placement_epoch, incarnation, command_id, token, created_at, status, dispatch_nonce,
			 device, point, class, kind, writer, generation, coverage_epoch, source_epoch, read_at, refresh_after, decision)
			SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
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
				refresh_after = excluded.refresh_after, decision = excluded.decision
			WHERE command_control_verdicts.read_at <= excluded.read_at`,
			verdict.TenantId, verdict.PlacementEpoch, verdict.Incarnation, verdict.CommandId, verdict.Token, verdict.CreatedAt,
			verdict.Status, verdict.DispatchNonce, verdict.Device, verdict.Point, verdict.Class, verdict.Kind, verdict.Writer,
			verdict.Generation, verdict.CoverageEpoch, verdict.SourceEpoch, verdict.ReadAt, verdict.RefreshAfter, string(encoded),
			key.tenant, cmd.ID, cmd.Token, cmd.CreatedAt, cmd.Status, cmd.DispatchNonce, cmd.DeviceToken, cmd.Name,
			cmd.OriginClass, cmd.ControlKind, cmd.ControlWriter, cmd.BatchId,
			key.tenant, key.placement.Generation, key.epoch, floor.Presence, floor.Generation, floor.CoverageEpoch, floor.SourceEpoch)
		saved = res.RowsAffected == 1
		return res.Error
	})
	return err == nil && saved && api.RDB.EvidencePlacementOf(ctx) == key.placement
}

func timeFromDispatchEpoch(epoch int64) time.Time {
	if epoch == 0 {
		return time.Time{}
	}
	return time.UnixMicro(epoch)
}

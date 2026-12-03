// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	dispatchFloorCapacity  = 4096
	dispatchFloorInterval  = time.Second
	dispatchFloorFreshness = 5 * dispatchFloorInterval
	dispatchFloorPage      = 64
)

type dispatchFloorKey struct {
	tenant  dispatchTenantEpoch
	command string
}

type dispatchTenantEpoch struct {
	tenant    string
	epoch     int64
	known     bool
	placement rdb.EvidencePlacement
}

type dispatchFloorHead struct {
	generation int64
	observed   time.Time
}

type dispatchFloor struct {
	mu       sync.Mutex
	heads    map[dispatchTenantEpoch]dispatchFloorHead
	entries  map[dispatchFloorKey]dispatchVerdict
	coverage map[dispatchFloorKey]dispatchCoverage
}

type dispatchVerdict struct {
	device string
	control.Decision
}

type dispatchCoverage struct {
	epoch    string
	observed time.Time
}

func (f *dispatchFloor) observe(key dispatchFloorKey, now time.Time) control.Decision {
	unknown := control.Decision{Result: control.OutcomeWouldDefer, Reason: control.ReasonFloorUninitialized}
	if !f.mu.TryLock() {
		return unknown
	}
	defer f.mu.Unlock()
	head, known := f.heads[key.tenant]
	if !known {
		return unknown
	}
	generation := head.generation
	if now.Sub(head.observed) >= dispatchFloorFreshness {
		return control.Decision{Result: control.OutcomeWouldDefer, Reason: control.ReasonFloorStale,
			Generation: &generation, GenerationFrom: control.GenerationDispatchFloor}
	}
	verdict := f.entries[key]
	decision := verdict.Decision
	coverage := f.coverage[dispatchFloorKey{key.tenant, verdict.device}]
	if decision.Generation == nil || *decision.Generation != generation || decision.CoverageEpoch != coverage.epoch {
		unknown.Generation, unknown.GenerationFrom = &generation, control.GenerationDispatchFloor
		return unknown
	}
	if decision.ObservedAt == nil || now.Sub(*decision.ObservedAt) >= dispatchFloorFreshness {
		return control.Decision{Result: control.OutcomeWouldDefer, Reason: control.ReasonFloorStale,
			Generation: &generation, GenerationFrom: control.GenerationDispatchFloor}
	}
	if decision.Result == control.OutcomeUnknown {
		decision.GenerationFrom = control.GenerationDispatchFloor
		return decision
	}
	if decision.ValidUntil == nil || !now.Before(*decision.ValidUntil) {
		return control.Decision{Result: control.OutcomeWouldDefer, Reason: control.ReasonVerdictExpired,
			Generation: &generation, GenerationFrom: control.GenerationDispatchFloor}
	}
	decision.GenerationFrom = control.GenerationDispatchFloor
	return decision
}

func (f *dispatchFloor) remember(tenant dispatchTenantEpoch, cmd Command, decision control.Decision) {
	if decision.Generation == nil || decision.ObservedAt == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.heads == nil || len(f.entries)+2 > dispatchFloorCapacity {
		f.heads = make(map[dispatchTenantEpoch]dispatchFloorHead)
		f.entries = make(map[dispatchFloorKey]dispatchVerdict)
		f.coverage = make(map[dispatchFloorKey]dispatchCoverage)
	}
	generation := *decision.Generation
	head := f.heads[tenant]
	if generation < head.generation {
		return
	}
	if generation > head.generation || decision.ObservedAt.After(head.observed) {
		f.heads[tenant] = dispatchFloorHead{generation: generation, observed: *decision.ObservedAt}
	}
	device := dispatchFloorKey{tenant, cmd.DeviceToken}
	if !decision.ObservedAt.Before(f.coverage[device].observed) {
		f.coverage[device] = dispatchCoverage{decision.CoverageEpoch, *decision.ObservedAt}
	}
	id := dispatchFloorKey{tenant, "id:" + strconv.FormatUint(uint64(cmd.ID), 10)}
	previous := f.entries[id]
	if previous.ObservedAt == nil || !decision.ObservedAt.Before(*previous.ObservedAt) ||
		(previous.Generation != nil && generation > *previous.Generation) {
		verdict := dispatchVerdict{cmd.DeviceToken, decision}
		f.entries[id] = verdict
		f.entries[dispatchFloorKey{tenant, "token:" + cmd.Token}] = verdict
	}
}

type dispatchPlacementKey struct{}

func (api *Api) dispatchIncarnation(ctx context.Context) (context.Context, *rdb.TenantIncarnation) {
	if api.ControlJournal == nil {
		return ctx, nil
	}
	ctx = context.WithValue(ctx, dispatchPlacementKey{}, api.RDB.EvidencePlacementOf(ctx))
	return rdb.ObserveTenantIncarnation(ctx)
}

func dispatchEpoch(tenant string, placement rdb.EvidencePlacement, incarnation rdb.TenantIncarnation) dispatchTenantEpoch {
	return dispatchTenantEpoch{tenant: tenant, placement: placement, epoch: incarnation.Epoch.UnixMicro(), known: incarnation.Known}
}

func (api *Api) journalDispatch(ctx context.Context, id uint, token, nonce, boundary string, captured time.Time, incarnation *rdb.TenantIncarnation) {
	j := api.ControlJournal
	if j == nil {
		return
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	key := "token:" + token
	if id != 0 {
		key = "id:" + strconv.FormatUint(uint64(id), 10)
	}
	stage := controljournal.StageCommandDispatch
	placement, _ := ctx.Value(dispatchPlacementKey{}).(rdb.EvidencePlacement)
	var capturedIncarnation rdb.TenantIncarnation
	if incarnation != nil {
		capturedIncarnation = *incarnation
	}
	epoch := dispatchEpoch(tenant, placement, capturedIncarnation)
	decision := api.dispatchFloor.observe(dispatchFloorKey{epoch, key}, time.Now())
	action := api.controlBoundary(stage, decision)
	j.TryWork(stage, 1, func(worker context.Context, emit func(controljournal.Row)) {
		read, cancel := context.WithTimeout(core.WithTenant(worker, tenant), api.evidenceCallTimeout())
		defer cancel()
		row := controljournal.Row{TenantId: tenant, Stage: stage, EffectID: key + "/" + nonce,
			Decision: decision, Action: action, Baseline: controljournal.BaselineCommitted,
			BaselineReason: boundary, CapturedAt: captured, Placement: placement, Incarnation: capturedIncarnation}
		var cmd Command
		db := j.EvidenceDB(read, placement)
		if db == nil {
			j.Drop(stage, "write_failed")
			return
		}
		if id != 0 {
			db = db.Where("id = ?", id)
		} else {
			db = db.Where("token = ?", token)
		}
		if err := db.Where("created_at <= ?", captured).Take(&cmd).Error; err != nil {
			emit(row)
			return
		}
		row.Device, row.Point, row.RelatedEffectID = cmd.DeviceToken, cmd.Name, cmd.Token
		if !cmd.ControlKind.Valid && decision.Reason == control.ReasonFloorUninitialized {
			row.Decision = control.Decision{Result: control.OutcomeNoEvidence, Reason: control.ReasonNone}
		}
		effect := dispatchControlEffect(cmd)
		row.Class, row.Kind, row.Writer = effect.Class, effect.Kind, effect.Writer
		emit(row)
	})
}

func dispatchControlEffect(cmd Command) ControlEffect {
	effect := ControlEffect{Class: control.Class(cmd.OriginClass.String), Kind: control.Kind(cmd.ControlKind.String),
		Writer: cmd.ControlWriter.String}
	if !effect.Class.Valid() {
		effect.Class = control.ClassOptimization
	}
	if !cmd.ControlKind.Valid {
		effect.Kind = control.KindDirect
		if cmd.BatchId.Valid {
			effect.Kind = control.KindBulk
		}
	}
	return effect
}

// StartDispatchEvidence refreshes dispatchable commands even when no effects
// arrive. Each shard has its own bounded observer and health series.
func (api *Api) StartDispatchEvidence(ctx context.Context, ms *core.Microservice) func() {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	age := ms.NewGaugeVec("control_floor_sync_age_seconds", "Time since a populated shard last refreshed dispatch evidence.", []string{"shard"})
	pending := ms.NewGaugeVec("control_floor_pending", "Whether a shard needs its initial dispatch evidence sync.", []string{"shard"})
	for group := range api.RDB.EvidenceStores() {
		label := strconv.Itoa(group)
		pending.WithLabelValues(label).Set(1)
		workers.Go(func() {
			api.runDispatchEvidence(ctx, group, age.WithLabelValues(label), pending.WithLabelValues(label))
		})
	}
	return func() {
		cancel()
		workers.Wait()
	}
}

func (api *Api) runDispatchEvidence(ctx context.Context, group int, age, pending prometheus.Gauge) {
	tick := time.NewTicker(dispatchFloorInterval)
	defer tick.Stop()
	var cursor uint
	var lastSync time.Time
	cycleFresh := true
	for ctx.Err() == nil {
		populated, fresh := api.syncDispatchEvidence(ctx, group, &cursor)
		cycleFresh = cycleFresh && fresh
		switch {
		case cursor == 0 && cycleFresh:
			lastSync = time.Now()
			age.Set(0)
			pending.Set(0)
		case populated && lastSync.IsZero():
			pending.Set(1)
		case populated:
			age.Set(time.Since(lastSync).Seconds())
		}
		if cursor == 0 {
			cycleFresh = true
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

func (api *Api) syncDispatchEvidence(ctx context.Context, group int, cursor *uint) (populated, fresh bool) {
	captured := time.Now()
	ctx, cancel := context.WithTimeout(ctx, dispatchFloorInterval)
	defer cancel()
	db := api.ControlJournal.EvidenceShardDB(ctx, group)
	if db == nil {
		return true, false
	}
	var commands []Command
	err := db.Select("id", "created_at", "tenant_id", "token", "device_token", "name", "status", "origin_class",
		"control_kind", "control_writer", "batch_id").Where("id > ?", *cursor).Where(`(status IN ? OR (control_kind IS NULL AND NOT EXISTS (
		SELECT 1 FROM control_admission_journal AS evidence WHERE evidence.tenant_id = commands.tenant_id
		AND evidence.effect_id = commands.token AND evidence.stage = ?)))`,
		[]string{CommandQueued.String(), CommandHeld.String(), CommandParked.String(), CommandSent.String()},
		controljournal.StageCommandEnqueue).Order("id ASC").Limit(dispatchFloorPage).Find(&commands).Error
	if err != nil {
		return true, false
	}
	if len(commands) == 0 {
		populated = *cursor != 0
		*cursor = 0
		return populated, true
	}
	*cursor = commands[len(commands)-1].ID
	type question struct {
		tenant, point string
		effect        ControlEffect
	}
	groups := make(map[question][]Command)
	for _, cmd := range commands {
		q := question{cmd.TenantId, cmd.Name, dispatchControlEffect(cmd)}
		groups[q] = append(groups[q], cmd)
	}
	fresh = true
	for q, commands := range groups {
		if !api.syncDispatchGroup(ctx, group, q.tenant, q.point, q.effect, commands, captured) {
			fresh = false
		}
	}
	return true, fresh
}

func (api *Api) syncDispatchGroup(ctx context.Context, group int, tenant, point string, effect ControlEffect, commands []Command,
	captured time.Time) bool {
	ctx = core.WithTenant(ctx, tenant)
	placement := api.RDB.EvidencePlacementOf(ctx)
	if placement.Group != group {
		return false
	}
	db := api.ControlJournal.EvidenceDB(ctx, placement)
	if db == nil {
		return false
	}
	incarnation, err := controljournal.EvidenceIncarnation(db, tenant, captured)
	if err != nil {
		return false
	}
	devices := make([]string, 0, len(commands))
	for _, cmd := range commands {
		if !cmd.ControlKind.Valid {
			var receipt controljournal.Row
			result := db.Select("effect_id").Where("stage = ? AND effect_id = ?", controljournal.StageCommandEnqueue, cmd.Token).
				Limit(1).Find(&receipt)
			if result.Error == nil && result.RowsAffected == 0 {
				api.ControlJournal.Try(controljournal.Row{TenantId: tenant, Stage: controljournal.StageCommandEnqueue,
					EffectID: cmd.Token, Point: cmd.Name, Device: cmd.DeviceToken, Baseline: controljournal.BaselineCommitted,
					Decision:   control.Decision{Result: control.OutcomeNoEvidence, Reason: control.ReasonNone},
					CapturedAt: captured, Placement: placement, Incarnation: incarnation})
			}
		}
		if cmd.Status == CommandQueued.String() || cmd.Status == CommandHeld.String() ||
			cmd.Status == CommandParked.String() || cmd.Status == CommandSent.String() {
			devices = append(devices, cmd.DeviceToken)
		}
	}
	if len(devices) == 0 {
		return true
	}
	if api.ControlEvidence == nil {
		return false
	}
	answer, err := api.ControlEvidence.ReadControlEvidence(ctx, dedupeBatchTokens(devices), point, effect)
	if err != nil {
		return false
	}
	current, err := controljournal.EvidenceIncarnation(db, tenant, captured)
	if err != nil || current != incarnation || api.RDB.EvidencePlacementOf(ctx) != placement {
		return false
	}
	epoch := dispatchEpoch(tenant, placement, incarnation)
	fresh := true
	for _, cmd := range commands {
		decision := answer.Decisions[cmd.DeviceToken]
		if decision.Generation == nil || decision.ObservedAt == nil || decision.CoverageEpoch == "" {
			fresh = false
			continue
		}
		api.dispatchFloor.remember(epoch, cmd, decision)
	}
	return fresh
}

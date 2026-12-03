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
)

const (
	dispatchFloorCapacity  = 4096
	dispatchFloorFreshness = 2 * time.Second
)

type dispatchFloorKey struct {
	tenant  dispatchTenantEpoch
	command string
}

type dispatchTenantEpoch struct {
	tenant string
	epoch  int64
	known  bool
}

type dispatchFloorHead struct {
	generation int64
	synced     time.Time
}

type dispatchFloor struct {
	mu      sync.Mutex
	heads   map[dispatchTenantEpoch]dispatchFloorHead
	entries map[dispatchFloorKey]control.Decision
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
	if now.Sub(head.synced) >= dispatchFloorFreshness {
		return control.Decision{Result: control.OutcomeWouldDefer, Reason: control.ReasonFloorStale,
			Generation: &generation, GenerationFrom: control.GenerationDispatchFloor}
	}
	decision := f.entries[key]
	if decision.Generation == nil || *decision.Generation != generation {
		unknown.Generation, unknown.GenerationFrom = &generation, control.GenerationDispatchFloor
		return unknown
	}
	if decision.ValidUntil == nil || !now.Before(*decision.ValidUntil) {
		return control.Decision{Result: control.OutcomeWouldDefer, Reason: control.ReasonVerdictExpired,
			Generation: &generation, GenerationFrom: control.GenerationDispatchFloor}
	}
	decision.GenerationFrom = control.GenerationDispatchFloor
	return decision
}

func (f *dispatchFloor) remember(tenant dispatchTenantEpoch, cmd Command, decision control.Decision) {
	if decision.Generation == nil || decision.ValidUntil == nil || decision.Result == control.OutcomeUnknown {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.heads == nil || len(f.entries)+2 > dispatchFloorCapacity {
		f.heads = make(map[dispatchTenantEpoch]dispatchFloorHead)
		f.entries = make(map[dispatchFloorKey]control.Decision)
	}
	generation := *decision.Generation
	if generation >= f.heads[tenant].generation {
		f.heads[tenant] = dispatchFloorHead{generation: generation, synced: time.Now()}
		f.entries[dispatchFloorKey{tenant, "id:" + strconv.FormatUint(uint64(cmd.ID), 10)}] = decision
		f.entries[dispatchFloorKey{tenant, "token:" + cmd.Token}] = decision
	}
}

func (api *Api) dispatchIncarnation(ctx context.Context) (context.Context, *rdb.TenantIncarnation) {
	if api.ControlJournal == nil {
		return ctx, nil
	}
	return rdb.ObserveTenantIncarnation(ctx)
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
	epoch := dispatchTenantEpoch{tenant: tenant}
	if incarnation != nil && incarnation.Known {
		epoch.epoch, epoch.known = incarnation.Epoch.UnixMicro(), true
	}
	decision := api.dispatchFloor.observe(dispatchFloorKey{epoch, key}, captured)
	action := j.Boundary(stage, decision)
	j.TryWork(stage, 1, func(worker context.Context, emit func(controljournal.Row)) {
		read, cancel := context.WithTimeout(core.WithTenant(worker, tenant), api.evidenceCallTimeout())
		defer cancel()
		row := controljournal.Row{TenantId: tenant, Stage: stage, EffectID: key + "/" + nonce,
			Decision: decision, Action: action, Baseline: controljournal.BaselineCommitted,
			BaselineReason: boundary, CapturedAt: captured}
		if incarnation != nil {
			row.Incarnation = *incarnation
		}
		var cmd Command
		db := j.EvidenceDB(read)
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
		row.Class = control.Class(cmd.OriginClass.String)
		if !row.Class.Valid() {
			row.Class = control.ClassOptimization
		}
		row.Kind = control.Kind(cmd.ControlKind.String)
		if !cmd.ControlKind.Valid {
			row.Kind = control.KindDirect
			if cmd.BatchId.Valid {
				row.Kind = control.KindBulk
			}
		}
		if cmd.ControlWriter.Valid {
			row.Writer = cmd.ControlWriter.String
		}
		emit(row)

		// Keep the later snapshot distinct from the boundary observation.
		row.Attempt = 1
		if api.ControlEvidence == nil {
			row.Decision = control.UnknownDecision(control.ReasonClaimStoreUnavailable)
		} else {
			effect := ControlEffect{Class: row.Class, Kind: row.Kind, Writer: row.Writer}
			answer, err := api.ControlEvidence.ReadControlEvidence(read, []string{row.Device}, row.Point, effect)
			if err != nil {
				row.Decision = controljournal.ClaimReadFailure(err)
			} else {
				r := enqueueControlReceipt{devices: make(map[string]enqueueDecision, 1)}
				r.record(row.Device, answer.Decisions[row.Device], answer.Evidence[row.Device], 0)
				row.Decision = r.devices[row.Device].decision
				api.dispatchFloor.remember(epoch, cmd, row.Decision)
			}
		}
		emit(row)
	})
}

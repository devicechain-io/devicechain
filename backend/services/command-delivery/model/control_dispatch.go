// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	dispatchFloorCapacity    = 4096
	dispatchFloorInterval    = time.Second
	dispatchFloorFreshness   = 2 * dispatchFloorInterval
	dispatchVerdictFreshness = 2 * time.Second
	// dispatchVerdictRefreshLead is how long a stored verdict must still have to run for the
	// re-verdict worker to keep it rather than read it again: one interval to the next visit, and
	// half of one for that visit's read to land before the kept verdict lapses.
	dispatchVerdictRefreshLead = dispatchFloorInterval + dispatchFloorInterval/2
	dispatchFloorPage          = 64
)

type dispatchTenantEpoch struct {
	tenant    string
	epoch     int64
	known     bool
	placement rdb.EvidencePlacement
}

type dispatchFloorKey struct {
	tenant dispatchTenantEpoch
	id     uint
}

type dispatchDeviceKey struct {
	tenant dispatchTenantEpoch
	device string
}

type dispatchFloor struct {
	mu            sync.Mutex
	revision      atomic.Uint64
	heads         map[dispatchTenantEpoch]commandControlFloor
	entries       map[dispatchFloorKey]commandControlVerdict
	devices       map[dispatchDeviceKey]commandControlVerdict
	scanFreshness map[int]time.Duration
}

func (f *dispatchFloor) setScanFreshness(group int, ttl time.Duration) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.scanFreshness == nil {
		f.scanFreshness = make(map[int]time.Duration)
	}
	f.scanFreshness[group] = ttl
}

func (f *dispatchFloor) publishHead(key dispatchTenantEpoch, row commandControlFloor) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	old, exists := f.heads[key]
	if exists && (old.ObservedAt.After(row.ObservedAt) || old.SourceEpoch > row.SourceEpoch ||
		(old.SourceEpoch == row.SourceEpoch && (old.Generation > row.Generation || old.CoverageEpoch > row.CoverageEpoch))) {
		return
	}
	if exists && old.sameVersion(row) && old.ObservedAt.Equal(row.ObservedAt) && sameDispatchTime(old.SyncedAt, row.SyncedAt) {
		return
	}
	if f.heads == nil || len(f.heads) >= dispatchFloorCapacity {
		f.heads = make(map[dispatchTenantEpoch]commandControlFloor)
	}
	f.revision.Add(1)
	f.heads[key] = row
}

func sameDispatchTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func (f *dispatchFloor) publishVerdict(key dispatchFloorKey, verdict commandControlVerdict) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	floor, ok := f.heads[key.tenant]
	if !ok || !verdict.matchesFloor(floor) || f.entries[key].ReadAt.After(verdict.ReadAt) {
		return
	}
	if f.entries == nil || len(f.entries) >= dispatchFloorCapacity {
		f.entries = make(map[dispatchFloorKey]commandControlVerdict)
		f.devices = make(map[dispatchDeviceKey]commandControlVerdict)
	}
	device := dispatchDeviceKey{key.tenant, verdict.Device}
	if version := verdict.Decision.DeviceCoverage; version != nil {
		prior := f.devices[device]
		if other := prior.Decision.DeviceCoverage; other != nil && prior.matchesFloor(floor) {
			if version.Device < other.Device || (version.Device == other.Device && version.Generation < other.Generation) {
				return
			}
		}
		if !prior.matchesFloor(floor) || !verdict.ReadAt.Before(prior.ReadAt) {
			f.devices[device] = verdict
		}
	}
	f.revision.Add(1)
	f.entries[key] = verdict
}

func (v commandControlVerdict) matchesFloor(f commandControlFloor) bool {
	return v.Generation == f.Generation && v.CoverageEpoch == f.CoverageEpoch && v.SourceEpoch == f.SourceEpoch
}

func (v commandControlVerdict) matchesEffect(cmd *Command) bool {
	effect := dispatchControlEffect(*cmd)
	return v.Token == cmd.Token && v.CreatedAt.Equal(cmd.CreatedAt) && v.Device == cmd.DeviceToken &&
		v.Point == cmd.Name && v.Class == effect.Class && v.Kind == effect.Kind && v.Writer == effect.Writer
}

func (f *dispatchFloor) observe(key dispatchFloorKey, cmd *Command, status string, nonce sql.NullString,
	capture dispatchCapture, now time.Time) (control.Decision, commandControlFloor) {
	deferDecision := control.Decision{Result: control.OutcomeWouldDefer, Reason: control.ReasonFloorUninitialized}
	if f == nil {
		return deferDecision, commandControlFloor{}
	}
	if !f.mu.TryLock() {
		deferDecision.Reason = control.ReasonFloorStale
		return deferDecision, commandControlFloor{}
	}
	defer f.mu.Unlock()
	floor, initialized := f.heads[key.tenant]
	if !initialized || floor.SyncedAt == nil {
		return deferDecision, floor
	}
	deferDecision.Generation, deferDecision.GenerationFrom = &floor.Generation, control.GenerationDispatchFloor
	freshness := max(dispatchFloorFreshness, f.scanFreshness[key.tenant.placement.Group])
	revisionMoved := capture.revision != f.revision.Load()
	if now.Sub(*floor.SyncedAt) >= freshness || (revisionMoved && !capture.resyncHold) {
		deferDecision.Reason = control.ReasonFloorStale
		return deferDecision, floor
	}
	v := f.entries[key]
	deferDecision.Reason = control.ReasonVerdictExpired
	if revisionMoved {
		// The lock keeps the current revision and its evidence together. A pull can
		// use that evidence only if it still proves a hold at the original claim time.
		deferDecision.Reason = control.ReasonFloorStale
		if v.Decision.Result != control.OutcomeWouldRefuse || v.Decision.Reason != control.ReasonControlHold {
			return deferDecision, floor
		}
	}
	if !v.matchesEffect(cmd) || !v.matchesFloor(floor) || v.ReadAt.After(capture.at) ||
		(status != "" && (status != v.Status || nonce != v.DispatchNonce)) ||
		(status == "" && !dispatchClaimableStatus(v.Status)) {
		return deferDecision, floor
	}
	decision := v.Decision
	if d := decision.DeviceCoverage; d != nil {
		latest := f.devices[dispatchDeviceKey{key.tenant, cmd.DeviceToken}]
		if version := latest.Decision.DeviceCoverage; version == nil || *version != *d ||
			latest.Decision.CoverageEpoch != decision.CoverageEpoch {
			return deferDecision, floor
		}
	}
	if decision.Result == control.OutcomeUnknown && now.Before(v.RefreshAfter) {
		return decision, floor
	}
	expiryAt := now
	if capture.resyncHold && decision.Result == control.OutcomeWouldRefuse && decision.Reason == control.ReasonControlHold {
		expiryAt = capture.at
	}
	if decision.ValidUntil == nil || !expiryAt.Before(*decision.ValidUntil) || !expiryAt.Before(v.RefreshAfter) {
		return deferDecision, floor
	}
	return decision, floor
}

func (f *dispatchFloor) version() uint64 {
	if f == nil {
		return 0
	}
	return f.revision.Load()
}

func dispatchClaimableStatus(status string) bool {
	return status == CommandQueued.String() || status == CommandHeld.String() || status == CommandParked.String()
}

func dispatchEpoch(tenant string, placement rdb.EvidencePlacement, incarnation rdb.TenantIncarnation) dispatchTenantEpoch {
	key := dispatchTenantEpoch{tenant: tenant, placement: placement, known: incarnation.Known}
	if !incarnation.Epoch.IsZero() {
		key.epoch = incarnation.Epoch.UnixMicro()
	}
	return key
}

type dispatchRouteKey struct{}

// WithDispatchRoute names the processor route using the shared MarkSent claim.
func WithDispatchRoute(ctx context.Context, route string) context.Context {
	return context.WithValue(ctx, dispatchRouteKey{}, route)
}

type dispatchCapture struct {
	placement   rdb.EvidencePlacement
	incarnation *rdb.TenantIncarnation
	revision    uint64
	at          time.Time
	// resyncHold marks a pull, which can record a matching CONTROL_HOLD at the capture time
	// even if the floor revision moved during the claim.
	resyncHold bool
}

func (api *Api) beginDispatchCapture(ctx context.Context, at time.Time) (context.Context, dispatchCapture) {
	if api.ControlJournal == nil {
		return ctx, dispatchCapture{}
	}
	ctx, incarnation := rdb.ObserveTenantIncarnation(ctx)
	return ctx, dispatchCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: incarnation,
		revision: api.dispatchFloor.version(), at: at}
}

// Include only the receipt inputs in the existing winning UPDATE's result.
func (c dispatchCapture) returning(q *gorm.DB) *gorm.DB {
	if c.incarnation == nil {
		return q
	}
	return q.Clauses(clause.Returning{Columns: []clause.Column{
		{Name: "id"}, {Name: "created_at"}, {Name: "token"}, {Name: "device_token"}, {Name: "name"},
		{Name: "origin_class"}, {Name: "control_kind"}, {Name: "control_writer"}, {Name: "batch_id"},
	}})
}

func (api *Api) journalDispatch(ctx context.Context, cmd *Command, previousStatus string, previousNonce sql.NullString,
	nonce, route string, capture dispatchCapture) {
	if capture.incarnation == nil {
		return
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || cmd.Token == "" {
		api.ControlJournal.Drop(controljournal.StageCommandDispatch, "write_failed")
		return
	}
	stage := controljournal.StageCommandDispatch
	incarnation := *capture.incarnation
	epoch := dispatchEpoch(tenant, capture.placement, incarnation)
	if api.RDB.EvidencePlacementOf(ctx) != capture.placement {
		epoch.placement.Known = false
	}
	decision, floor := api.dispatchFloor.observe(dispatchFloorKey{epoch, cmd.ID}, cmd, previousStatus, previousNonce, capture, time.Now())
	effect := dispatchControlEffect(*cmd)
	writer := effect.Writer
	if writer == "" {
		writer = "unknown"
	}
	var coverageEpoch *int64
	var floorObservedAt *time.Time
	if floor.Presence != "" {
		coverageEpoch, floorObservedAt = &floor.CoverageEpoch, &floor.ObservedAt
	}
	api.ControlJournal.Try(controljournal.Row{
		TenantId: tenant, Stage: stage, EffectID: cmd.Token + "/" + nonce,
		RelatedEffectID: cmd.Token, Point: cmd.Name, Device: cmd.DeviceToken,
		Class: effect.Class, Kind: effect.Kind, Writer: writer, Decision: decision,
		Action: api.controlBoundary(stage, decision), Baseline: controljournal.BaselineCommitted,
		BaselineReason: route, CapturedAt: capture.at, Placement: capture.placement, Incarnation: incarnation,
		FloorCoverageEpoch: coverageEpoch, FloorObservedAt: floorObservedAt, FloorSyncedAt: floor.SyncedAt,
	})
}

func dispatchControlEffect(cmd Command) ControlEffect {
	class, _ := control.Parse(cmd.OriginClass)
	effect := ControlEffect{Class: class, Kind: control.Kind(cmd.ControlKind.String)}
	if cmd.ControlKind.Valid && cmd.ControlWriter.Valid {
		effect.Writer = cmd.ControlWriter.String
	}
	if !cmd.ControlKind.Valid {
		effect.Kind = control.KindDirect
		if cmd.BatchId.Valid {
			effect.Kind = control.KindBulk
		}
	}
	return effect
}

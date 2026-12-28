// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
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
	pin       uint64 // evidence storage generation, independent of the live routing capture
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
	decision := v.Decision
	controlHold := decision.Result == control.OutcomeWouldRefuse && decision.Reason == control.ReasonControlHold
	deferDecision.Reason = control.ReasonVerdictExpired
	if revisionMoved {
		// The lock keeps the current revision and its evidence together. A pull can
		// use that evidence only if it still proves a hold at the original claim time.
		deferDecision.Reason = control.ReasonFloorStale
		if !controlHold {
			return deferDecision, floor
		}
	}
	// HoldCommand changes QUEUED to HELD without starting a new dispatch attempt.
	queuedHold := capture.directPull && controlHold && v.Status == CommandQueued.String() && status == CommandHeld.String()
	if !v.matchesEffect(cmd) || !v.matchesFloor(floor) || v.ReadAt.After(capture.at) ||
		(status != "" && (nonce != v.DispatchNonce || (status != v.Status && !queuedHold))) ||
		(status == "" && !dispatchClaimableStatus(v.Status)) {
		return deferDecision, floor
	}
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
	if capture.resyncHold && controlHold {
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
	key := dispatchTenantEpoch{tenant: tenant, placement: placement, pin: placement.Generation, known: incarnation.Known}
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

// Only a verified reservation path supplies this private transaction participant.
// Legacy callers have no participant and cannot win an enforcing claim.
type dispatchClaim interface {
	lock(*gorm.DB) error
	observe(*gorm.DB, Command) error
	persist(*gorm.DB, Command, string, *controljournal.Row) error
}
type dispatchClaimKey struct{}

type dispatchCapture struct {
	// row names the one command a claim is for: a condition on its id or token, and its values.
	row                  []any
	provenance, previous string
	// gateway is the gateway the claimed command is sent through, and gatewayCommand its id.
	gateway        GatewayDispatch
	gatewayCommand uint

	admission   *controljournal.Row
	placement   rdb.EvidencePlacement
	incarnation *rdb.TenantIncarnation
	revision    uint64
	at          time.Time
	// resyncHold marks a pull, which can record a matching CONTROL_HOLD at the capture time
	// even if the floor revision moved during the claim.
	resyncHold   bool
	shadow       *shadowDispatch
	reservedPull bool
	directPull   bool // unmanaged claim or reclaim, never a reserved handoff
	pullUnit     *unitswap.ResolvedUnit
	// settle makes this a confirmation. It locks the quoted dispatch, decides whether it may
	// start, and takes a refused one out of SENT, all in the claim's transaction.
	settle func(tx *gorm.DB) (startable bool, err error)
}

func (api *Api) beginDispatchCapture(ctx context.Context, at time.Time) (context.Context, dispatchCapture) {
	if api.ControlJournal == nil && !api.checksControl() && !routeExclusionEnabled {
		return ctx, dispatchCapture{}
	}
	ctx, incarnation := rdb.ObserveTenantIncarnation(ctx)
	return ctx, dispatchCapture{placement: api.RDB.EvidencePlacementOf(ctx), incarnation: incarnation,
		revision: api.dispatchFloor.version(), at: at}
}

// Include only the receipt inputs in the existing winning UPDATE's result.
func (c dispatchCapture) returning(q *gorm.DB) *gorm.DB {
	if c.incarnation == nil && c.provenance == "" && c.shadow == nil {
		return q
	}
	return q.Clauses(clause.Returning{Columns: []clause.Column{
		{Name: "id"}, {Name: "tenant_id"}, {Name: "created_at"}, {Name: "token"}, {Name: "device_token"}, {Name: "name"},
		{Name: "origin_class"}, {Name: "control_kind"}, {Name: "control_writer"}, {Name: "batch_id"},
	}})
}

func (api *Api) journalDispatch(ctx context.Context, cmd *Command, previousStatus string, previousNonce sql.NullString,
	nonce, route string, capture dispatchCapture) {
	if capture.incarnation == nil || api.ControlJournal == nil {
		return
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || cmd.Token == "" {
		api.ControlJournal.Drop(controljournal.StageCommandDispatch, "write_failed")
		return
	}
	if capture.admission != nil {
		row := *capture.admission
		row.EffectID, row.BaselineReason = cmd.Token+"/"+nonce, route
		api.ControlJournal.Try(row)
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
	row := controljournal.Row{
		TenantId: tenant, Stage: stage, EffectID: cmd.Token + "/" + nonce,
		RelatedEffectID: cmd.Token, Point: cmd.Name, Device: cmd.DeviceToken,
		Class: effect.Class, Kind: effect.Kind, Writer: writer, Decision: decision,
		Baseline: controljournal.BaselineCommitted, BaselineReason: route,
		CapturedAt: capture.at, Placement: capture.placement, Incarnation: incarnation,
		FloorCoverageEpoch: coverageEpoch, FloorObservedAt: floorObservedAt, FloorSyncedAt: floor.SyncedAt,
	}
	api.controlBoundary(&row, control.Activation{}, control.PolicyStamp{})
	api.ControlJournal.Try(row)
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

// DispatchEffect is the control effect a reservation for this command must name.
func (c Command) DispatchEffect() control.Effect {
	e := dispatchControlEffect(c)
	return control.Effect{Stamp: control.Stamp{Class: e.Class, Writer: e.Writer}, Kind: e.Kind}
}

func (v commandControlVerdict) matchesActivation(active control.Activation) bool {
	if !active.Verified {
		return v.ActivationEpoch == nil && v.PolicyRevision == nil
	}
	return v.TenantId == active.Tenant && v.ActivationEpoch != nil && *v.ActivationEpoch == active.Epoch &&
		v.PolicyRevision != nil && *v.PolicyRevision == active.Revision
}

// AuthorizeSparkplugRepair uses confirmation's route and owner fences. There
// is no command row, so capture the purge epoch explicitly before exposure.
func (api *Api) AuthorizeSparkplugRepair(ctx context.Context) error {
	tenant, ok := core.TenantFromContext(ctx)
	db := api.RDB.DB(ctx)
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested || !ok || tenant == "" || core.IsSystemContext(ctx) ||
		!routeExclusionEnabled || !api.checksControl() || db.Dialector.Name() != "postgres" {
		return errControlDeferred
	}
	_, capture := api.beginDispatchCapture(ctx, time.Now())
	return db.Transaction(func(tx *gorm.DB) error {
		var generation int64
		if err := fenceLegacyRoute(tx, RouteConfirmCommandDispatch, &generation); err != nil {
			return err
		}
		active, err := api.commandActivation(tx)
		if err != nil {
			return err
		}
		if active.Verified {
			return errControlDeferred
		}
		if err := controljournal.LockCaptureFence(tx); err != nil {
			return err
		}
		inc, err := controljournal.EvidenceIncarnation(tx, tenant, capture.at)
		if err != nil {
			return err
		}
		capture.incarnation = &inc
		if !dispatchEpoch(tenant, capture.placement, inc).historyKnown() || api.RDB.EvidencePlacementOf(ctx) != capture.placement {
			return errControlDeferred
		}
		return api.recordExternalGrant(tx, &capture)
	}, api.activationTx(db)...)
}

// applyDispatch shares the original conditional UPDATE across broker claims,
// transport confirmations and HTTP pulls. A legacy dispatcher can requeue
// after cancellation, so check the batch again in the claim itself.
// The read takes no lock: every claim of a fan-out would otherwise share-lock
// the same batch row. None is needed, since a cancel pass and a claim meet on
// the command row, and the cancel either takes it or counts it already sent.
// The successful CAS is still the only source of a dispatch receipt.
//
// It also owns the checks that go stale while a claim waits for the row: expiry, the
// maintenance window and a disabled device (eligibleNow), and the sent_time it stamps.
// PostgreSQL evaluates an UPDATE's conditions before it waits, and does not evaluate them
// again when the lock holder left the row unchanged. So no claim waits inside the UPDATE:
// it either finds the row free, or waits first and then decides in a new statement.
func (api *Api) applyDispatch(q *gorm.DB, updates map[string]any, capture *dispatchCapture) (bool, error) {
	q = q.Where("(batch_id IS NULL OR EXISTS (?))", api.liveBatch(q.Statement.Context))
	// A legacy claim or HTTP pull meets the route's record
	// first, in its own read committed transaction (control_route_exclusion.go). Only a
	// build that can close a route takes the fence: otherwise the claim is today's.
	route := legacyRouteOf(q.Statement.Context)
	// Adapter history is about commands handed to an adapter. A direct pull hands
	// the command to the device itself, and HTTP_PULL's own closure accounts for it.
	external := routeExclusionEnabled && route != ""
	if capture.directPull || capture.reservedPull {
		route = RouteHTTPPull
	}
	fenced := routeExclusionEnabled && route != "" && (q.Dialector.Name() == "postgres" || route == RouteHTTPPull)
	// A new HTTP handout may not replace an unresolved broker or pull nonce.
	if (api.checksControl() && capture.directPull) || capture.shadow != nil {
		q = q.Where("NOT EXISTS (?)", outstandingCommand(api.RDB.DB(q.Statement.Context)))
	}
	// A claim that records its route cannot take the one-statement path.
	if !api.checksControl() && !external && !fenced && capture.provenance == "" && capture.pullUnit == nil && capture.shadow == nil && capture.gateway.Token == "" {
		return api.claimRow(q, updates, capture)
	}
	participant, _ := q.Statement.Context.Value(dispatchClaimKey{}).(dispatchClaim)
	if participant == nil && api.checksControl() {
		q = q.Where("NOT " + unitClosedToCommand)
	}
	opts := api.activationTx(q)
	if fenced && opts == nil && q.Dialector.Name() == "postgres" {
		opts = append(opts, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	}
	var won bool
	err := q.Transaction(func(claim *gorm.DB) error {
		tx := claim.Session(&gorm.Session{NewDB: true})
		var generation int64
		if fenced {
			if err := fenceLegacyRoute(tx, route, &generation); err != nil {
				return err
			}
		}
		if capture.pullUnit != nil {
			if err := unitswap.AdmitResolved(tx, *capture.pullUnit); err != nil {
				return err
			}
		}
		var active control.Activation
		if api.checksControl() {
			if participant != nil {
				if err := participant.lock(tx); err != nil {
					return err
				}
			}
			var err error
			if active, err = api.commandActivation(tx); err != nil {
				return err
			}
			// markCommandSent, confirmCommandDispatch and pull claims return
			// without a counted handoff. Only ReserveDispatch supplies the
			// private participant needed to claim under enforcement.
			if (participant != nil) != active.Verified {
				return errControlDeferred
			}
			// Only LwM2M populates previous. Tag the winning confirmation
			// under both fences. A missing mode keeps old permits restricted.
			if fenced && route == RouteConfirmCommandDispatch && !active.Verified && capture.previous != "" {
				nonce := updates["dispatch_nonce"].(sql.NullString)
				nonce.String = cmddownlink.ShadowDispatchPrefix + nonce.String
				updates["dispatch_nonce"] = nonce
			}
		}
		if capture.shadow != nil {
			if err := capture.shadow.lock(tx); err != nil {
				return err
			}
		}
		if active.Verified {
			var cmd Command
			read := api.eligibleNow(claim.Session(&gorm.Session{})).Clauses(clause.Locking{Strength: "UPDATE"}).Limit(1).Find(&cmd)
			if read.Error != nil || read.RowsAffected != 1 {
				return read.Error
			}
			if err := participant.observe(tx, cmd); err != nil {
				return err
			}
			row, err := api.dispatchAdmission(tx, &cmd, active, nil)
			if err != nil {
				return err
			}
			nonce, ok := updates["dispatch_nonce"].(sql.NullString)
			if !ok || !nonce.Valid || nonce.String == "" {
				return errControlDeferred
			}
			if err := participant.persist(tx, cmd, nonce.String, row); err != nil {
				return err
			}
			if tx.Dialector.Name() == "postgres" {
				if err := tx.Exec("SELECT set_config('dc.dispatch_nonce', ?, true)", nonce.String).Error; err != nil {
					return err
				}
			}
			capture.admission = row
		}
		if fenced && capture.directPull {
			// Repeat selection at the actual grant, under the same route lock
			// as the UPDATE and grant history. A page is never authorization.
			pin, ok := tx.Statement.Context.Value(pullSelectionKey{}).(pullSelection)
			if !ok {
				return ErrCommandRouteExcluded
			}
			if err := api.checkPullSelection(tx, generation, &pin); err != nil {
				return err
			}
			eligible, args := pullableWhere(time.Now())
			claim = claim.Where(eligible, args...)
		}
		if active.Verified {
			// An enforced claim already holds the row from its read above.
			claim = api.eligibleNow(claim)
		} else {
			var err error
			if claim, err = api.lockClaim(claim, capture); err != nil || claim == nil {
				return err
			}
		}
		result := claim.Updates(stampSent(updates))
		won = result.RowsAffected == 1
		if won && result.Error == nil && capture.provenance != "" {
			if err := capture.recordAttempt(tx, claim.Statement.Model.(*Command), updates["dispatch_nonce"].(sql.NullString).String); err != nil {
				return err
			}
		}
		if capture.shadow != nil && won && result.Error == nil {
			if err := capture.shadow.record(tx, claim.Statement.Model.(*Command), updates["dispatch_nonce"].(sql.NullString).String); err != nil {
				return err
			}
		}
		if capture.gateway.Token != "" && won && result.Error == nil {
			if err := recordGatewayDispatch(tx, capture.gateway, capture.gatewayCommand, updates["dispatch_nonce"].(sql.NullString).String); err != nil {
				return err
			}
		}
		if external && won && result.Error == nil {
			return api.recordExternalGrant(tx, capture)
		}
		if active.Verified && !won && result.Error == nil {
			// We locked a matching row. A guard refusal is retryable, unlike
			// losing the nonce race before admission.
			return errControlDeferred
		}
		return result.Error
	}, opts...)
	return won && err == nil, err
}

// claimRow is the claim outside an activation or route transaction. The common case is one
// statement: SKIP LOCKED makes a busy row match nothing instead of waiting for it, so what the
// statement decided cannot be older than the row it changed. Only a claim that changed nothing
// pays for a second look. A row that is no longer claimable is left without waiting for it.
func (api *Api) claimRow(q *gorm.DB, updates map[string]any, capture *dispatchCapture) (bool, error) {
	if len(capture.row) == 0 {
		return false, errors.New("a dispatch claim must name its command")
	}
	q = q.Session(&gorm.Session{})
	first := api.eligibleNow(q)
	postgres := q.Dialector.Name() == "postgres"
	if postgres {
		free := api.RDB.DB(q.Statement.Context).Model(&Command{}).Select("id").Where(capture.row[0], capture.row[1:]...).
			Clauses(clause.Locking{Strength: "NO KEY UPDATE", Options: "SKIP LOCKED"})
		first = first.Where("id = (?)", free)
	}
	result := first.Updates(stampSent(updates))
	if result.Error != nil || result.RowsAffected == 1 {
		return result.RowsAffected == 1, result.Error
	}
	if capture.settle == nil {
		if !postgres {
			return false, nil
		}
		var ids []uint
		if err := api.eligibleNow(q).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
			return false, err
		}
	}
	var won bool
	err := q.Transaction(func(claim *gorm.DB) error {
		claim, err := api.lockClaim(claim, capture)
		if err != nil || claim == nil {
			return err
		}
		result := claim.Updates(stampSent(updates))
		won = result.RowsAffected == 1
		return result.Error
	})
	return won && err == nil, err
}

// lockClaim waits for the row a claim names and returns the claim ready to be written, or nil
// when the row is not the claim's to take. The lock is the one the claim's UPDATE takes, so that
// UPDATE cannot wait again.
//
// A claim checks eligibility in the locking read, so a row that is already ineligible is not
// waited for, and again in the UPDATE that follows the wait. A confirmation is decided once, by
// settle, because a refusal and what happens to the refused command must agree. A confirmation
// that any other condition of the claim refuses, such as a deleted device or a stopped agent, is
// not settled and does not wait: the row belongs to the deletion or the stop.
func (api *Api) lockClaim(claim *gorm.DB, capture *dispatchCapture) (*gorm.DB, error) {
	var ids []uint
	if capture.settle != nil {
		if err := claim.Session(&gorm.Session{}).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
			return nil, err
		}
		startable, err := capture.settle(claim.Session(&gorm.Session{NewDB: true}))
		if err != nil || !startable {
			return nil, err
		}
		return claim, nil
	}
	err := api.eligibleNow(claim.Session(&gorm.Session{})).
		Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).Pluck("id", &ids).Error
	if err != nil || len(ids) != 1 {
		return nil, err
	}
	return api.eligibleNow(claim), nil
}

// eligibleNow is what every claim and confirmation requires of the moment it takes effect: the
// command has not expired, its maintenance window is open and its device is not disabled.
func (api *Api) eligibleNow(q *gorm.DB) *gorm.DB {
	started, args := startableNow(q)
	return q.Where(started, args...).
		Where("(tenant_id, device_token) NOT IN (?)", api.disabledDevices(q.Statement.Context))
}

// startableNow is the time half of eligibleNow: not expired, and inside the maintenance window. The
// time is the database's, read as the statement runs rather than when the caller built it, and
// read once: two readings could each pass on their own side of an instant at which the command
// has expired and its window has not opened yet.
func startableNow(db *gorm.DB) (string, []any) {
	at := gorm.Expr("clock.at")
	live, args := liveWhere(at)
	window, params := dispatchableNowWhere(at)
	return "(SELECT " + live + " AND " + window + " FROM (SELECT ? AS at) clock)",
		append(append(args, params...), rdb.WallNowExpr(db, time.Now))
}

// stampSent sets sent_time as the claim is written. It is this process's clock, like every other
// sent_time and the stranded horizon computed from it.
func stampSent(updates map[string]any) map[string]any {
	updates["sent_time"] = sql.NullTime{Time: time.Now(), Valid: true}
	return updates
}

func lockDispatchCoverage(tx *gorm.DB, tenant, device string) error {
	if tx.Dialector.Name() == "postgres" {
		return tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?), hashtext(?))", tenant, device).Error
	}
	return nil
}

// The asynchronous cache can explain a SHADOW dispatch, but cannot authorize
// one. Lock the matching durable verdict and check other points on this device
// too: group membership can change independently of the tenant floor.
func (api *Api) dispatchAdmission(tx *gorm.DB, cmd *Command, active control.Activation, handoff *Command) (*controljournal.Row, error) {
	if err := lockDispatchCoverage(tx, active.Tenant, cmd.DeviceToken); err != nil {
		return nil, err
	}
	key, floor, err := api.lockedControlFloor(tx, active.Tenant, time.Now())
	if err != nil {
		return nil, err
	}
	var v commandControlVerdict
	err = floorAt(tx.Where("tenant_id = ? AND command_id = ?", active.Tenant, cmd.ID), key).
		Clauses(clause.Locking{Strength: "SHARE"}).Take(&v).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err != nil || !v.matchesActivation(active) {
		return nil, errControlDeferred
	}
	var peers []commandControlVerdict
	err = floorAt(tx.Where("tenant_id = ? AND device = ? AND command_id <> ? AND refresh_after > ?",
		active.Tenant, cmd.DeviceToken, cmd.ID, time.Now()), key).Find(&peers).Error
	if err != nil {
		return nil, err
	}
	// Only a broker handoff may use either the original claim evidence
	// or a worker refresh for the exact SENT nonce locked by the caller.
	// The original of a confirmation or re-pull is SENT too, under the
	// nonce it replaced, so the nonce tells the two apart.
	if handoff != nil && v.Status == CommandSent.String() && v.DispatchNonce == handoff.DispatchNonce {
		cmd = handoff
	}
	current := func(at time.Time) bool {
		return readinessFloorCurrent(floor, at) && currentReadinessVerdict(v, cmd, floor, at) &&
			api.RDB.EvidencePlacementOf(tx.Statement.Context) == key.placement
	}
	now := time.Now()
	if !current(now) {
		return nil, errControlDeferred
	}
	for _, peer := range peers {
		if peer.matchesFloor(floor) && (peer.Decision.DeviceCoverage == nil ||
			*peer.Decision.DeviceCoverage != *v.Decision.DeviceCoverage || peer.Decision.CoverageEpoch != v.Decision.CoverageEpoch) {
			return nil, errControlDeferred
		}
	}
	row := &controljournal.Row{
		TenantId: active.Tenant, Stage: controljournal.StageCommandDispatch, RelatedEffectID: cmd.Token,
		Point: v.Point, Device: v.Device, Class: v.Class, Kind: v.Kind, Writer: v.Writer,
		Decision: v.Decision, Baseline: controljournal.BaselineCommitted, CapturedAt: now,
		Placement: key.placement, Incarnation: rdb.TenantIncarnation{Epoch: timeFromDispatchEpoch(key.epoch), Known: true},
		FloorCoverageEpoch: &floor.CoverageEpoch, FloorObservedAt: &floor.ObservedAt, FloorSyncedAt: floor.SyncedAt,
	}
	api.controlBoundary(row, active, control.PolicyStamp{Tenant: v.TenantId, Epoch: *v.ActivationEpoch, Revision: *v.PolicyRevision})
	switch row.Action {
	case control.ActionContinue:
		if err := api.commandInterlock(tx, active, *row, cmd.ID); err != nil {
			return nil, err
		}
		// The locks keep evidence stable, but the scope wait can outlive
		// either the floor or the verdict. Handoff has no later SQL guard.
		row.CapturedAt = time.Now()
		if !current(row.CapturedAt) {
			return nil, errControlDeferred
		}
		return row, nil
	case control.ActionRefuse:
		return nil, rejected(RejectionCode(v.Decision.Reason), "a control claim covers this dispatch")
	default:
		return nil, errControlDeferred
	}
}

// The legacy broker path has no single-use begin. Never treat a current
// verdict as permission to publish on an enforcing tenant.
func (api *Api) CheckDispatchHandoff(ctx context.Context, before *Command, nonce string) error {
	if !api.checksControl() {
		return nil
	}
	return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		active, err := api.commandActivation(tx)
		if err != nil || !active.Verified {
			return err
		}
		if _, ok := ctx.Value(dispatchClaimKey{}).(dispatchClaim); !ok {
			return errControlDeferred
		}
		var current Command
		err = tx.Clauses(clause.Locking{Strength: "SHARE"}).
			Where("id = ? AND token = ? AND status = ? AND dispatch_nonce = ?", before.ID, before.Token, CommandSent.String(), nonce).
			Take(&current).Error
		if err != nil || current.DeviceToken != before.DeviceToken || current.Name != before.Name ||
			!current.CreatedAt.Equal(before.CreatedAt) || dispatchControlEffect(current) != dispatchControlEffect(*before) {
			return errors.Join(errControlDeferred, err)
		}
		_, err = api.dispatchAdmission(tx, before, active, &current)
		return err
	}, api.activationTx(api.RDB.DB(ctx))...)
}

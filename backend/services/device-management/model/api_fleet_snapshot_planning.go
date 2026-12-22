// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	fleetTargetKindSnapshot = "SNAPSHOT"
	// Scale copying is private. Discovery stays at the old limit until
	// scale verification, cleanup and execution are available.
	fleetSnapshotLegacyCap = 256
	fleetSnapshotPlanCap   = MaxFleetTargetSnapshotMembers
	fleetSnapshotPlanChunk = 1_000
	fleetSnapshotV1Frame   = 32
)

var errFleetSnapshotPlanExpired = fleetErr(FleetCodeSnapshotNotFound, "the snapshot plan has expired")

// FleetSnapshotCapabilities describes the dormant planner on this responder.
func FleetSnapshotCapabilities() ledger.SnapshotPlanCapabilities {
	return ledger.SnapshotPlanCapabilities{
		ContractVersion: ledger.SnapshotPlanContractVersion,
		DriverProtocol:  fleetRequiredProtocol(FleetKindConfigSet, fleetTargetKindSnapshot),
		SupportedKinds:  []string{FleetKindConfigSet},
		MaxTargets:      fleetSnapshotLegacyCap,
		MaxKeys:         ledger.MaxSnapshotKeys,
		MaxIntentBytes:  ledger.MaxIntentBytes,
		StartActivated:  false,
	}
}

// Hooks model a rollback or a lost response around a chunk commit in PG fixtures.
type fleetSnapshotPlanHooks struct {
	beforeCommit func(*gorm.DB) error
	afterCommit  func() error
}

type fleetSnapshotPlanRequest struct {
	// The request envelope already used v=2 for contract v1. Preserve its
	// scalar intent byte for byte. Only a v2 contract carries a patch.
	V          int                   `json:"v"`
	Tenant     string                `json:"tenant"`
	SnapshotID uint                  `json:"snapshotId"`
	Name       string                `json:"name"`
	Actor      string                `json:"actor"`
	Kind       string                `json:"kind"`
	Intent     *FleetConfigSetIntent `json:"intent,omitempty"`
	Patch      *fleetSnapshotPatch   `json:"patch,omitempty"`
	Safety     ledger.Safety         `json:"safety"`
}

// The planner names the frozen row
// by ID, so reusing a snapshot token can never retarget an existing request.
func (api *Api) planSnapshot(ctx context.Context, allowed func() bool, snapshotID uint, req *FleetOperationCreateRequest, actor string, patch *fleetSnapshotPatch, hooks fleetSnapshotPlanHooks) (*FleetOperation, error) {
	tenant, err := fleetSnapshotPlanTenant(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.Kind != FleetKindConfigSet || req.OTAAssign != nil || req.FacetsSet != nil || len(req.DeviceTokens) != 0 ||
		snapshotID == 0 || req.Token == "" || len(req.Token) > 128 || req.Name == "" || len(req.Name) > 128 || actor == "" || len(actor) > 320 {
		return nil, fleetErr(FleetCodeInvalidRequest, "a request token, name, initiator, one snapshot and config.set are required")
	}
	// Resolve once, before opening the reservation transaction. Never wait for
	// user-management while holding either admission lock.
	limits, err := api.FleetCeiling.Resolve(ctx, tenant)
	if err != nil {
		return nil, err
	}
	safety, err := normalizeFleetSafetyWithLimit(req.Safety, limits.AttemptsPerSecond)
	if err != nil {
		return nil, err
	}
	input := fleetSnapshotPlanRequest{
		V: 2, Tenant: tenant, SnapshotID: snapshotID, Name: req.Name, Actor: actor,
		Kind: req.Kind, Intent: req.ConfigSet, Patch: patch, Safety: safety,
	}
	intentJSON, err := input.normalizeIntent()
	if err != nil {
		return nil, err
	}
	digest, err := ledger.Digest(input)
	if err != nil {
		return nil, err
	}
	plan := fleetSnapshotCopy{fleetSnapshotPlanRequest: input}
	if plan.needsAssignment() {
		// Reject invalid cohorts before spending quota or consuming the token.
		// A sealed replay must work even after the snapshot has been purged.
		existing, err := api.fleetOperationByToken(ctx, req.Token)
		if err != nil {
			return nil, err
		}
		if existing == nil {
			db := api.RDB.DB(ctx)
			snap, _, err := fleetSnapshotForReservation(db, snapshotID, limits)
			if err != nil {
				return nil, err
			}
			if err := plan.assign(db, snap.DeviceCount); err != nil {
				return nil, err
			}
		}
	}
	op, err := api.reserveFleetSnapshotPlan(ctx, req.Token, input, intentJSON, digest, limits, allowed)
	if err != nil {
		return nil, err
	}
	if op.Dispatch == FleetDispatchPlanning && op.PlanningSpec.Valid && plan.needsAssignment() {
		if err := plan.assign(api.RDB.DB(ctx), op.TargetCount); err != nil {
			return nil, err
		}
	}
	for op.Dispatch == FleetDispatchPlanning {
		if !allowed() {
			return nil, errSnapshotInactive
		}
		next, copied, err := api.fleetSnapshotPlanStep(ctx, tenant, op.ID, &plan, hooks.beforeCommit)
		if errors.Is(err, errFleetSnapshotPlanExpired) {
			// If the clock crossed expiry after writes, that transaction rolled
			// back. Clear the previous committed prefix under a fresh fence.
			if cleanupErr := api.expireFleetSnapshotPlan(ctx, op.ID); cleanupErr != nil {
				return nil, cleanupErr
			}
		}
		if err != nil {
			return nil, err
		}
		op = next
		if copied && hooks.afterCommit != nil {
			if err := hooks.afterCommit(); err != nil {
				return nil, err
			}
		}
	}
	if op.Dispatch != FleetDispatchReady {
		return nil, errFleetSnapshotPlanExpired
	}
	if err := fleetSnapshotPlanStillLive(api.RDB.DB(ctx), op.ExpiresAt.Time); err != nil {
		return nil, err
	}
	return op, nil
}

func fleetSnapshotPlanTenant(ctx context.Context) (string, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || fleetSnapshotIsScoped(ctx) {
		return "", fleetErr(FleetCodeSnapshotNotFound, "snapshot planning requires a tenant-wide context")
	}
	return tenant, nil
}

func (api *Api) reserveFleetSnapshotPlan(ctx context.Context, token string, input fleetSnapshotPlanRequest, intent, digest string, limits governance.FleetCeilings, allowed func() bool) (*FleetOperation, error) {
	spec, err := ledger.Canonical(input)
	if err != nil {
		return nil, err
	}
	var op FleetOperation
	db := api.RDB.DB(ctx)
	err = api.snapshotWriteTx(db, api.snapshotSource() != nil, func(tx *gorm.DB) error {
		if err := fleetSetLockTimeout(tx, fleetAdmissionLockTimeout); err != nil {
			return err
		}
		if err := fleetLockAdmission(tx, input.Tenant); err != nil {
			return err
		}
		if allowed == nil || !allowed() {
			return errSnapshotInactive
		}
		// This recheck and the reservation write use the connection that holds
		// both locks. A racing request may have spent the capacity already.
		err := tx.Where("token = ?", token).First(&op).Error
		if err == nil {
			if op.RequestDigest != digest || op.ContractVersion != input.contractVersion() {
				return fleetErr(FleetCodeConflict, "operation token %q is already used by a different request", token)
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		snap, now, err := fleetSnapshotForReservation(tx, input.SnapshotID, limits)
		if err != nil {
			return err
		}
		if err := api.fleetAdmit(ctx, tx, int(snap.DeviceCount), &limits); err != nil {
			return err
		}
		var required sql.NullBool
		if input.Patch != nil {
			active, err := api.attributeActivation(tx, api.RDB.EvidencePlacementOf(tx.Statement.Context))
			if err != nil {
				return err
			}
			required = sql.NullBool{Bool: active.Mode == control.ModeEnforce, Valid: true}
		}
		s := input.Safety
		op = FleetOperation{
			Token: token, Name: input.Name, Kind: input.Kind, Dispatch: FleetDispatchPlanning, Evidence: FleetEvidenceOpen,
			RequestDigest: digest, Intent: intent, ContractVersion: input.contractVersion(),
			ClaimsRequired: required,
			DriverProtocol: int32(fleetRequiredProtocol(input.Kind, fleetTargetKindSnapshot)),
			TargetKind:     fleetTargetKindSnapshot, TargetCount: snap.DeviceCount,
			SnapshotId:     sql.NullInt64{Int64: int64(snap.ID), Valid: true},
			PlanningCursor: sql.NullInt32{Valid: true}, PlanningCopied: sql.NullInt32{Valid: true},
			PlanningDigest:    sql.NullString{String: digest, Valid: true},
			PlanningSpec:      sql.NullString{String: string(spec), Valid: true},
			MaxPostsPerSecond: int32(*s.MaxPostsPerSecond), EffPostsPerSecond: int32(*s.MaxPostsPerSecond),
			FailureThreshold: nullInt32(s.FailureThreshold), EffFailureThreshold: nullInt32(s.FailureThreshold),
			AmbiguityThreshold: nullInt32(s.AmbiguityThreshold), EffAmbiguityThreshold: nullInt32(s.AmbiguityThreshold),
			SettleDeadlineS: int32(s.SettleDeadlineSeconds), Initiator: input.Actor,
			CreatedBy: sql.NullString{String: input.Actor, Valid: true},
			ExpiresAt: sql.NullTime{Time: minFleetPlanExpiry(snap.ExpiresAt, now.Add(ledger.PlanningAbandonedAfter)), Valid: true},
		}
		if err := tx.Create(&op).Error; err != nil {
			return err
		}
		// Only a fresh reservation may choose the format. Replays above
		// keep it across census withdrawal and changes to the opt-in.
		if api.stripeNewPlans && fleetSnapshotV2(&op) && api.snapshotScale.activated() {
			// The lease may be a census period old. A predecessor cannot read
			// stripes, so look once more here, under the admission locks and as
			// late as possible, and refuse the reservation rather than guess.
			if !api.snapshotScale.confirm(tx.Statement.Context) {
				return errSnapshotInactive
			}
			if err := tx.Create(&FleetOperationFormat{TenantId: op.TenantId, OperationId: int64(op.ID)}).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(&FleetOperationRuntime{OperationId: int64(op.ID)}).Error; err != nil {
			return err
		}
		return fleetSnapshotPlanStillLive(tx, op.ExpiresAt.Time)
	}, attributeActivationTx(db, attributeClaimsEnabled && input.Patch != nil)...)
	if rdb.IsLockNotAvailable(err) {
		return nil, fleetErr(FleetCodeAdmissionBusy, "fleet operation admission is busy; retry")
	}
	if err != nil {
		return nil, err
	}
	return &op, nil
}

// Validate before projecting tokens and again under the admission locks.
func fleetSnapshotForReservation(db *gorm.DB, id uint, limits governance.FleetCeilings) (*FleetTargetSnapshot, time.Time, error) {
	snap, err := fleetSnapshotForPlan(db, id)
	if err != nil {
		return nil, time.Time{}, err
	}
	now, err := fleetDBNow(db)
	if err != nil {
		return nil, now, err
	}
	if snap == nil || !snap.ExpiresAt.After(now) {
		return nil, now, errFleetSnapshotPlanExpired
	}
	if !snap.Complete() {
		return nil, now, fleetErr(FleetCodeSnapshotIncomplete, "the snapshot walk has not completed")
	}
	if cap := min(fleetSnapshotPlanCap, limits.TargetsPerOperation); int(snap.DeviceCount) > cap {
		return nil, now, fleetErr(FleetCodeOperationTooLarge, "snapshot planning is limited to %d members", cap)
	}
	if snap.DeviceCount <= 0 {
		return nil, now, fleetErr(FleetCodeInvalidRequest, "the snapshot must contain at least one member")
	}
	return snap, now, nil
}

func minFleetPlanExpiry(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// The snapshot sweeper and expiry writer take FOR UPDATE on this row. Keep
// their changes outside the transaction that reads or verifies these members.
func fleetSnapshotForPlan(tx *gorm.DB, id uint) (*FleetTargetSnapshot, error) {
	var snap FleetTargetSnapshot
	err := tx.Clauses(clause.Locking{Strength: "SHARE"}).First(&snap, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &snap, nil
}

type fleetSnapshotPlanMember struct {
	Ordinal     int32  `json:"ordinal"`
	DeviceID    int64  `json:"deviceId"`
	Incarnation int64  `json:"incarnation"`
	Token       string `json:"token"`
	Wave        *int32 `json:"wave,omitempty"`
}

func fleetSnapshotPlanMembers(tx *gorm.DB, snapshotID uint, after, want int32, limit int) ([]fleetSnapshotPlanMember, error) {
	var rows []fleetSnapshotPlanMember
	query := tx.Model(&FleetTargetSnapshotMember{}).
		Select("ordinal, device_id, device_incarnation AS incarnation, device_token AS token").
		Where("snapshot_id = ?", snapshotID)
	if after > 0 {
		query = query.Where("ordinal > ?", after)
	}
	err := query.Order("ordinal").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	if int32(len(rows)) != want {
		return nil, fleetErr(FleetCodeSnapshotIncomplete, "snapshot membership does not match its recorded count")
	}
	for i, row := range rows {
		if row.Ordinal != after+int32(i)+1 || row.DeviceID <= 0 || row.Incarnation <= 0 || row.Token == "" {
			return nil, fleetErr(FleetCodeSnapshotIncomplete, "snapshot membership has an invalid ordinal or device identity")
		}
	}
	return rows, nil
}

// Checkpoint format is independent of the intent contract. A NULL planning_spec
// identifies the original 32-member hash chain (including its short last frame).
// New plans chain one identity at a time so any transaction boundary is resumable.
func fleetSnapshotPlanContribution(op *FleetOperation, seed string, members []fleetSnapshotPlanMember) (string, error) {
	frame := 1
	if !op.PlanningSpec.Valid {
		frame = fleetSnapshotV1Frame
	}
	for group := range slices.Chunk(members, frame) {
		var err error
		seed, err = ledger.Digest(struct {
			Previous string                    `json:"previous"`
			Members  []fleetSnapshotPlanMember `json:"members"`
		}{seed, group})
		if err != nil {
			return "", err
		}
	}
	return seed, nil
}

func fleetSnapshotPlanStillLive(tx *gorm.DB, deadline time.Time) error {
	now, err := fleetDBNow(tx)
	if err != nil {
		return err
	}
	if !deadline.After(now) {
		return errFleetSnapshotPlanExpired
	}
	return nil
}

// A nil input performs expiry only. Both paths re-read the DB clock and the
// durable checkpoint after the fence. Each transaction copies, verifies or
// deletes at most one range. The final range commits its state transition too.
func (api *Api) fleetSnapshotPlanStep(ctx context.Context, tenant string, opID uint, input *fleetSnapshotCopy, beforeCommit func(*gorm.DB) error) (*FleetOperation, bool, error) {
	var op FleetOperation
	copied := false
	// Deletes and reads pass the tenant's erasure fence, so without this check a page
	// of a purged tenant's plan would take its locks, delete, and only then be refused
	// at its first update, again on every pass and in the purge's way each time.
	//
	// Not on tx: a transaction remembers a clear answer, and its first write would reuse
	// it. A purge can plant the fence after this read and delete the header while the page
	// holds the snapshot, so that write must read the fence again and be refused.
	if err := rdb.ReadFenceIfEnforced(ctx, api.RDB.DB(ctx), tenant); err != nil {
		return nil, false, err
	}
	guarded := input != nil && api.snapshotSource() != nil
	err := api.snapshotWriteTx(api.RDB.DB(ctx), guarded, func(tx *gorm.DB) error {
		if err := fleetSetLockTimeout(tx, fleetAdmissionLockTimeout); err != nil {
			return err
		}
		if err := fleetFence(tx, fleetOpKey(tenant, opID), false, "CREATE"); err != nil {
			return err
		}
		if guarded && !api.snapshotActivated() {
			return errSnapshotInactive
		}
		// Not FOR UPDATE: a v1.17 tenant purge deletes lines before headers and
		// takes no fence. The fence held here excludes every other header writer.
		if err := tx.First(&op, opID).Error; err != nil {
			return err
		}
		if !fleetIsSnapshotPlan(&op) {
			return fleetErr(FleetCodeConflict, "the operation is not a snapshot plan")
		}
		if op.Dispatch != FleetDispatchPlanning && op.Dispatch != FleetDispatchReady {
			return nil
		}
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		var runtime FleetOperationRuntime
		if err := tx.Where("operation_id = ?", op.ID).First(&runtime).Error; err != nil {
			return err
		}
		if runtime.CleanupPending {
			return fleetDropSnapshotPlan(tx, &op, now, op.PauseReason)
		}
		if op.TargetKind == fleetTargetKindSnapshotCleanup {
			return fleetErr(FleetCodeConflict, "missing snapshot cleanup checkpoint")
		}
		if op.Dispatch == FleetDispatchReady {
			if input == nil && op.ExpiresAt.Valid && !op.ExpiresAt.Time.After(now) {
				return fleetDropSnapshotPlan(tx, &op, now, FleetAbortExpiredUnstarted)
			}
			return nil
		}
		// A drop reads no members, so an expired plan leaves its snapshot alone. A v1.17
		// purge deletes lines and accounting before the snapshot: holding the snapshot
		// here while waiting for any of those rows would close a cycle with it.
		if !op.ExpiresAt.Valid || !op.ExpiresAt.Time.After(now) {
			return fleetDropSnapshotPlan(tx, &op, now, FleetAbortPlanningDropped)
		}
		snap, err := fleetSnapshotForPlan(tx, uint(op.SnapshotId.Int64))
		if err != nil {
			return err
		}
		if snap == nil || !snap.ExpiresAt.After(now) {
			return fleetDropSnapshotPlan(tx, &op, now, FleetAbortPlanningDropped)
		}
		if input == nil {
			return nil
		}
		if !snap.Complete() || snap.DeviceCount != op.TargetCount || !op.PlanningCursor.Valid || !op.PlanningCopied.Valid ||
			!op.PlanningDigest.Valid || op.PlanningCursor.Int32 != op.PlanningCopied.Int32 || op.PlanningCopied.Int32 < 0 ||
			op.PlanningCopied.Int32 > op.TargetCount || op.TargetCount <= 0 || op.TargetCount > fleetSnapshotPlanCap ||
			(op.PlanningCopied.Int32 == 0 && op.PlanningDigest.String != op.RequestDigest) {
			return fleetErr(FleetCodeSnapshotIncomplete, "the snapshot plan checkpoint does not reconcile")
		}
		if op.PlanningSpec.Valid {
			spec, err := ledger.Canonical(input.fleetSnapshotPlanRequest)
			if err != nil || string(spec) != op.PlanningSpec.String {
				return fleetErr(FleetCodeConflict, "the snapshot planning input has changed")
			}
		} else if op.TargetCount > fleetSnapshotLegacyCap ||
			(op.PlanningCopied.Int32 != op.TargetCount && op.PlanningCopied.Int32%fleetSnapshotV1Frame != 0) {
			return fleetErr(FleetCodeSnapshotIncomplete, "invalid legacy snapshot checkpoint")
		}
		deadline := minFleetPlanExpiry(op.ExpiresAt.Time, snap.ExpiresAt)
		upgraded, err := input.upgradeWavePage(tx, &op, &runtime)
		if err != nil {
			return err
		}
		if upgraded {
			// Resume copying or start verification under a fresh fence.
			return fleetSnapshotPlanStillLive(tx, deadline)
		}
		if op.PlanningCopied.Int32 == op.TargetCount {
			if err := fleetSealSnapshotPlan(tx, &op, input, snap, &runtime, now); err != nil {
				return err
			}
		} else {
			if err := fleetCopySnapshotPlanChunk(tx, &op, input); err != nil {
				return err
			}
			copied = true
			if beforeCommit != nil {
				if err := beforeCommit(tx); err != nil {
					return err
				}
			}
		}
		if err := tx.First(&op, opID).Error; err != nil {
			return err
		}
		return fleetSnapshotPlanStillLive(tx, deadline)
	})
	return &op, copied, err
}

func fleetCopySnapshotPlanChunk(tx *gorm.DB, op *FleetOperation, input *fleetSnapshotCopy) error {
	after := op.PlanningCursor.Int32
	count := min(op.TargetCount-after, fleetSnapshotPlanChunk)
	if !op.PlanningSpec.Valid {
		count = min(op.TargetCount-after, fleetSnapshotV1Frame)
	}
	members, err := fleetSnapshotPlanMembers(tx, uint(op.SnapshotId.Int64), after, count, int(count))
	if err != nil {
		return err
	}
	if after == 0 && op.PlanningSpec.Valid {
		if err := input.createWaves(tx, op); err != nil {
			return err
		}
	}
	if err := input.attribute(op, members); err != nil {
		return err
	}
	lines := make([]FleetOperationLine, len(members))
	for i, member := range members {
		lines[i] = FleetOperationLine{
			OperationId: int64(op.ID), Ordinal: member.Ordinal, Posting: FleetPostingPlanned,
			TargetId: sql.NullInt64{Int64: member.DeviceID, Valid: true}, TargetKey: member.Token,
			TargetIncarnation: sql.NullInt64{Int64: member.Incarnation, Valid: true},
		}
		if member.Wave != nil {
			lines[i].WaveNo = sql.NullInt32{Int32: *member.Wave, Valid: true}
		}
	}
	contribution, err := fleetSnapshotPlanContribution(op, op.PlanningDigest.String, members)
	if err != nil {
		return err
	}
	if err := fleetUpdateSnapshotPlan(tx, op.ID, map[string]any{
		"planning_cursor": after + count, "planning_copied": op.PlanningCopied.Int32 + count, "planning_digest": contribution,
	}); err != nil {
		return err
	}
	// Keep the statement below the bind limit even as the line model grows.
	tx = tx.Select("tenant_id", "operation_id", "ordinal", "posting", "target_id", "target_key", "target_incarnation", "wave_no")
	return tx.Create(&lines).Error
}

func fleetUpdateSnapshotPlan(tx *gorm.DB, id uint, values map[string]any) error {
	return fleetUpdateSnapshotPlanFrom(tx, id, FleetDispatchPlanning, values)
}

// fleetUpdateSnapshotPlanFrom is the compare-and-set every planner write goes through: it
// changes the row only while it is still in the dispatch state the caller read under the fence.
func fleetUpdateSnapshotPlanFrom(tx *gorm.DB, id uint, from string, values map[string]any) error {
	r := tx.Model(&FleetOperation{ID: id}).Where("dispatch = ?", from).Updates(values)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return fleetErr(FleetCodeConflict, "the snapshot plan left %s", from)
	}
	return nil
}

// The ordinal index supplies the next page. Include a sentinel on the last
// page so extra rows cannot be hidden just beyond the declared count.
func fleetSnapshotPlanCopyDigest(tx *gorm.DB, op *FleetOperation, after int32, seed string) (string, error) {
	n := min(fleetSnapshotPlanChunk, op.TargetCount-after)
	q := tx.Select("ordinal", "target_id", "target_incarnation", "target_key", "wave_no", "posting", "redacted_at", "refused_at_plan").
		Where("operation_id = ?", op.ID)
	if after > 0 {
		q = q.Where("ordinal > ?", after)
	}
	var lines []FleetOperationLine
	if err := q.Order("ordinal").Limit(int(n) + 1).Find(&lines).Error; err != nil {
		return "", err
	}
	if len(lines) < int(n) || (after+n == op.TargetCount && len(lines) != int(n)) {
		return "", fleetErr(FleetCodeSnapshotIncomplete, "the durable copy count does not match the snapshot")
	}
	durable := make([]fleetSnapshotPlanMember, n)
	for i, line := range lines[:n] {
		if line.Ordinal != after+int32(i)+1 || !line.TargetId.Valid || !line.TargetIncarnation.Valid ||
			line.Posting != FleetPostingPlanned || line.RedactedAt.Valid || line.RefusedAtPlan {
			return "", fleetErr(FleetCodeSnapshotIncomplete, "the durable copy has a missing ordinal, identity, or ineligible line")
		}
		durable[i] = fleetSnapshotPlanMember{Ordinal: line.Ordinal, DeviceID: line.TargetId.Int64,
			Incarnation: line.TargetIncarnation.Int64, Token: line.TargetKey}
		if line.WaveNo.Valid {
			durable[i].Wave = &line.WaveNo.Int32
		}
	}
	return fleetSnapshotPlanContribution(op, seed, durable)
}

// Zero is unarmed (including all old writers). The first verification page
// arms generation one. Every subsequent line mutation advances it, even an
// identity-only change or old-pod erasure. Hold the counter through commit
// without taking any line locks: erasure locks lines before counters.
func fleetSnapshotGeneration(tx *gorm.DB, id uint, arm bool) error {
	if arm {
		r := tx.Model(&FleetOperationCounter{}).Where("operation_id = ? AND plan_generation = 0", id).
			Update("plan_generation", 1)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return fleetErr(FleetCodeSnapshotIncomplete, "invalid initial verification generation")
		}
	}
	var counter FleetOperationCounter
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("operation_id = ?", id).First(&counter).Error; err != nil {
		return err
	}
	if counter.PlanGeneration != 1 {
		return fleetErr(FleetCodeSnapshotIncomplete, "snapshot changed during verification")
	}
	return nil
}

func fleetSealSnapshotPlan(tx *gorm.DB, op *FleetOperation, plan *fleetSnapshotCopy, snap *FleetTargetSnapshot, runtime *FleetOperationRuntime, now time.Time) error {
	input := plan.fleetSnapshotPlanRequest
	after, seed := runtime.VerifiedCursor.Int32, runtime.VerifiedDigest.String
	if !runtime.VerifiedCursor.Valid && !runtime.VerifiedDigest.Valid {
		seed = op.RequestDigest
	} else if !runtime.VerifiedCursor.Valid || !runtime.VerifiedDigest.Valid || seed == "" ||
		after <= 0 || after >= op.TargetCount || after%fleetSnapshotPlanChunk != 0 {
		return fleetErr(FleetCodeSnapshotIncomplete, "invalid verification checkpoint")
	}
	if err := fleetSnapshotGeneration(tx, op.ID, after == 0); err != nil {
		return err
	}
	n := min(op.TargetCount-after, fleetSnapshotPlanChunk)
	limit := int(n)
	if after+n == op.TargetCount {
		limit++
	}
	source, err := fleetSnapshotPlanMembers(tx, snap.ID, after, n, limit)
	if err != nil {
		return err
	}
	if err := plan.attribute(op, source); err != nil {
		return err
	}
	sourceDigest, err := fleetSnapshotPlanContribution(op, seed, source)
	if err != nil {
		return err
	}
	durableDigest, err := fleetSnapshotPlanCopyDigest(tx, op, after, seed)
	if err != nil {
		return err
	}
	if sourceDigest != durableDigest || (after+n == op.TargetCount && sourceDigest != op.PlanningDigest.String) {
		return fleetErr(FleetCodeSnapshotIncomplete, "the source, durable copy and checkpoint digests disagree")
	}
	if err := tx.Model(runtime).Updates(map[string]any{"verified_cursor": after + n, "verified_digest": sourceDigest}).Error; err != nil {
		return err
	}
	if after+n < op.TargetCount {
		return nil
	}
	intent, err := input.normalizeIntent()
	if err != nil || intent != op.Intent {
		return fleetErr(FleetCodeSnapshotIncomplete, "snapshot intent changed")
	}
	sizes := plan.sizes(op)
	if err := fleetCheckSnapshotWaves(tx, op, sizes); err != nil {
		return err
	}
	expiry := sql.NullTime{Time: now.Add(ledger.ReadyExpiry).UTC(), Valid: true}
	body := fleetSnapshotReview{
		fleetSnapshotPlanRequest: input,
		OperationID:              op.ID,
		Token:                    op.Token,
		SnapshotToken:            snap.Token,
		GroupToken:               snap.GroupToken,
		CaptureStartedAt:         snap.CreatedAt.UTC(),
		CaptureCompletedAt:       snap.CompletedAt.Time.UTC(),
		SnapshotExpiresAt:        snap.ExpiresAt.UTC(),
		ReviewExpiresAt:          expiry.Time,
		PlanDigest:               sourceDigest,
		Count:                    op.TargetCount,
		WaveSizes:                sizes,
		Approval:                 ledger.Approval{Kind: FleetApprovalHumanDirect, PolicyVersion: 1},
	}
	if snap.GroupVersion.Valid {
		body.GroupVersion = &snap.GroupVersion.Int32
	}
	canonical, err := ledger.Canonical(body)
	if err != nil {
		return err
	}
	digest, err := ledger.Digest(body)
	if err != nil {
		return err
	}
	if err := tx.Create(&FleetOperationContract{
		OperationId: int64(op.ID), Version: op.ContractVersion, Digest: digest, Body: string(canonical),
		ApprovalKind: FleetApprovalHumanDirect, PolicyVersion: 1, ProposedBy: input.Actor, ExpiresAt: expiry,
	}).Error; err != nil {
		return err
	}
	if err := tx.Create(&FleetOperationEvent{
		OperationId: int64(op.ID), At: now, Kind: fleetEventCreate, Actor: op.CreatedBy,
		ContractVersion: sql.NullInt32{Int32: op.ContractVersion, Valid: true},
	}).Error; err != nil {
		return err
	}
	return fleetUpdateSnapshotPlan(tx, op.ID, map[string]any{
		"dispatch": FleetDispatchReady, "plan_digest": sourceDigest, "contract_digest": digest,
		"expires_at": expiry, "state_changed_at": now, "state_changed_by": input.Actor,
	})
}

// fleetSnapshotPlanExpiryCandidates are the protocol-2 snapshot plans whose deadline has
// passed: an abandoned PLANNING copy (a crash after the reservation or a chunk commit) or a
// sealed READY plan nobody can start. The device-list expiry sweep never selects them.
// This one recovers their charge through the planner's own fenced
// step. expires_at is the earlier of the snapshot's expiry and the planning deadline.
func fleetSnapshotPlanExpiryCandidates(db *gorm.DB, now time.Time) *gorm.DB {
	return db.Where(fleetSnapshotPlanSQL+" AND dispatch IN ? AND expires_at IS NOT NULL AND expires_at <= ?",
		[]string{FleetDispatchPlanning, FleetDispatchReady}, now)
}

// expireFleetSnapshotPlans drops at most limit due snapshot plans of the context's tenant. It
// returns how many it dropped; an operation that changed under its fence is skipped.
func (api *Api) expireFleetSnapshotPlans(ctx context.Context, now time.Time, limit int) (int, error) {
	tenant, err := fleetSnapshotPlanTenant(ctx)
	if err != nil {
		return 0, err
	}
	var due []FleetOperation
	if err := fleetSnapshotPlanExpiryCandidates(api.RDB.DB(ctx), now).Order("id").Limit(limit).Find(&due).Error; err != nil {
		return 0, err
	}
	dropped := 0
	var lastErr error
	// Give every selected plan one turn before revisiting partial drops.
	// Bound extra work by both the tenant's page budget and its share of
	// the worker timeout. Each page still releases its fence and commits.
	until := time.Now().Add(fleetExpiryPassTimeout / fleetExpiryTenantsPerPass)
	first := len(due)
	for i := 0; i < len(due) && i < limit; i++ {
		if i >= first && time.Now().After(until) {
			break
		}
		d := due[i]
		op, _, err := api.fleetSnapshotPlanStep(ctx, tenant, d.ID, nil, nil)
		if errors.Is(err, rdb.ErrTenantPurged) {
			return dropped, nil // the purge erases the rest
		}
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return dropped, ctxErr
			}
			lastErr = err
			continue
		}
		if op.Dispatch == FleetDispatchAborted {
			dropped++
		} else if op.TargetKind == fleetTargetKindSnapshotCleanup {
			due = append(due, d)
		}
	}
	return dropped, lastErr
}

func (api *Api) expireFleetSnapshotPlan(ctx context.Context, id uint) error {
	tenant, err := fleetSnapshotPlanTenant(ctx)
	if err != nil {
		return err
	}
	_, _, err = api.fleetSnapshotPlanStep(ctx, tenant, id, nil, nil)
	return err
}

func fleetDropSnapshotPlan(tx *gorm.DB, op *FleetOperation, now time.Time, reason string) error {
	// Keep line lock order consistent with foreground erasure. The extra ID
	// distinguishes a full final page from a prefix without counting all rows.
	//
	// The locks are not waited for: whoever holds a line may be a purge on its way to a
	// row this transaction holds. Giving the page up releases everything, and the next
	// pass tries again.
	var ids []uint
	err := tx.Model(&FleetOperationLine{}).Where("operation_id = ?", op.ID).Order("id").
		Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).
		Limit(fleetSnapshotPlanChunk+1).Pluck("id", &ids).Error
	if rdb.IsLockNotAvailable(err) {
		return fleetErr(FleetCodeAdmissionBusy, "the snapshot plan's lines are in use; retry")
	}
	if err != nil {
		return err
	}
	more := len(ids) > fleetSnapshotPlanChunk
	if more {
		ids = ids[:fleetSnapshotPlanChunk]
	}
	if len(ids) > 0 {
		deleted := tx.Where("operation_id = ? AND id IN ?", op.ID, ids).Delete(&FleetOperationLine{})
		if deleted.Error != nil {
			return deleted.Error
		}
		if deleted.RowsAffected != int64(len(ids)) {
			return fleetErr(FleetCodeConflict, "the snapshot planner could not remove its partial copy")
		}
	}
	if err := tx.Model(&FleetOperationRuntime{}).Where("operation_id = ?", op.ID).Updates(map[string]any{
		"cleanup_pending": more, "verified_cursor": nil, "verified_digest": nil,
	}).Error; err != nil {
		return err
	}
	if more {
		// Swap READY's actual lines for a full PLANNING reservation in the
		// first delete transaction. Old admission queries see the same charge.
		if err := fleetUpdateSnapshotPlanFrom(tx, op.ID, op.Dispatch, map[string]any{
			"dispatch": FleetDispatchPlanning, "pause_reason": reason,
			"target_kind": fleetTargetKindSnapshotCleanup, "expires_at": now,
		}); err != nil {
			return err
		}
		return tx.First(op, op.ID).Error
	}
	if err := tx.Where("operation_id = ?", op.ID).Delete(&FleetOperationStripe{}).Error; err != nil {
		return err
	}
	if err := tx.Where("operation_id = ?", op.ID).Delete(&FleetOperationWave{}).Error; err != nil {
		return err
	}
	if err := tx.Create(&FleetOperationEvent{OperationId: int64(op.ID), At: now,
		Kind: fleetEventExpire, Reason: reason}).Error; err != nil {
		return err
	}
	if err := fleetUpdateSnapshotPlanFrom(tx, op.ID, op.Dispatch, map[string]any{
		"dispatch": FleetDispatchAborted, "evidence": string(ledger.EvidenceClosed), "pause_reason": reason,
		"target_kind": fleetTargetKindSnapshot, "closed_at": now,
		"lines_purged_at": now, "state_changed_at": now,
		"planning_cursor": nil, "planning_copied": nil, "planning_digest": nil,
	}); err != nil {
		return err
	}
	return tx.First(op, op.ID).Error
}

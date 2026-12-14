// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/ledger"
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

// planFleetSnapshot is a test-invoked planner. Its input names the frozen row
// by ID, so reusing a snapshot token can never retarget an existing request.
func (api *Api) planFleetSnapshot(ctx context.Context, snapshotID uint, req *FleetOperationCreateRequest, actor string, patch *fleetSnapshotPatch, hooks fleetSnapshotPlanHooks) (*FleetOperation, error) {
	tenant, err := fleetSnapshotPlanTenant(ctx)
	if err != nil {
		return nil, err
	}
	if req == nil || req.Kind != FleetKindConfigSet || req.FacetsSet != nil || len(req.DeviceTokens) != 0 ||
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
	op, err := api.reserveFleetSnapshotPlan(ctx, req.Token, input, intentJSON, digest, limits)
	if err != nil {
		return nil, err
	}
	for op.Dispatch == FleetDispatchPlanning {
		next, copied, err := api.fleetSnapshotPlanStep(ctx, tenant, op.ID, &input, hooks.beforeCommit)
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

func (api *Api) reserveFleetSnapshotPlan(ctx context.Context, token string, input fleetSnapshotPlanRequest, intent, digest string, limits governance.FleetCeilings) (*FleetOperation, error) {
	spec, err := ledger.Canonical(input)
	if err != nil {
		return nil, err
	}
	var op FleetOperation
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := fleetSetLockTimeout(tx, fleetAdmissionLockTimeout); err != nil {
			return err
		}
		if err := fleetLockAdmission(tx, input.Tenant); err != nil {
			return err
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
		snap, err := fleetSnapshotForPlan(tx, input.SnapshotID)
		if err != nil {
			return err
		}
		now, err := fleetDBNow(tx)
		if err != nil {
			return err
		}
		if snap == nil || !snap.ExpiresAt.After(now) {
			return errFleetSnapshotPlanExpired
		}
		if !snap.Complete() {
			return fleetErr(FleetCodeSnapshotIncomplete, "the snapshot walk has not completed")
		}
		if cap := min(fleetSnapshotPlanCap, limits.TargetsPerOperation); int(snap.DeviceCount) > cap {
			return fleetErr(FleetCodeOperationTooLarge, "snapshot planning is limited to %d members", cap)
		}
		if snap.DeviceCount <= 0 {
			return fleetErr(FleetCodeInvalidRequest, "the snapshot must contain at least one member")
		}
		// Reserve the header count alone. Only the fenced copy reads members,
		// after both admission locks have been released.
		if err := api.fleetAdmit(ctx, tx, int(snap.DeviceCount), &limits); err != nil {
			return err
		}
		s := input.Safety
		op = FleetOperation{
			Token: token, Name: input.Name, Kind: input.Kind, Dispatch: FleetDispatchPlanning, Evidence: FleetEvidenceOpen,
			RequestDigest: digest, Intent: intent, ContractVersion: input.contractVersion(),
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
		if err := tx.Create(&FleetOperationRuntime{OperationId: int64(op.ID)}).Error; err != nil {
			return err
		}
		return fleetSnapshotPlanStillLive(tx, op.ExpiresAt.Time)
	})
	if lockTimedOut(err) {
		return nil, fleetErr(FleetCodeAdmissionBusy, "fleet operation admission is busy; retry")
	}
	if err != nil {
		return nil, err
	}
	return &op, nil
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
// durable checkpoint after the fence. Each transaction can commit one range,
// seal the whole copy, or delete the whole bounded prefix and release its charge.
func (api *Api) fleetSnapshotPlanStep(ctx context.Context, tenant string, opID uint, input *fleetSnapshotPlanRequest, beforeCommit func(*gorm.DB) error) (*FleetOperation, bool, error) {
	var op FleetOperation
	copied := false
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := fleetSetLockTimeout(tx, fleetAdmissionLockTimeout); err != nil {
			return err
		}
		if err := fleetFence(tx, fleetOpKey(tenant, opID), false, "CREATE"); err != nil {
			return err
		}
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
		if op.Dispatch == FleetDispatchReady {
			// Snapshot execution is dormant, so a sealed plan only ever expires unstarted.
			// Dropping it releases its sealed lines' charge in the same fenced transaction.
			if input == nil && op.ExpiresAt.Valid && !op.ExpiresAt.Time.After(now) {
				return fleetDropSnapshotPlan(tx, &op, now, FleetAbortExpiredUnstarted)
			}
			return nil
		}
		snap, err := fleetSnapshotForPlan(tx, uint(op.SnapshotId.Int64))
		if err != nil {
			return err
		}
		if snap == nil || !op.ExpiresAt.Valid || !op.ExpiresAt.Time.After(now) || !snap.ExpiresAt.After(now) {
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
			spec, err := ledger.Canonical(input)
			if err != nil || string(spec) != op.PlanningSpec.String {
				return fleetErr(FleetCodeConflict, "the snapshot planning input has changed")
			}
		} else if op.TargetCount > fleetSnapshotLegacyCap ||
			(op.PlanningCopied.Int32 != op.TargetCount && op.PlanningCopied.Int32%fleetSnapshotV1Frame != 0) {
			return fleetErr(FleetCodeSnapshotIncomplete, "invalid legacy snapshot checkpoint")
		}
		deadline := minFleetPlanExpiry(op.ExpiresAt.Time, snap.ExpiresAt)
		if op.PlanningCopied.Int32 == op.TargetCount {
			if err := fleetSealSnapshotPlan(tx, &op, *input, snap, now); err != nil {
				return err
			}
		} else {
			if err := fleetCopySnapshotPlanChunk(tx, &op); err != nil {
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

func fleetCopySnapshotPlanChunk(tx *gorm.DB, op *FleetOperation) error {
	after := op.PlanningCursor.Int32
	count := min(op.TargetCount-after, fleetSnapshotPlanChunk)
	if !op.PlanningSpec.Valid {
		count = min(op.TargetCount-after, fleetSnapshotV1Frame)
	}
	members, err := fleetSnapshotPlanMembers(tx, uint(op.SnapshotId.Int64), after, count, int(count))
	if err != nil {
		return err
	}
	lines := make([]FleetOperationLine, len(members))
	for i, member := range members {
		lines[i] = FleetOperationLine{
			OperationId: int64(op.ID), Ordinal: member.Ordinal, Posting: FleetPostingPlanned,
			TargetId: sql.NullInt64{Int64: member.DeviceID, Valid: true}, TargetKey: member.Token,
			TargetIncarnation: sql.NullInt64{Int64: member.Incarnation, Valid: true},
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
	tx = tx.Select("tenant_id", "operation_id", "ordinal", "posting", "target_id", "target_key", "target_incarnation")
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

func fleetSnapshotPlanLines(tx *gorm.DB, id uint) ([]FleetOperationLine, error) {
	var lines []FleetOperationLine
	err := tx.Where("operation_id = ?", id).Scopes(fleetLineLockOrder).Limit(fleetSnapshotPlanCap + 1).Find(&lines).Error
	return lines, err
}

func fleetSnapshotPlanCopyDigest(tx *gorm.DB, op *FleetOperation) (string, error) {
	lines, err := fleetSnapshotPlanLines(tx, op.ID)
	if err != nil {
		return "", err
	}
	if len(lines) != int(op.TargetCount) {
		return "", fleetErr(FleetCodeSnapshotIncomplete, "the durable copy count does not match the snapshot")
	}
	slices.SortFunc(lines, func(a, b FleetOperationLine) int { return int(a.Ordinal) - int(b.Ordinal) })
	durable := make([]fleetSnapshotPlanMember, len(lines))
	for i, line := range lines {
		if line.Ordinal != int32(i+1) || !line.TargetId.Valid || !line.TargetIncarnation.Valid ||
			line.Posting != FleetPostingPlanned || line.RedactedAt.Valid || line.RefusedAtPlan {
			return "", fleetErr(FleetCodeSnapshotIncomplete, "the durable copy has a missing ordinal, identity, or ineligible line")
		}
		durable[i] = fleetSnapshotPlanMember{line.Ordinal, line.TargetId.Int64, line.TargetIncarnation.Int64, line.TargetKey}
	}
	return fleetSnapshotPlanContribution(op, op.RequestDigest, durable)
}

func fleetSealSnapshotPlan(tx *gorm.DB, op *FleetOperation, input fleetSnapshotPlanRequest, snap *FleetTargetSnapshot, now time.Time) error {
	source, err := fleetSnapshotPlanMembers(tx, snap.ID, 0, op.TargetCount, fleetSnapshotPlanCap+1)
	if err != nil {
		return err
	}
	sourceDigest, err := fleetSnapshotPlanContribution(op, op.RequestDigest, source)
	if err != nil {
		return err
	}
	durableDigest, err := fleetSnapshotPlanCopyDigest(tx, op)
	if err != nil {
		return err
	}
	if sourceDigest != durableDigest || sourceDigest != op.PlanningDigest.String {
		return fleetErr(FleetCodeSnapshotIncomplete, "the source, durable copy and checkpoint digests disagree")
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
	for _, d := range due {
		op, _, err := api.fleetSnapshotPlanStep(ctx, tenant, d.ID, nil, nil)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return dropped, ctxErr
			}
			lastErr = err
			continue
		}
		if op.Dispatch == FleetDispatchAborted {
			dropped++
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
	lines, err := fleetSnapshotPlanLines(tx, op.ID)
	if err != nil {
		return err
	}
	if len(lines) > fleetSnapshotPlanCap {
		return fleetErr(FleetCodeConflict, "the partial copy exceeds the snapshot planner's cleanup bound")
	}
	if len(lines) > 0 {
		ids := make([]uint, len(lines))
		for i, line := range lines {
			ids[i] = line.ID
		}
		// Keep the existing atomic drop, splitting only the SQL bind list.
		for batch := range slices.Chunk(ids, fleetSnapshotPlanChunk) {
			deleted := tx.Where("operation_id = ? AND id IN ?", op.ID, batch).Delete(&FleetOperationLine{})
			if deleted.Error != nil {
				return deleted.Error
			}
			if deleted.RowsAffected != int64(len(batch)) {
				return fleetErr(FleetCodeConflict, "the snapshot planner could not remove its full partial copy")
			}
		}
	}
	if err := tx.Create(&FleetOperationEvent{OperationId: int64(op.ID), At: now,
		Kind: fleetEventExpire, Reason: reason}).Error; err != nil {
		return err
	}
	if err := fleetUpdateSnapshotPlanFrom(tx, op.ID, op.Dispatch, map[string]any{
		"dispatch": FleetDispatchAborted, "evidence": string(ledger.EvidenceClosed), "pause_reason": reason,
		"closed_at": now, "lines_purged_at": now, "state_changed_at": now,
		"planning_cursor": nil, "planning_copied": nil, "planning_digest": nil,
	}); err != nil {
		return err
	}
	return tx.First(op, op.ID).Error
}

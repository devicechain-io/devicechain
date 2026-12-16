// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
)

// fleetSnapshotReview is the sealed, read-only review contract. The copied
// membership outlives the snapshot, so the capture facts travel with the seal.
type fleetSnapshotReview struct {
	fleetSnapshotPlanRequest
	OperationID        uint            `json:"operationId"`
	Token              string          `json:"token"`
	SnapshotToken      string          `json:"snapshotToken"`
	GroupToken         string          `json:"groupToken"`
	GroupVersion       *int32          `json:"groupVersion"`
	CaptureStartedAt   time.Time       `json:"captureStartedAt"`
	CaptureCompletedAt time.Time       `json:"captureCompletedAt"`
	SnapshotExpiresAt  time.Time       `json:"snapshotExpiresAt"`
	ReviewExpiresAt    time.Time       `json:"reviewExpiresAt"`
	PlanDigest         string          `json:"planDigest"`
	Count              int32           `json:"count"`
	WaveSizes          []int32         `json:"waveSizes,omitempty"`
	Refused            int32           `json:"refused"`
	Approval           ledger.Approval `json:"approval"`
}

var errFleetSnapshotReviewChanged = fleetErr(FleetCodeConflict, "the sealed snapshot plan changed or is unavailable for review")

// reviewFleetSnapshotPlan verifies the exact seal the reviewer selected under
// the same operation fence as expiry. Review writes no approval or effects.
func (api *Api) reviewFleetSnapshotPlan(ctx context.Context, opID uint, expectedDigest string) (*fleetSnapshotReview, error) {
	tenant, err := fleetSnapshotPlanTenant(ctx)
	if err != nil {
		return nil, err
	}
	if opID == 0 || expectedDigest == "" {
		return nil, errFleetSnapshotReviewChanged
	}
	// Keep the cursor local to a review. Each page rechecks the selected
	// seal under the fence, and no reviewer writes a shared checkpoint.
	var copiedDigest string
	for after := int32(0); ; after += fleetSnapshotPlanChunk {
		body, digest, err := api.reviewFleetSnapshotPage(ctx, tenant, opID, expectedDigest, after, copiedDigest)
		if err != nil {
			return nil, err
		}
		if after+fleetSnapshotPlanChunk >= body.Count {
			if digest != body.PlanDigest {
				return nil, errFleetSnapshotReviewChanged
			}
			return body, nil
		}
		copiedDigest = digest
	}
}

func (api *Api) reviewFleetSnapshotPage(ctx context.Context, tenant string, opID uint, expectedDigest string, after int32, seed string) (*fleetSnapshotReview, string, error) {
	var body fleetSnapshotReview
	var copiedDigest string
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := fleetSetLockTimeout(tx, fleetAdmissionLockTimeout); err != nil {
			return err
		}
		if err := fleetFence(tx, fleetOpKey(tenant, opID), true, "REVIEW"); err != nil {
			return err
		}
		var op FleetOperation
		if err := tx.First(&op, opID).Error; err != nil {
			return err
		}
		if op.Dispatch != FleetDispatchReady || !fleetIsSnapshotPlan(&op) ||
			op.ContractDigest != expectedDigest ||
			op.TargetCount <= 0 || op.TargetCount > fleetSnapshotPlanCap {
			return errFleetSnapshotReviewChanged
		}
		var contract FleetOperationContract
		if err := tx.Where("operation_id = ? AND version = ?", op.ID, op.ContractVersion).First(&contract).Error; err != nil {
			return err
		}
		if !op.ExpiresAt.Valid || !contract.ExpiresAt.Valid {
			return errFleetSnapshotReviewChanged
		}
		if err := fleetSnapshotPlanStillLive(tx, minFleetPlanExpiry(op.ExpiresAt.Time, contract.ExpiresAt.Time)); err != nil {
			return err
		}
		if contract.Digest != expectedDigest || contract.ApprovedAt.Valid || contract.ActivatedAt.Valid ||
			json.Unmarshal([]byte(contract.Body), &body) != nil {
			return errFleetSnapshotReviewChanged
		}
		intent, err := body.normalizeIntent()
		if err != nil || body.contractVersion() != op.ContractVersion || intent != op.Intent {
			return errFleetSnapshotReviewChanged
		}
		canonical, err := ledger.Canonical(body)
		if err != nil || string(canonical) != contract.Body || !body.matchesOperation(&op, &contract, tenant) {
			return errFleetSnapshotReviewChanged
		}
		digest, err := ledger.Digest(body)
		if err != nil || digest != expectedDigest {
			return errFleetSnapshotReviewChanged
		}
		if after == 0 {
			seed = op.RequestDigest
		}
		// The predecessor could record selectors without freezing them, or
		// seal multiple pages without arming a generation. Neither is safe
		// to review. Keep single-page, implicit legacy plans readable.
		if len(body.WaveSizes) == 0 {
			if body.Count > fleetSnapshotPlanChunk || body.Patch != nil && len(body.Patch.Waves) != 0 {
				return errFleetSnapshotReviewChanged
			}
		} else if err := fleetSnapshotGeneration(tx, op.ID, false); err != nil {
			return errFleetSnapshotReviewChanged
		}
		if err := fleetCheckSnapshotWaves(tx, &op, body.WaveSizes); err != nil {
			return err
		}
		copiedDigest, err = fleetSnapshotPlanCopyDigest(tx, &op, after, seed)
		if err != nil {
			return err
		}
		return fleetSnapshotPlanStillLive(tx, body.ReviewExpiresAt)
	})
	return &body, copiedDigest, err
}

// Recheck the sealed contract under the exclusive operation fence, after
// admission and before commit. Erasure between review and start invalidates
// the copy generation. After start only the signed limits are immutable.
func checkSnapshotApproval(tx *gorm.DB, op *FleetOperation, tenant string, start bool) error {
	if !op.ClaimsRequired.Valid || op.ReversalOf.Valid || op.SnapshotId.Int64 <= 0 {
		return errFleetSnapshotReviewChanged
	}
	if _, err := fleetPostingPatch(tx, op, tenant); err != nil {
		return err
	}
	if start {
		return fleetSnapshotGeneration(tx, op.ID, false)
	}
	return nil
}

func (b *fleetSnapshotReview) matchesOperation(op *FleetOperation, contract *FleetOperationContract, tenant string) bool {
	requestDigest, err := ledger.Digest(b.fleetSnapshotPlanRequest)
	return err == nil && requestDigest == op.RequestDigest && b.Tenant == tenant &&
		b.OperationID == op.ID && b.Token == op.Token && b.SnapshotID == uint(op.SnapshotId.Int64) &&
		b.Kind == FleetKindConfigSet && b.Kind == op.Kind && b.Name == op.Name && b.Actor == op.Initiator &&
		b.PlanDigest == op.PlanDigest && b.Count == op.TargetCount && b.Refused == 0 &&
		b.ReviewExpiresAt.Equal(op.ExpiresAt.Time) && b.ReviewExpiresAt.Equal(contract.ExpiresAt.Time) &&
		b.Approval.Kind == FleetApprovalHumanDirect && b.Approval.Kind == contract.ApprovalKind &&
		b.Approval.PolicyVersion == 1 && b.Approval.PolicyVersion == int64(contract.PolicyVersion) &&
		b.Safety.MaxPostsPerSecond != nil && *b.Safety.MaxPostsPerSecond == int64(op.MaxPostsPerSecond) &&
		op.MaxPostsPerSecond == op.EffPostsPerSecond && b.Safety.SettleDeadlineSeconds == int64(op.SettleDeadlineS) &&
		nullInt32(b.Safety.FailureThreshold) == op.FailureThreshold && op.FailureThreshold == op.EffFailureThreshold &&
		nullInt32(b.Safety.AmbiguityThreshold) == op.AmbiguityThreshold && op.AmbiguityThreshold == op.EffAmbiguityThreshold
}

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
	var body fleetSnapshotReview
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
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
		copiedDigest, err := fleetSnapshotPlanCopyDigest(tx, &op)
		if err != nil {
			return err
		}
		if copiedDigest != body.PlanDigest {
			return errFleetSnapshotReviewChanged
		}
		return fleetSnapshotPlanStillLive(tx, body.ReviewExpiresAt)
	})
	if err != nil {
		return nil, err
	}
	return &body, nil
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

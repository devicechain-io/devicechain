// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
)

// Called under the posting fence, including the refusal transaction.
func (api *Api) fleetCanPost(op *FleetOperation) bool {
	if op.TargetKind != fleetTargetKindSnapshot {
		return fleetOperationDrivable(op) || fleetHandedOver(op) && api.FleetHandoffActive(op.Kind)
	}
	caps := api.SnapshotCapabilities()
	return caps.CanStart(op.Kind) && fleetIsSnapshotPlan(op) && op.SnapshotId.Int64 > 0 &&
		op.ContractVersion == ledger.SnapshotPlanContractVersion && op.PlanningSpec.Valid &&
		op.ClaimsRequired.Valid && !op.ReversalOf.Valid && op.ActiveWave.Valid && op.ActiveWave.Int32 >= 0
}

// Check the approved seal, including the canonical restart input, without
// consulting the source snapshot (which can already have expired).
func fleetPostingPatch(tx *gorm.DB, op *FleetOperation, tenant string) (*fleetSnapshotPatch, error) {
	var contract FleetOperationContract
	if err := tx.Where("operation_id = ? AND version = ?", op.ID, op.ContractVersion).First(&contract).Error; err != nil {
		return nil, err
	}
	// Resume may tighten effective limits. Verify them separately before
	// comparing the immutable ceilings with the approved seal.
	header := *op
	if op.Dispatch != FleetDispatchReady {
		if !withinContract(op, op.EffPostsPerSecond, op.EffFailureThreshold, op.EffAmbiguityThreshold) {
			return nil, errFleetSnapshotReviewChanged
		}
		header.EffPostsPerSecond = header.MaxPostsPerSecond
		header.EffFailureThreshold = header.FailureThreshold
		header.EffAmbiguityThreshold = header.AmbiguityThreshold
	}
	var body fleetSnapshotReview
	if !contract.ApprovedAt.Valid || !contract.ActivatedAt.Valid || contract.Digest != op.ContractDigest ||
		json.Unmarshal([]byte(contract.Body), &body) != nil || body.Patch == nil ||
		body.contractVersion() != op.ContractVersion || op.ActiveWave.Int32 < 0 ||
		int(op.ActiveWave.Int32) >= len(body.WaveSizes) || !body.matchesOperation(&header, &contract, tenant) {
		return nil, errFleetSnapshotReviewChanged
	}
	intent, err := body.normalizeIntent()
	if err != nil || intent != op.Intent {
		return nil, errFleetSnapshotReviewChanged
	}
	spec, err := ledger.Canonical(body.fleetSnapshotPlanRequest)
	if err != nil || string(spec) != op.PlanningSpec.String {
		return nil, errFleetSnapshotReviewChanged
	}
	canonical, err := ledger.Canonical(body)
	if err != nil || string(canonical) != contract.Body {
		return nil, errFleetSnapshotReviewChanged
	}
	digest, err := ledger.Digest(body)
	if err != nil || digest != op.ContractDigest {
		return nil, errFleetSnapshotReviewChanged
	}
	return body.Patch, nil
}

// The shared operation fence excludes promotion, and K_dev excludes a
// competing attribute writer. The final UPDATE still has to beat erasure.
func fleetPostingLine(tx *gorm.DB, op *FleetOperation, want *FleetOperationLine) (*FleetOperationLine, error) {
	var line FleetOperationLine
	if err := tx.First(&line, want.ID).Error; err != nil {
		return nil, err
	}
	if line.OperationId != int64(op.ID) || line.Posting != FleetPostingPlanned || line.RedactedAt.Valid ||
		line.TargetId != want.TargetId || line.TargetKey != want.TargetKey || line.TargetIncarnation != want.TargetIncarnation ||
		line.WaveNo != want.WaveNo || line.ImageVersion != 1 {
		return nil, errFleetClaimLost
	}
	if op.TargetKind == fleetTargetKindSnapshot {
		if line.ReversesLineId.Valid || line.WaveNo != op.ActiveWave || !line.TargetIncarnation.Valid ||
			line.TargetIncarnation.Int64 != deviceIncarnationOf(uint(line.TargetId.Int64)) {
			return nil, errFleetClaimLost
		}
		var wave FleetOperationWave
		err := tx.Where("operation_id = ? AND wave_no = ?", op.ID, line.WaveNo.Int32).Take(&wave).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && (!wave.OpenedAt.Valid || wave.DrainedAt.Valid) {
			return nil, errFleetClaimLost
		}
		if err != nil {
			return nil, err
		}
	}
	return &line, nil
}

func (p *fleetSnapshotPatch) attributes(declared []ConfigurationKey, at time.Time) (AttributePatch, *fleetDecision) {
	types := make(map[string]string, len(declared))
	for _, k := range declared {
		types[k.Key] = k.ValueType
	}
	patch := make(AttributePatch, 0, len(p.Keys))
	for _, k := range p.Keys {
		typ, ok := types[k.Key]
		if !ok {
			return nil, &fleetDecision{FleetPostingRefused, FleetLineKeyUndeclared, "a key is not declared by the device's active profile"}
		}
		if !k.Unset {
			if _, err := canonicalConfigurationValue(typ, k.ValueType, *k.Value); err != nil || len(*k.Value) > MaxAttributeValueBytes {
				return nil, &fleetDecision{FleetPostingRefused, CodeConfigurationValueType, "the value does not match the declared configuration type"}
			}
		}
		patch = append(patch, AttributeOp{Scope: string(AttributeScopeShared), Key: k.Key, Unset: k.Unset,
			ValueType: k.ValueType, Value: k.Value, LastUpdated: at})
	}
	return patch, nil
}

// The line carries the winning decision even if journal delivery is lost.
// Generations bind its exact key set to the posted image, including unsets.
type fleetClaimVerdict struct {
	Tenant      string           `json:"tenant"`
	Epoch       int64            `json:"epoch"`
	Revision    int64            `json:"revision"`
	Mode        control.Mode     `json:"mode"`
	Action      control.Action   `json:"action"`
	Generations map[string]int64 `json:"generations"`
}

func fleetPostingImages(op *FleetOperation, receipt *AttributeReceipt, prior map[string]fleetValueImage) (map[string]fleetValueImage, sql.NullString, error) {
	posted := make(map[string]fleetValueImage, len(prior))
	verdict := fleetClaimVerdict{Tenant: op.TenantId, Mode: control.ModeShadow, Action: control.ActionContinue,
		Generations: make(map[string]int64, len(prior))}
	active := receipt.activation
	if active.Mode == control.ModeEnforce {
		if !active.Verified || active.Tenant != op.TenantId || active.Epoch <= 0 || active.Revision <= 0 ||
			len(receipt.controlRows) != len(prior) {
			return nil, sql.NullString{}, errControlDeferred
		}
		verdict.Mode, verdict.Epoch, verdict.Revision = active.Mode, active.Epoch, active.Revision
	} else if fleetRequiresControlClaims(op) {
		return nil, sql.NullString{}, errControlDeferred
	}
	for i, ch := range receipt.Changes {
		before, ok := prior[ch.Key]
		if !ok || ch.Scope != string(AttributeScopeShared) || ch.Generation <= 0 || posted[ch.Key].Generation != 0 {
			return nil, sql.NullString{}, errControlDeferred
		}
		if active.Mode == control.ModeEnforce && receipt.controlRows[i].Point != ch.Key {
			return nil, sql.NullString{}, errControlDeferred
		}
		if len(ch.Before) != 0 {
			prior[ch.Key] = fleetAttributeImage(&ch.Before[0], before.Generation)
		}
		posted[ch.Key] = fleetAttributeImage(ch.After, ch.Generation)
		verdict.Generations[ch.Key] = ch.Generation
	}
	if len(posted) != len(prior) {
		return nil, sql.NullString{}, errControlDeferred
	}
	if op.TargetKind != fleetTargetKindSnapshot && active.Mode != control.ModeEnforce {
		return posted, sql.NullString{}, nil
	}
	b, err := json.Marshal(verdict)
	return posted, sql.NullString{String: string(b), Valid: err == nil}, err
}

func fleetAttributeImage(row *EntityAttribute, generation int64) fleetValueImage {
	image := fleetValueImage{Present: row != nil, Generation: generation}
	if row != nil {
		image.ValueType = row.ValueType
		if row.Value.Valid {
			image.Value = &row.Value.String
		}
	}
	return image
}

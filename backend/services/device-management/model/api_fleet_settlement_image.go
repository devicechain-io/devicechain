// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/ledger"
)

// The stamp records the winning writer's decision. Never substitute the
// current policy, a journal flush or the operation's driver protocol.
type fleetSettlementStamp struct {
	Tenant      string           `json:"tenant"`
	Epoch       int64            `json:"epoch"`
	Revision    int64            `json:"revision"`
	Mode        control.Mode     `json:"mode"`
	Action      control.Action   `json:"action"`
	Generations map[string]int64 `json:"generations"`
}

// The writer emits deterministic JSON. Requiring its exact encoding also
// rejects duplicate keys, missing fields and unknown fields after decoding.
func fleetSettlementJSON(raw string, dst any) bool {
	if json.Unmarshal([]byte(raw), dst) != nil {
		return false
	}
	b, err := json.Marshal(dst)
	return err == nil && string(b) == raw
}

func (row *fleetSettlementRow) validStamp(images map[string]fleetValueImage) bool {
	if !row.ClaimVerdict.Valid {
		return row.ImageVersion == 1 && !row.ClaimsRequired.Bool
	}
	var stamp fleetSettlementStamp
	if !ledger.ControlClaimsSupported || !fleetSettlementJSON(row.ClaimVerdict.String, &stamp) ||
		stamp.Tenant == "" || stamp.Tenant != row.TenantId || stamp.Action != control.ActionContinue ||
		len(stamp.Generations) != len(images) {
		return false
	}
	for key, image := range images {
		if image.Generation <= 0 || stamp.Generations[key] != image.Generation {
			return false
		}
	}
	switch stamp.Mode {
	case control.ModeEnforce:
		return stamp.Epoch > 0 && stamp.Revision > 0
	case control.ModeShadow:
		return !row.ClaimsRequired.Bool && stamp.Epoch == 0 && stamp.Revision == 0
	default:
		return false
	}
}

func (row *fleetSettlementRow) expectedValues() (map[string]*ledger.Raw, error) {
	if !row.PostedValue.Valid {
		return nil, errors.New("posted image missing")
	}
	var images map[string]fleetValueImage
	switch row.ImageVersion {
	case 1:
		var image fleetValueImage
		var intent FleetConfigSetIntent
		if row.TargetKind != fleetTargetKindDeviceList || json.Unmarshal([]byte(row.Intent), &intent) != nil ||
			intent.Key == "" || json.Unmarshal([]byte(row.PostedValue.String), &image) != nil {
			return nil, errors.New("invalid scalar image")
		}
		images = map[string]fleetValueImage{intent.Key: image}
	case 2:
		// Configuration revisions start at one: zero or less is not a revision.
		if !row.PostedRevision.Valid || row.PostedRevision.Int64 <= 0 {
			return nil, errors.New("keyed image missing posted revision")
		}
		if row.TargetKind != fleetTargetKindSnapshot || !row.ClaimsRequired.Valid || !row.TargetId.Valid ||
			row.TargetId.Int64 <= 0 || !row.TargetIncarnation.Valid || row.TargetIncarnation.Int64 != deviceIncarnationOf(uint(row.TargetId.Int64)) || !row.SealedBody.Valid {
			return nil, errors.New("invalid snapshot identity or seal")
		}
		patch, err := row.sealedPatch()
		if err != nil {
			return nil, err
		}
		if !fleetSettlementJSON(row.PostedValue.String, &images) || len(images) != len(patch.Keys) {
			return nil, errors.New("invalid keyed image")
		}
		for _, key := range patch.Keys {
			image, ok := images[key.Key]
			if !ok || image.Present == key.Unset || image.ValueType != key.ValueType ||
				(key.Unset && image.Value != nil) || (!key.Unset && (image.Value == nil || *image.Value != *key.Value)) {
				return nil, errors.New("posted image differs from sealed patch")
			}
		}
	default:
		return nil, fmt.Errorf("unsupported image version %d", row.ImageVersion)
	}
	if !row.validStamp(images) {
		return nil, errors.New("invalid historical claims verdict")
	}
	expected := make(map[string]*ledger.Raw, len(images))
	for key, image := range images {
		// A scalar reversal can restore SQL NULL. As in the document
		// builder that means absence, distinct from the JSON value null.
		if !image.Present || image.Value == nil {
			expected[key] = nil
			continue
		}
		b, err := canonicalConfigurationValue(image.ValueType, image.ValueType, *image.Value)
		if err != nil {
			return nil, err
		}
		raw := json.RawMessage(b)
		expected[key] = &raw
	}
	return expected, nil
}

// One operation's lines share its seal. Verifying it (decode, intent and
// digest) once per page keeps a keyed page as cheap as a scalar one.
type fleetSealKey struct {
	operation int64
	digest    string
}

type fleetSealCheck struct {
	body, intent string
	patch        *fleetSnapshotPatch
}

type fleetSettlementSeals map[fleetSealKey]*fleetSealCheck

func (row *fleetSettlementRow) sealedPatch() (*fleetSnapshotPatch, error) {
	key := fleetSealKey{row.OperationId, row.ContractDigest}
	if c, ok := row.seals[key]; ok && c.body == row.SealedBody.String && c.intent == row.Intent {
		return c.patch, nil
	}
	var seal fleetSnapshotReview
	if json.Unmarshal([]byte(row.SealedBody.String), &seal) != nil || seal.Patch == nil ||
		seal.Tenant != row.TenantId || seal.OperationID != uint(row.OperationId) ||
		seal.Kind != FleetKindConfigSet || seal.SnapshotID != uint(row.SnapshotId.Int64) {
		return nil, errors.New("invalid snapshot identity or seal")
	}
	intent, err := seal.normalizeIntent()
	if err != nil || intent != row.Intent {
		return nil, errFleetSnapshotReviewChanged
	}
	digest, err := ledger.Digest(seal)
	if err != nil || digest != row.ContractDigest {
		return nil, errFleetSnapshotReviewChanged
	}
	if row.seals != nil {
		row.seals[key] = &fleetSealCheck{body: row.SealedBody.String, intent: row.Intent, patch: seal.Patch}
	}
	return seal.Patch, nil
}

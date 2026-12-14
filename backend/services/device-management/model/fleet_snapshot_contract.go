// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/ledger/waves"
)

// The entire patch, including the wave specification, fits in the header's
// intent budget. Safety lives alongside it in the request and the sealed review.
type fleetSnapshotPatch struct {
	V     int32                  `json:"v"`
	Keys  []FleetConfigSetIntent `json:"keys"`
	Waves []fleetSnapshotWave    `json:"waves,omitempty"`
}

type fleetSnapshotWave struct {
	Name         string   `json:"name"`
	DeviceTokens []string `json:"deviceTokens,omitempty"`
	Percentage   int32    `json:"percentage,omitempty"`
}

func (r fleetSnapshotPlanRequest) contractVersion() int32 {
	if r.Patch != nil {
		return r.Patch.V
	}
	return ledger.SnapshotPlanContractV1
}

// normalizeIntent owns every value used after reservation. The same check on
// review precedes comparison with the stored canonical bytes, so an unknown
// version or a mixed scalar/patch shape cannot be read as a legacy intent.
func (r *fleetSnapshotPlanRequest) normalizeIntent() (string, error) {
	if r.V != 2 || (r.Intent == nil) == (r.Patch == nil) {
		return "", fleetErr(FleetCodeInvalidRequest, "expected a snapshot request with exactly one config.set intent")
	}
	var intent any
	if r.Patch == nil {
		key, err := normalizeSnapshotKey(*r.Intent)
		if err != nil {
			return "", err
		}
		r.Intent = &key
		intent = r.Intent
	} else {
		patch, err := r.Patch.normalized()
		if err != nil {
			return "", err
		}
		r.Patch = patch
		intent = patch
	}
	b, err := ledger.Canonical(intent)
	if err != nil {
		return "", err
	}
	if len(b) > ledger.MaxIntentBytes {
		return "", fleetErr(FleetCodeInputTooLarge, "the intent exceeds %d bytes", ledger.MaxIntentBytes)
	}
	return string(b), nil
}

func normalizeSnapshotKey(key FleetConfigSetIntent) (FleetConfigSetIntent, error) {
	if key.Reverse || key.OverrideAll {
		return key, fleetErr(FleetCodeInvalidRequest, "a snapshot plan cannot reverse another operation")
	}
	// JSON replaces malformed UTF-8, which could collapse distinct keys.
	if !utf8.ValidString(key.Key) {
		return key, fleetErr(FleetCodeInvalidRequest, "invalid snapshot key encoding")
	}
	return normalizeConfigSet(&key)
}

func (p fleetSnapshotPatch) cohorts() []waves.Cohort {
	plan := make([]waves.Cohort, len(p.Waves))
	for i, w := range p.Waves {
		plan[i] = waves.Cohort(w)
	}
	return plan
}

func (p fleetSnapshotPatch) normalized() (*fleetSnapshotPatch, error) {
	if p.V != ledger.SnapshotPlanContractVersion {
		return nil, fleetErr(FleetCodeInvalidRequest, "unknown snapshot patch version %d", p.V)
	}
	if len(p.Keys) == 0 || len(p.Keys) > ledger.MaxSnapshotKeys {
		return nil, fleetErr(FleetCodeInvalidRequest, "a snapshot patch requires 1-%d keys", ledger.MaxSnapshotKeys)
	}
	p.Keys = slices.Clone(p.Keys)
	seen := make(map[string]bool, len(p.Keys))
	for i, raw := range p.Keys {
		key, err := normalizeSnapshotKey(raw)
		if err != nil {
			return nil, err
		}
		if seen[key.Key] {
			return nil, fleetErr(FleetCodeInvalidRequest, "duplicate snapshot key %q", key.Key)
		}
		seen[key.Key] = true
		p.Keys[i] = key
	}
	if err := waves.Validate(p.cohorts()); err != nil {
		return nil, fleetErr(FleetCodeInvalidRequest, "invalid snapshot waves: %v", err)
	}
	p.Waves = slices.Clone(p.Waves)
	for i, w := range p.Waves {
		p.Waves[i].DeviceTokens = slices.Clone(w.DeviceTokens)
	}
	return &p, nil
}

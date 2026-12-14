// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
)

func snapshotPatchFixture() *fleetSnapshotPatch {
	return &fleetSnapshotPatch{
		V: 2,
		Keys: []FleetConfigSetIntent{
			{Key: " zone ", ValueType: "LONG", Value: sptr("7.0")},
			{Key: "alpha", Unset: true},
		},
		Waves: []fleetSnapshotWave{
			{Name: "first", DeviceTokens: []string{"d1"}},
			{Name: "rest", Percentage: 100},
		},
	}
}

func TestSnapshotRequestVectors(t *testing.T) {
	safety, err := normalizeFleetSafety(FleetSafetyRequest{FailureThreshold: ptr32(3), AmbiguityThreshold: ptr32(2)})
	require.NoError(t, err)
	for _, tc := range []struct {
		version int32
		intent  string
		digest  string
	}{
		{1, `{"key":"site","unset":false,"value":"north","valueType":"STRING"}`,
			"sha256:b6753237e125307c085bd98a393f4f9befc177353fbdf0387f0b77aaad49e402"},
		{2, `{"keys":[{"key":"zone","unset":false,"value":"7","valueType":"LONG"},{"key":"alpha","unset":true}],` +
			`"v":2,"waves":[{"deviceTokens":["d1"],"name":"first"},{"name":"rest","percentage":100}]}`,
			"sha256:cd382c0c5048ba836714fcba118f31c22c0aa7013b3cacecf6b847063892f76c"},
	} {
		r := fleetSnapshotPlanRequest{V: 2, Tenant: "acme", SnapshotID: 7, Name: "n-plan", Actor: "creator", Kind: "config.set", Safety: safety}
		if tc.version == 1 {
			r.Intent = setReq("plan").ConfigSet
		} else {
			r.Patch = snapshotPatchFixture()
		}
		intent, err := r.normalizeIntent()
		require.NoError(t, err)
		require.Equal(t, tc.intent, intent)
		body, err := ledger.Canonical(r)
		require.NoError(t, err)
		var decoded fleetSnapshotPlanRequest
		require.NoError(t, json.Unmarshal(body, &decoded))
		require.Equal(t, tc.version, decoded.contractVersion())
		digest, err := ledger.Digest(decoded)
		require.NoError(t, err)
		require.Equal(t, tc.digest, digest)
	}
}

func TestSnapshotPatchRefusals(t *testing.T) {
	for name, change := range map[string]func(*fleetSnapshotPlanRequest){
		"unknown envelope": func(r *fleetSnapshotPlanRequest) { r.V++ },
		"unknown patch":    func(r *fleetSnapshotPlanRequest) { r.Patch.V++ },
		"legacy patch":     func(r *fleetSnapshotPlanRequest) { r.Patch.V = 1 },
		"missing version":  func(r *fleetSnapshotPlanRequest) { r.Patch.V = 0 },
		"missing intent":   func(r *fleetSnapshotPlanRequest) { r.Patch = nil },
		"mixed":            func(r *fleetSnapshotPlanRequest) { r.Intent = setReq("plan").ConfigSet },
		"empty":            func(r *fleetSnapshotPlanRequest) { r.Patch.Keys = nil },
		"duplicate":        func(r *fleetSnapshotPlanRequest) { r.Patch.Keys[1].Key = "zone" },
		"blank":            func(r *fleetSnapshotPlanRequest) { r.Patch.Keys[1].Key = " " },
		"invalid encoding": func(r *fleetSnapshotPlanRequest) { r.Patch.Keys[1].Key = "\xff" },
		"invalid unset":    func(r *fleetSnapshotPlanRequest) { r.Patch.Keys[1].Value = sptr("bad") },
		"reverse":          func(r *fleetSnapshotPlanRequest) { r.Patch.Keys[1].Reverse = true },
		"override":         func(r *fleetSnapshotPlanRequest) { r.Patch.Keys[1].OverrideAll = true },
		"partial waves":    func(r *fleetSnapshotPlanRequest) { r.Patch.Waves[1].Percentage = 99 },
	} {
		t.Run(name, func(t *testing.T) {
			r := fleetSnapshotPlanRequest{V: 2, Patch: snapshotPatchFixture()}
			change(&r)
			_, err := r.normalizeIntent()
			requireFleetCode(t, err, FleetCodeInvalidRequest)
		})
	}
}

func TestSnapshotPatchLimits(t *testing.T) {
	r := fleetSnapshotPlanRequest{V: 2, Patch: &fleetSnapshotPatch{V: 2}}
	for i := range 16 {
		r.Patch.Keys = append(r.Patch.Keys, FleetConfigSetIntent{Key: fmt.Sprintf("k%d", i), Unset: true})
	}
	_, err := r.normalizeIntent()
	require.NoError(t, err)
	r.Patch.Keys = append(r.Patch.Keys, FleetConfigSetIntent{Key: "extra", Unset: true})
	_, err = r.normalizeIntent()
	requireFleetCode(t, err, FleetCodeInvalidRequest)

	r.Patch = snapshotPatchFixture()
	r.Patch.Keys[0] = FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: sptr("")}
	base, err := r.normalizeIntent()
	require.NoError(t, err)
	r.Patch.Keys[0].Value = sptr(strings.Repeat("x", 16384-len(base)))
	full, err := r.normalizeIntent()
	require.NoError(t, err)
	require.Len(t, full, 16384)
	r.Patch.Waves[0].Name += "x"
	_, err = r.normalizeIntent()
	requireFleetCode(t, err, FleetCodeInputTooLarge)
}

func TestSnapshotPatchReviewAndDormancy(t *testing.T) {
	f := newSnapshotReviewFixture(t, 2)
	f.req.ConfigSet = nil
	f.req.Safety.FailureThreshold = ptr32(3)
	patch := snapshotPatchFixture()
	op, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", patch, fleetSnapshotPlanHooks{
		afterCommit: func() error {
			// The seal must use exactly what was reserved before the copy.
			*patch.Keys[0].Value = "8"
			patch.Keys[1].Key = "different"
			patch.Waves[0].DeviceTokens[0] = "d2"
			patch.Waves[1].Name = "changed"
			*f.req.Safety.FailureThreshold = 4
			return nil
		},
	})
	require.NoError(t, err)
	require.EqualValues(t, 2, op.ContractVersion)
	require.EqualValues(t, 2, op.DriverProtocol)
	review, err := f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, op.ContractDigest)
	require.NoError(t, err)
	require.Nil(t, review.Intent)
	require.Equal(t, "7", *review.Patch.Keys[0].Value)
	require.Equal(t, "alpha", review.Patch.Keys[1].Key)
	require.Equal(t, snapshotPatchFixture().Waves, review.Patch.Waves)
	require.EqualValues(t, 3, *review.Safety.FailureThreshold)
	require.False(t, fleetOperationDrivable(op))
	_, err = f.api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	require.Equal(t, FleetDispatchReady, f.op().Dispatch)

	plan := func(p *fleetSnapshotPatch) error {
		_, err := f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", p, fleetSnapshotPlanHooks{})
		return err
	}
	requireFleetCode(t, plan(snapshotPatchFixture()), FleetCodeConflict)
	f.req.Safety.FailureThreshold = ptr32(3)
	require.NoError(t, plan(snapshotPatchFixture()))
	changed := snapshotPatchFixture()
	changed.Keys[0], changed.Keys[1] = changed.Keys[1], changed.Keys[0]
	requireFleetCode(t, plan(changed), FleetCodeConflict)
	changed = snapshotPatchFixture()
	changed.Waves[0].DeviceTokens[0] = "d2"
	requireFleetCode(t, plan(changed), FleetCodeConflict)

	require.NoError(t, f.db.Model(op).Update("eff_failure_threshold", 4).Error)
	_, err = f.api.reviewFleetSnapshotPlan(f.ctx, op.ID, op.ContractDigest)
	require.ErrorIs(t, err, errFleetSnapshotReviewChanged)
	require.NoError(t, f.db.Model(op).Updates(map[string]any{"eff_failure_threshold": 3, "contract_version": 3}).Error)
	requireFleetCode(t, plan(snapshotPatchFixture()), FleetCodeConflict)
}

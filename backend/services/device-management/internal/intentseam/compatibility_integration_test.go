// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"testing"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/stretchr/testify/require"
)

func TestExplicitIntentObservationBoundOnPostgres(t *testing.T) {
	const cap = 25_000
	api := newSeamApi(t)
	f := newFleet(t, api, "intent-compat-digest")
	f.profile("p", true, dimLong)
	f.deviceType("t", "p")
	seedMany(f, "big", cap+1, "40")
	version := f.group("big", `attr["zone"] == "big"`)
	target := model.IntentSeamTarget{GroupToken: "big", Version: version}
	_, err := api.IntentSeam.DigestBounded(f.ctx, api.RDB.DB(f.ctx), target, "dim", 100_001)
	require.ErrorContains(t, err, "observationBound")

	assertTooLarge := func(d *intentseam.DigestAnswer) {
		t.Helper()
		require.True(t, d.Rejected)
		require.Equal(t, intentseam.CodeTargetTooLarge, d.Code)
		require.Zero(t, d.MemberCount)
		require.Empty(t, d.Digest)
	}
	legacy, err := api.ConfigurationKeyStateDigest(f.ctx, target, "dim")
	require.NoError(t, err)
	assertTooLarge(legacy)
	tooLarge, err := api.IntentSeam.DigestBounded(f.ctx, api.RDB.DB(f.ctx), target, "dim", cap)
	require.NoError(t, err)
	assertTooLarge(tooLarge)

	f.exec(`UPDATE devices SET deleted_at = now() WHERE tenant_id = ? AND token = 'big-1'`, f.tenant)
	atCap, err := api.IntentSeam.DigestBounded(f.ctx, api.RDB.DB(f.ctx), target, "dim", cap)
	require.NoError(t, err)
	require.False(t, atCap.Rejected)
	require.EqualValues(t, cap, atCap.MemberCount)
	rows, _ := f.walk("big", version, "dim", intentseam.MaxPageRows)
	require.Len(t, rows, cap)
	require.Equal(t, rehash(t, rows), atCap.Digest)
}

func TestOnlySharedIntentMemberBeyondBothLegacyPrefixesOnPostgres(t *testing.T) {
	api := newSeamApi(t)
	f := newFleet(t, api, "intent-compat-overlap")
	f.profile("p", true, dimLong)
	f.deviceType("t", "p")
	seedMany(f, "left", 10_000, "40")
	seedMany(f, "right", 10_000, "40")
	f.device("shared", "t")
	f.attr("shared", "zone", "STRING", "shared")
	analyze(f)
	left := f.group("left", `attr["zone"] == "left" || attr["zone"] == "shared"`)
	right := f.group("right", `attr["zone"] == "right" || attr["zone"] == "shared"`)
	a := model.IntentSeamTarget{GroupToken: "left", Version: left}
	b := model.IntentSeamTarget{GroupToken: "right", Version: right}
	for _, target := range []model.IntentSeamTarget{a, b} {
		rows, _ := f.walk(target.GroupToken, target.Version, "dim", intentseam.MaxPageRows)
		require.Len(t, rows, 10_001)
		require.Equal(t, "shared", rows[10_000].Token)
	}
	got, err := api.GroupTargetsIntersect(f.ctx, a, b)
	require.NoError(t, err)
	require.False(t, got.Rejected)
	require.True(t, got.Intersects)
}

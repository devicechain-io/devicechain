// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/readingquota"
	"github.com/stretchr/testify/require"
)

func TestReplayQuotaSourceGenerationAndOwnership(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 1, Burst: 100}
	source := readingquota.Source{Tenant: "acme", Holder: "owner", Scope: "capture", Incarnation: "test-process"}
	req := ReplayQuotaIssue{RequestID: "valid", Holder: source.ReservationHolder(), Scope: source.Scope, Tokens: 3, Generation: 1}
	grant, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
	require.EqualValues(t, 3, quotaAccount(t, api, ctx).Reserved)

	stale := req
	stale.Generation = 2
	stale.RequestID = "stale"
	_, err = api.IssueReplayQuota(ctx, ceiling, stale)
	require.ErrorIs(t, err, ErrReplayQuotaGeneration)
	require.EqualValues(t, 3, quotaAccount(t, api, ctx).Reserved)

	closeRequest := readingquota.Close{ID: grant.ID, Generation: 1}
	require.ErrorIs(t, api.CloseSourceReplayQuota(core.WithTenant(ctx, "other"), source, closeRequest), ErrReplayQuotaNotFound)
	wrong := source
	wrong.Holder = "another"
	require.ErrorIs(t, api.CloseSourceReplayQuota(ctx, wrong, closeRequest), ErrReplayQuotaNotOwner)
	wrong = source
	wrong.Incarnation = "sibling"
	require.ErrorIs(t, api.CloseSourceReplayQuota(ctx, wrong, closeRequest), ErrReplayQuotaNotOwner)
	wrong = source
	wrong.Scope = "http"
	require.ErrorIs(t, api.CloseSourceReplayQuota(ctx, wrong, closeRequest), ErrReplayQuotaNotOwner)
	wrongGeneration := closeRequest
	wrongGeneration.Generation = 2
	require.ErrorIs(t, api.CloseSourceReplayQuota(ctx, source, wrongGeneration), ErrReplayQuotaGeneration)
	require.EqualValues(t, 3, quotaAccount(t, api, ctx).Reserved)

	lower := ReplayQuotaCeiling{Version: 2, RatePerSecond: 1, Burst: 50}
	_, err = api.IssueReplayQuota(ctx, lower, req)
	require.ErrorIs(t, err, ErrReplayQuotaGeneration)
	require.EqualValues(t, 2, quotaAccount(t, api, ctx).Generation)
	require.NoError(t, api.CloseSourceReplayQuota(ctx, source, readingquota.Close{ID: grant.ID, Generation: 1, Spent: 1}))
	require.NoError(t, api.CloseSourceReplayQuota(ctx, source, readingquota.Close{ID: grant.ID, Generation: 1, Spent: 1}))
	require.Zero(t, quotaAccount(t, api, ctx).Reserved)
}

func TestReplayQuotaDeclinesAnInsufficientGrantWithoutTakingTokens(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 1, Burst: 4}
	req := ReplayQuotaIssue{RequestID: "first", Holder: "owner", Scope: "capture", Tokens: 2}
	_, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)

	req.RequestID, req.Tokens, req.MinTokens = "second", 4, 3
	_, err = api.IssueReplayQuota(ctx, ceiling, req)
	require.ErrorIs(t, err, ErrReplayQuotaExhausted)

	req.RequestID, req.Tokens, req.MinTokens = "above-burst", 5, 5
	_, err = api.IssueReplayQuota(ctx, ceiling, req)
	require.ErrorIs(t, err, ErrReplayQuotaOversize)
	account := quotaAccount(t, api, ctx)
	require.EqualValues(t, 2, account.Reserved)
	require.EqualValues(t, 2, account.Free)
}

func TestReplayQuotaFenceIsScopedToAnIncarnation(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	ceiling := ReplayQuotaCeiling{Version: 1, RatePerSecond: 1, Burst: 100}
	first := readingquota.Source{Tenant: "acme", Holder: "workload-key", Scope: "capture", Incarnation: "original"}
	next := first
	next.Incarnation = "restart"
	require.NoError(t, api.FenceReplayQuotaHolder(core.WithSystemContext(ctx), first.ReservationHolder()))

	req := ReplayQuotaIssue{RequestID: "first", Holder: first.ReservationHolder(), Scope: first.Scope, Tokens: 1}
	_, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.ErrorIs(t, err, ErrReplayQuotaHolderFenced)
	req.RequestID, req.Holder = "restart", next.ReservationHolder()
	_, err = api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
}

func TestReplayQuotaFenceReusesExistingCutoffTable(t *testing.T) {
	api, ctx := newQuotaTestApi(t)
	ctx = core.WithSystemContext(ctx)
	db := api.RDB.DB(ctx)
	cutoff := ReplayCutoff{Route: "resolved-events", Generation: 1, LastSequence: 12}
	require.NoError(t, api.RecordReplayCutoff(ctx, cutoff))

	holder := cutoff.Route
	require.NoError(t, api.FenceReplayQuotaHolder(ctx, holder))
	var stored int64
	require.NoError(t, db.Model(&ReplayCutoff{}).Where("route = ? AND generation = -1", holder).Count(&stored).Error)
	require.EqualValues(t, 1, stored, "holder fences must use a table already classified by v1.12")

	cutoffs, err := api.ReplayCutoffs(ctx)
	require.NoError(t, err)
	require.Equal(t, []ReplayCutoff{cutoff}, cutoffs, "holder fences are private to quota accounting")
	_, found, err := api.ReplayCutoff(ctx, holder, -1)
	require.NoError(t, err)
	require.False(t, found)
	require.Error(t, api.RecordReplayCutoff(ctx, ReplayCutoff{Route: "another-holder", Generation: -1}))
}

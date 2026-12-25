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

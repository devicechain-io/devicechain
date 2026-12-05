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
	source := readingquota.Source{Tenant: "acme", Holder: "owner", Scope: "capture", Generation: 1}
	req := ReplayQuotaIssue{RequestID: "valid", Holder: source.Holder, Scope: source.Scope, Tokens: 3, Generation: 1}
	grant, err := api.IssueReplayQuota(ctx, ceiling, req)
	require.NoError(t, err)
	require.EqualValues(t, 3, quotaAccount(t, api, ctx).Reserved)

	stale := req
	stale.Generation = 2
	stale.RequestID = "stale"
	_, err = api.IssueReplayQuota(ctx, ceiling, stale)
	require.ErrorIs(t, err, ErrReplayQuotaGeneration)
	require.EqualValues(t, 3, quotaAccount(t, api, ctx).Reserved)

	require.ErrorIs(t, api.CloseSourceReplayQuota(core.WithTenant(ctx, "other"), source, grant.ID, 0), ErrReplayQuotaNotFound)
	wrong := source
	wrong.Holder = "another"
	require.ErrorIs(t, api.CloseSourceReplayQuota(ctx, wrong, grant.ID, 0), ErrReplayQuotaNotOwner)
	wrong = source
	wrong.Scope = "http"
	require.ErrorIs(t, api.CloseSourceReplayQuota(ctx, wrong, grant.ID, 0), ErrReplayQuotaNotOwner)
	wrong = source
	wrong.Generation = 2
	require.ErrorIs(t, api.CloseSourceReplayQuota(ctx, wrong, grant.ID, 0), ErrReplayQuotaGeneration)
	require.EqualValues(t, 3, quotaAccount(t, api, ctx).Reserved)

	lower := ReplayQuotaCeiling{Version: 2, RatePerSecond: 1, Burst: 50}
	_, err = api.IssueReplayQuota(ctx, lower, req)
	require.ErrorIs(t, err, ErrReplayQuotaGeneration)
	require.EqualValues(t, 2, quotaAccount(t, api, ctx).Generation)
	require.NoError(t, api.CloseSourceReplayQuota(ctx, source, grant.ID, 1))
	require.NoError(t, api.CloseSourceReplayQuota(ctx, source, grant.ID, 1))
	require.Zero(t, quotaAccount(t, api, ctx).Reserved)
}

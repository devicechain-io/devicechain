// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/readingquota"
	"github.com/stretchr/testify/require"
)

func TestQuotaAuthorityUsesTheCapabilityTenant(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayQuotaAccount{}, &model.ReplayQuotaReservation{}, &model.ReplayQuotaHolderFence{}))
	a := quotaAuthority{api: api, ceiling: fixedReplayCeiling(1, 1, 100), inactive: func(string) bool { return false }}
	acme := readingquota.Source{Tenant: "acme", Holder: strings.Repeat("a", 64), Scope: "capture", Generation: 1}
	other := acme
	other.Tenant = "other"
	ctx := core.WithTenant(t.Context(), "other")

	require.NoError(t, a.Probe(ctx, acme))
	grant, err := a.Issue(ctx, acme, readingquota.Issue{RequestID: "REQ", Tokens: 3})
	require.NoError(t, err)
	require.True(t, grant.Open)
	account, err := api.ReplayQuota(ctx)
	require.NoError(t, err)
	require.Nil(t, account)
	account, err = api.ReplayQuota(core.WithTenant(ctx, "acme"))
	require.NoError(t, err)
	require.EqualValues(t, 3, account.Reserved)

	require.ErrorIs(t, a.Close(core.WithTenant(ctx, "acme"), other, readingquota.Close{ID: grant.ID}), readingquota.ErrPermission)
	require.NoError(t, a.Close(ctx, acme, readingquota.Close{ID: grant.ID, Spent: 1}))
	account, err = api.ReplayQuota(core.WithTenant(ctx, "acme"))
	require.NoError(t, err)
	require.Zero(t, account.Reserved)
}

func TestQuotaAuthorityStopsIssuingWhenVersionedCeilingIsLost(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayQuotaAccount{}, &model.ReplayQuotaReservation{}, &model.ReplayQuotaHolderFence{}))
	ceiling := model.ReplayQuotaCeiling{Version: 1, RatePerSecond: 1, Burst: 100}
	a := quotaAuthority{
		api: api, ceiling: func(context.Context, string) model.ReplayQuotaCeiling { return ceiling },
		inactive: func(string) bool { return false },
	}
	source := readingquota.Source{Tenant: "acme", Holder: strings.Repeat("a", 64), Scope: "capture", Generation: 1}
	ctx := core.WithTenant(t.Context(), source.Tenant)
	grant, err := a.Issue(ctx, source, readingquota.Issue{RequestID: "existing", Tokens: 3})
	require.NoError(t, err)

	ceiling = model.ReplayQuotaCeiling{}
	require.ErrorIs(t, a.Probe(ctx, source), readingquota.ErrUnavailable)
	_, err = a.Issue(ctx, source, readingquota.Issue{RequestID: "missing", Tokens: 1})
	require.ErrorIs(t, err, readingquota.ErrUnavailable, "a stored ceiling cannot authorize a new grant")
	require.NoError(t, a.Close(ctx, source, readingquota.Close{ID: grant.ID, Spent: 1}))
	account, err := api.ReplayQuota(ctx)
	require.NoError(t, err)
	require.Zero(t, account.Reserved)
}

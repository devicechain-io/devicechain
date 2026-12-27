// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/rand"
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
	require.NoError(t, db.AutoMigrate(&model.ReplayQuotaAccount{}, &model.ReplayQuotaReservation{}, &model.ReplayCutoff{}, &model.ReplayQuotaRegistration{}))
	a := quotaAuthority{api: api, ceiling: fixedReplayCeiling(1, 1, 100), inactive: func(string) bool { return false }}
	acme := readingquota.Source{Tenant: "acme", Holder: strings.Repeat("a", 64), Scope: "capture", Incarnation: rand.Text()}
	other := acme
	other.Tenant = "other"
	ctx := core.WithTenant(t.Context(), "other")

	require.NoError(t, a.Register(ctx, acme))
	policy, err := a.Probe(ctx, acme)
	require.NoError(t, err)
	require.EqualValues(t, 1, policy.Generation)
	grant, err := a.Issue(ctx, acme, readingquota.Issue{RequestID: "REQ", Tokens: 3})
	require.NoError(t, err)
	require.True(t, grant.Open)
	account, err := api.ReplayQuota(ctx)
	require.NoError(t, err)
	require.Nil(t, account)
	account, err = api.ReplayQuota(core.WithTenant(ctx, "acme"))
	require.NoError(t, err)
	require.EqualValues(t, 3, account.Reserved)

	require.ErrorIs(t, a.Close(core.WithTenant(ctx, "acme"), other, readingquota.Close{ID: grant.ID, Generation: grant.Generation}), readingquota.ErrPermission)
	require.NoError(t, a.Close(ctx, acme, readingquota.Close{ID: grant.ID, Spent: 1, Generation: grant.Generation}))
	account, err = api.ReplayQuota(core.WithTenant(ctx, "acme"))
	require.NoError(t, err)
	require.Zero(t, account.Reserved)
}

func TestQuotaAuthorityStopsIssuingWhenVersionedCeilingIsLost(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayQuotaAccount{}, &model.ReplayQuotaReservation{}, &model.ReplayCutoff{}, &model.ReplayQuotaRegistration{}))
	ceiling := model.ReplayQuotaCeiling{Version: 1, RatePerSecond: 1, Burst: 100}
	a := quotaAuthority{
		api: api, ceiling: func(context.Context, string) model.ReplayQuotaCeiling { return ceiling },
		inactive: func(string) bool { return false },
	}
	source := readingquota.Source{Tenant: "acme", Holder: strings.Repeat("a", 64), Scope: "capture", Incarnation: rand.Text()}
	ctx := core.WithTenant(t.Context(), source.Tenant)
	require.NoError(t, a.Register(ctx, source))
	grant, err := a.Issue(ctx, source, readingquota.Issue{RequestID: "existing", Tokens: 3})
	require.NoError(t, err)

	ceiling = model.ReplayQuotaCeiling{}
	_, err = a.Probe(ctx, source)
	require.ErrorIs(t, err, readingquota.ErrUnavailable)
	_, err = a.Issue(ctx, source, readingquota.Issue{RequestID: "missing", Tokens: 1})
	require.ErrorIs(t, err, readingquota.ErrUnavailable, "a stored ceiling cannot authorize a new grant")
	require.NoError(t, a.Close(ctx, source, readingquota.Close{ID: grant.ID, Spent: 1, Generation: grant.Generation}))
	account, err := api.ReplayQuota(ctx)
	require.NoError(t, err)
	require.Zero(t, account.Reserved)
}

func TestQuotaCapabilitySurvivesPolicyGenerationChange(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayQuotaAccount{}, &model.ReplayQuotaReservation{}, &model.ReplayCutoff{}, &model.ReplayQuotaRegistration{}))
	ceiling := model.ReplayQuotaCeiling{Version: 1, RatePerSecond: 10, Burst: 100}
	a := quotaAuthority{api: api, ceiling: func(context.Context, string) model.ReplayQuotaCeiling { return ceiling }, inactive: func(string) bool { return false }}
	source := readingquota.Source{Tenant: "acme", Holder: strings.Repeat("a", 64), Scope: "capture", Incarnation: rand.Text()}
	require.NoError(t, a.Register(t.Context(), source))
	first, err := a.Issue(t.Context(), source, readingquota.Issue{RequestID: "first", Tokens: 3})
	require.NoError(t, err)
	ceiling.Version++
	ceiling.Burst = 50
	policy, err := a.Probe(t.Context(), source)
	require.NoError(t, err)
	require.Greater(t, policy.Generation, first.Generation)
	second, err := a.Issue(t.Context(), source, readingquota.Issue{RequestID: "second", Tokens: 3})
	require.NoError(t, err)
	require.Greater(t, second.Generation, first.Generation)
	require.NoError(t, a.Close(t.Context(), source, readingquota.Close{ID: first.ID, Spent: 1, Generation: first.Generation}))
}

func TestQuotaAuthorityCannotCloseASiblingReservation(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayQuotaAccount{}, &model.ReplayQuotaReservation{}, &model.ReplayCutoff{}, &model.ReplayQuotaRegistration{}))
	a := quotaAuthority{api: api, ceiling: fixedReplayCeiling(1, 1, 100), inactive: func(string) bool { return false }}
	source := readingquota.Source{Tenant: "acme", Holder: strings.Repeat("a", 64), Scope: "capture", Incarnation: rand.Text()}
	sibling := source
	sibling.Incarnation = rand.Text()
	req := readingquota.Issue{RequestID: "first", Tokens: 3}
	_, err := a.Issue(t.Context(), source, req)
	require.ErrorIs(t, err, readingquota.ErrPermission, "a certificate alone cannot reserve")
	require.NoError(t, a.Register(t.Context(), source))
	grant, err := a.Issue(t.Context(), source, req)
	require.NoError(t, err)
	require.NoError(t, a.Register(t.Context(), sibling))
	_, err = a.Issue(t.Context(), sibling, req)
	require.ErrorIs(t, err, readingquota.ErrPermission, "a replica cannot inherit a sibling's request")
	closeRequest := readingquota.Close{ID: grant.ID, Generation: grant.Generation}
	require.ErrorIs(t, a.Close(t.Context(), sibling, closeRequest), readingquota.ErrPermission)
	require.NoError(t, api.FenceReplayQuotaHolder(core.WithSystemContext(t.Context()), source.ReservationHolder()))
	ctx := core.WithTenant(t.Context(), source.Tenant)
	require.NoError(t, api.CloseFencedReplayQuota(ctx, model.ReplayQuotaCeiling{}, grant.ID))
	req.RequestID = "after-fence"
	_, err = a.Issue(ctx, source, req)
	require.ErrorIs(t, err, readingquota.ErrPermission)
	siblingGrant, err := a.Issue(ctx, sibling, req)
	require.NoError(t, err)
	require.ErrorIs(t, api.CloseFencedReplayQuota(ctx, model.ReplayQuotaCeiling{}, siblingGrant.ID), model.ErrReplayQuotaNotFenced)
	restart := source
	restart.Incarnation = rand.Text()
	require.NoError(t, a.Register(ctx, restart))
	_, err = a.Issue(ctx, restart, readingquota.Issue{RequestID: "restart", Tokens: 1})
	require.NoError(t, err)
}

func TestQuotaAuthorityRefusesOversizeWithoutSpending(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayQuotaAccount{}, &model.ReplayQuotaReservation{}, &model.ReplayCutoff{}, &model.ReplayQuotaRegistration{}))
	a := quotaAuthority{api: api, ceiling: fixedReplayCeiling(1, 1, 4), inactive: func(string) bool { return false }}
	source := readingquota.Source{Tenant: "acme", Holder: strings.Repeat("a", 64), Scope: "capture", Incarnation: rand.Text()}
	ctx := core.WithTenant(t.Context(), source.Tenant)
	require.NoError(t, a.Register(ctx, source))
	_, err := a.Issue(ctx, source, readingquota.Issue{RequestID: "oversize", Tokens: 5, MinTokens: 5})
	require.ErrorIs(t, err, readingquota.ErrOversize)
	account, err := api.ReplayQuota(ctx)
	require.NoError(t, err)
	require.Zero(t, account.Reserved)
}

func TestQuotaAuthorityDoesNotGrantLessThanTheNeededTokens(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayQuotaAccount{}, &model.ReplayQuotaReservation{}, &model.ReplayCutoff{}, &model.ReplayQuotaRegistration{}))
	a := quotaAuthority{api: api, ceiling: fixedReplayCeiling(1, 1, 4), inactive: func(string) bool { return false }}
	source := readingquota.Source{Tenant: "acme", Holder: strings.Repeat("a", 64), Scope: "capture", Incarnation: rand.Text()}
	ctx := core.WithTenant(t.Context(), source.Tenant)
	require.NoError(t, a.Register(ctx, source))
	_, err := a.Issue(ctx, source, readingquota.Issue{RequestID: "existing", Tokens: 2, MinTokens: 2})
	require.NoError(t, err)
	_, err = a.Issue(ctx, source, readingquota.Issue{RequestID: "too-little", Tokens: 4, MinTokens: 3})
	require.ErrorIs(t, err, readingquota.ErrExhausted)
	account, err := api.ReplayQuota(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, account.Reserved)
	require.EqualValues(t, 2, account.Free)
}

func fixedReplayCeiling(version int64, rate float64, burst int) ReplayCeilingSource {
	return func(context.Context, string) model.ReplayQuotaCeiling {
		return model.ReplayQuotaCeiling{Version: version, RatePerSecond: rate, Burst: burst}
	}
}

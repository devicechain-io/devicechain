// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/stretchr/testify/require"
)

func TestIntentReviewsWaitOnlyForSomebodyWhoMayVote(t *testing.T) {
	const requester, owner, first, second = "requester@example.test", "author@example.test", "first@example.test", "second@example.test"
	st := sqliteStorage(t)
	r := newRig(t, st, newFleet(lampsFrom(1, approval.RolloutTwoPersonOver+1, "10")...), "review", spec{})
	api, token, ctx := r.api, r.in.Token, tenantCtx(tenantA)
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return nil })
	observed := qualifyPromotion(t, r)
	require.NoError(t, st.raw("UPDATE intents SET owner = ? WHERE id = ?", owner, r.id))
	waiting := func(tenant, who string) []IntentPromotion {
		t.Helper()
		out, err := api.IntentApprovalsWaiting(reviewContext(tenant, who, observed))
		require.NoError(t, err)
		require.False(t, out.Limited)
		return out.Reviews
	}
	require.Empty(t, waiting(tenantA, first), "the tenant has not opted in")
	_, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	preview, err := api.PreviewIntentActivation(ctx, token, 1)
	require.NoError(t, err)
	require.Empty(t, waiting(tenantA, first), "nothing was requested")
	request, err := api.RequestIntentActivation(ctx, token, 1, preview.Digest, requester, false)
	require.NoError(t, err)

	for _, own := range []string{requester, owner, person} {
		require.Empty(t, waiting(tenantA, own), own)
	}
	require.Empty(t, waiting(tenantB, first))
	open := waiting(tenantA, first)
	require.Len(t, open, 1)
	require.Equal(t, request.Digest, open[0].Digest)
	require.Equal(t, token, open[0].Evidence.Subject.Token)

	agent := *mustClaims(t, reviewContext(tenantA, first, observed))
	agent.ClientId = "an-agent"
	_, err = api.IntentApprovalsWaiting(auth.WithClaims(ctx, &agent))
	require.ErrorIs(t, err, auth.ErrForbidden)

	_, err = api.ApproveIntentActivation(reviewContext(tenantA, first, observed), token, 1, request.Digest, open[0].Round)
	require.NoError(t, err)
	require.Empty(t, waiting(tenantA, first), "already voted")
	require.Len(t, waiting(tenantA, second), 1, "a second reviewer is still needed")
	_, err = api.ApproveIntentActivation(reviewContext(tenantA, second, observed), token, 1, request.Digest, 1)
	require.NoError(t, err)
	require.Empty(t, waiting(tenantA, "third@example.test"), "approved")
}

func TestIntentReviewsStopWaitingWhenTheTermEnds(t *testing.T) {
	st := sqliteStorage(t)
	r := newRig(t, st, newFleet(lampsFrom(1, 1, "10")...), "review", spec{})
	api, token, ctx := r.api, r.in.Token, tenantCtx(tenantA)
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	observed := qualifyPromotion(t, r)
	_, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	preview, err := api.PreviewIntentActivation(ctx, token, 1)
	require.NoError(t, err)
	_, err = api.RequestIntentActivation(ctx, token, 1, preview.Digest, "requester@example.test", false)
	require.NoError(t, err)
	reader := reviewContext(tenantA, "first@example.test", observed)
	out, err := api.IntentApprovalsWaiting(reader)
	require.NoError(t, err)
	require.Len(t, out.Reviews, 1)

	row, _, rounds, err := loadPromotion(api.RDB.DB(ctx), tenantA, token, preview.Digest)
	require.NoError(t, err)
	rounds[0].ReviewBy = time.Now().Add(-time.Minute)
	require.NoError(t, savePromotionReviews(api.RDB.DB(ctx), &row, rounds, false))
	out, err = api.IntentApprovalsWaiting(reader)
	require.NoError(t, err)
	require.Empty(t, out.Reviews)
}

func mustClaims(t *testing.T, ctx context.Context) *auth.Claims {
	t.Helper()
	claims, ok := auth.ClaimsFromContext(ctx)
	require.True(t, ok)
	return claims
}

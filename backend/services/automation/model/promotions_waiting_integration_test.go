// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The waiting list runs under the runtime role and its read snapshot, as the service does.
func TestIntentApprovalsWaitingOnPostgres(t *testing.T) {
	const requester, first, second = "requester@example.test", "first@example.test", "second@example.test"
	st := pgStorage(t)
	r := newRig(t, st, newFleet(lampsFrom(1, approval.RolloutTwoPersonOver+1, "10")...), "waiting", spec{})
	r.api.PromotionInstallation = func() (string, error) { return "installation", nil }
	r.api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return nil })
	ctx := core.WithTenant(t.Context(), tenantA)
	_, err := r.api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	observed := qualifyPromotion(t, r)
	preview, err := r.api.PreviewIntentActivation(ctx, r.in.Token, 1)
	require.NoError(t, err)
	request, err := r.api.RequestIntentActivation(ctx, r.in.Token, 1, preview.Digest, requester, false)
	require.NoError(t, err)

	waiting := func(who string) []IntentPromotion {
		t.Helper()
		out, err := r.api.IntentApprovalsWaiting(reviewContext(tenantA, who, observed))
		require.NoError(t, err)
		return out.Reviews
	}
	require.Empty(t, waiting(requester))
	open := waiting(first)
	require.Len(t, open, 1)
	require.Equal(t, request.Digest, open[0].Digest)
	_, err = r.api.ApproveIntentActivation(reviewContext(tenantA, first, observed), r.in.Token, 1, request.Digest, open[0].Round)
	require.NoError(t, err)
	require.Empty(t, waiting(first))
	require.Len(t, waiting(second), 1)
}

func TestFinishedIntentReviewsDoNotHideALiveOneOnPostgres(t *testing.T) {
	finishedReviewsDoNotHideALiveOne(t, pgStorage(t))
}

func TestIntentApprovalsWaitingReadsAFixedNumberOfStatementsOnPostgres(t *testing.T) {
	waitingReadsAFixedNumberOfStatements(t, pgStorage(t))
}

func TestSupersededIntentReviewsDoNotHideALiveOneOnPostgres(t *testing.T) {
	supersededReviewsDoNotHideALiveOne(t, pgStorage(t))
}

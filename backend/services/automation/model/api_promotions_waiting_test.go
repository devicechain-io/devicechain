// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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

// reviewCopies stores n more reviews of the same subject: other evidence, so other digests.
func reviewCopies(t *testing.T, api *Api, token, digest string, n int, change func(evidence *PromotionEvidence, rounds []promotionRound)) {
	t.Helper()
	db := api.RDB.DB(tenantCtx(tenantA))
	_, evidence, rounds, err := loadPromotion(db, tenantA, token, digest)
	require.NoError(t, err)
	if change != nil {
		change(&evidence, rounds)
	}
	var stored int64
	require.NoError(t, db.Model(&promotionRow{}).Count(&stored).Error)
	evidence.Report.PlansRecorded += stored
	for range n {
		evidence.Report.PlansRecorded++
		doc, err := json.Marshal(evidence)
		require.NoError(t, err)
		require.NoError(t, savePromotionReviews(db, &promotionRow{TenantId: tenantA, Digest: promotionDigest(doc), Evidence: string(doc)}, rounds, true))
	}
}

// requestedReview is one open review of one intent, and somebody who may vote in it.
func requestedReview(t *testing.T, st storage) (*Api, string, string, context.Context) {
	t.Helper()
	r := newRig(t, st, newFleet(lampsFrom(1, 1, "10")...), "review", spec{})
	r.api.PromotionInstallation = func() (string, error) { return "installation", nil }
	observed := qualifyPromotion(t, r)
	ctx := tenantCtx(tenantA)
	_, err := r.api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	preview, err := r.api.PreviewIntentActivation(ctx, r.in.Token, 1)
	require.NoError(t, err)
	_, err = r.api.RequestIntentActivation(ctx, r.in.Token, 1, preview.Digest, "requester@example.test", false)
	require.NoError(t, err)
	return r.api, r.in.Token, preview.Digest, reviewContext(tenantA, "first@example.test", observed)
}

// Finished rounds must not use up the limit: with more of them than one list reads, the live review
// is still found whatever its digest sorts after.
func finishedReviewsDoNotHideALiveOne(t *testing.T, st storage) {
	api, token, digest, reader := requestedReview(t, st)
	reviewCopies(t, api, token, digest, promotionScanLimit+20, func(_ *PromotionEvidence, rounds []promotionRound) {
		rounds[0].ReviewBy = time.Now().Add(-time.Minute).UTC()
	})
	reviewCopies(t, api, token, digest, 1, func(_ *PromotionEvidence, rounds []promotionRound) {
		expires := time.Now().Add(time.Hour).UTC()
		rounds[0].ExpiresAt = &expires
	})
	out, err := api.IntentApprovalsWaiting(reader)
	require.NoError(t, err)
	require.False(t, out.Limited)
	require.Len(t, out.Reviews, 1)
	require.Equal(t, digest, out.Reviews[0].Digest)

	reviewCopies(t, api, token, digest, promotionScanLimit, func(_ *PromotionEvidence, rounds []promotionRound) {
		rounds[0].ReviewBy = rounds[0].ReviewBy.Add(time.Hour)
	})
	out, err = api.IntentApprovalsWaiting(reader)
	require.NoError(t, err)
	require.True(t, out.Limited)
	require.Equal(t, digest, out.Reviews[0].Digest, "the soonest deadline is read first")
}

// The navigation polls this list, so its cost must not grow with what is open.
func waitingReadsAFixedNumberOfStatements(t *testing.T, st storage) {
	api, token, digest, reader := requestedReview(t, st)
	statements := 0
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:count_waiting", func(tx *gorm.DB) {
		if !tx.DryRun { // gorm renders a subquery through this callback without sending it
			statements++
		}
	}))
	measure := func(reviews int) int {
		statements = 0
		out, err := api.IntentApprovalsWaiting(reader)
		require.NoError(t, err)
		require.Len(t, out.Reviews, reviews)
		return statements
	}
	one := measure(1)
	reviewCopies(t, api, token, digest, 30, nil)
	require.Equal(t, one, measure(31))
	require.LessOrEqual(t, one, 4)
}

func TestFinishedIntentReviewsDoNotHideALiveOne(t *testing.T) {
	finishedReviewsDoNotHideALiveOne(t, sqliteStorage(t))
}

// A review whose subject moved on can no longer be voted in, though its round is still open. It must not
// use up the limit either.
func supersededReviewsDoNotHideALiveOne(t *testing.T, st storage) {
	api, token, digest, reader := requestedReview(t, st)
	for _, supersede := range []func(*PromotionSubject){
		func(s *PromotionSubject) { s.PlanID++ },
		func(s *PromotionSubject) { s.Epoch-- },
		func(s *PromotionSubject) { s.Version++ },
		func(s *PromotionSubject) { s.Token = "renamed" },
		func(s *PromotionSubject) { s.IntentID += 1000 },
		func(s *PromotionSubject) { s.PolicyGeneration-- },
	} {
		reviewCopies(t, api, token, digest, promotionScanLimit/5, func(evidence *PromotionEvidence, rounds []promotionRound) {
			supersede(&evidence.Subject)
			rounds[0].ReviewBy = rounds[0].ReviewBy.Add(-time.Hour)
		})
	}
	out, err := api.IntentApprovalsWaiting(reader)
	require.NoError(t, err)
	require.False(t, out.Limited)
	require.Len(t, out.Reviews, 1)
	require.Equal(t, digest, out.Reviews[0].Digest)
}

func TestSupersededIntentReviewsDoNotHideALiveOne(t *testing.T) {
	supersededReviewsDoNotHideALiveOne(t, sqliteStorage(t))
}

func TestIntentApprovalsWaitingReadsAFixedNumberOfStatements(t *testing.T) {
	waitingReadsAFixedNumberOfStatements(t, sqliteStorage(t))
}

// A stale second factor is marked as the caller's to renew. The same code for another reviewer's lost
// standing is not: a fresh factor would not help.
func TestAnIntentVoteSaysWhenASecondFactorIsNeeded(t *testing.T) {
	api, token, digest, reader := requestedReview(t, sqliteStorage(t))
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return errors.New("gone") })
	marked := func(ctx context.Context) any {
		t.Helper()
		_, err := api.ApproveIntentActivation(ctx, token, 1, digest, 1)
		wantCode(t, err, CodeInvalidStanding)
		var refusal *Error
		require.ErrorAs(t, err, &refusal)
		return refusal.Extensions()["stepUpRequired"]
	}
	stale := *mustClaims(t, reader)
	stale.MfaTime = jwt.NewNumericDate(stale.MfaTime.Add(-2 * time.Hour))
	require.Equal(t, true, marked(auth.WithClaims(reader, &stale)))
	require.Nil(t, marked(reader))
	noSession := *mustClaims(t, reader)
	noSession.SessionID = ""
	require.Nil(t, marked(auth.WithClaims(reader, &noSession)))
}

func mustClaims(t *testing.T, ctx context.Context) *auth.Claims {
	t.Helper()
	claims, ok := auth.ClaimsFromContext(ctx)
	require.True(t, ok)
	return claims
}

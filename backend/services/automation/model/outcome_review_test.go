// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
	o "github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type reviewFeed struct {
	*trialFeed
	Observer
}

func (reviewFeed) Standing(context.Context, string) (StandingAnswer, error) {
	return StandingAnswer{Qualifies: new(true)}, nil
}

func reviewTrial(t *testing.T) (*Api, *trialFeed, func(string, int64) error) {
	api, f, pub := trial(t, sqliteStorage(t))
	api.Seam = reviewFeed{trialFeed: f}
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return nil })
	ctx := tenantCtx(tenantA)
	_, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	f.now = f.now.Add(24 * time.Hour)
	require.NoError(t, api.tickOutcomes(ctx))
	return api, f, pub
}

func TestOutcomeNeedsCoverage(t *testing.T) {
	api, _, _ := reviewTrial(t)
	_, err := api.RequestOutcomeReview(tenantCtx(tenantA), "a", 1, person)
	wantCode(t, err, "OUTCOME_TRIAL_INCOMPLETE")
}

func TestOutcomeIndependentVotes(t *testing.T) {
	subject := PromotionSubject{Authors: []string{}, Publisher: person}
	rounds := []promotionRound{{RequestedBy: "requester", Votes: []promotionVote{{PromotionSession: PromotionSession{Principal: "first"}}}}}
	require.False(t, independentReviewer(subject, rounds, "first"))
	require.True(t, independentReviewer(subject, rounds, "second"))
}

type offerFeed struct {
	reviewFeed
	accept    bool
	got       o.Offer
	revoked   string
	revokeErr error
}

func (f *offerFeed) OfferOutcomeExecution(_ context.Context, in o.Offer) (*ExecutionState, error) {
	f.got = in
	if f.accept {
		digest, err := in.TermsDigest()
		return &ExecutionState{State: "OFFERED", TermsDigest: digest}, err
	}
	return nil, ErrSeamUnserved
}

func (f *offerFeed) RevokeOutcomeOffer(_ context.Context, digest string) error {
	f.revoked = digest
	return f.revokeErr
}

func pendingOutcome(t *testing.T) (*Api, *trialFeed, func(string, int64) error, OutcomeApproval, OutcomeDecision) {
	api, f, pub := reviewTrial(t)
	ctx := tenantCtx(tenantA)
	last := decisions(t, api)[0]
	rows := make([]OutcomeDecision, trialMinutes-1)
	for i := range rows {
		row := last
		row.EvaluatedAt, row.Digest = f.now.Add(-time.Duration(i+1)*time.Minute), ""
		var err error
		row.Digest, err = ledger.Digest(row)
		require.NoError(t, err)
		rows[i] = row
	}
	require.NoError(t, rdb.CreateChunked(api.RDB.DB(ctx), &rows).Error)
	a, err := api.RequestOutcomeReview(ctx, "a", 1, "requester")
	require.NoError(t, err)
	require.Equal(t, last.Digest, a.DecisionDigest)
	return api, f, pub, a, last
}

func approvedOutcome(t *testing.T) (*Api, *trialFeed, func(string, int64) error, *offerFeed, OutcomeDecision) {
	api, f, pub, a, last := pendingOutcome(t)
	ctx := tenantCtx(tenantA)
	vote := func(name string) error {
		return api.ApproveOutcomeReview(reviewContext(tenantA, name, f.now), a.Digest, 1)
	}
	wantCode(t, vote(person), CodeIndependentReview)
	wantCode(t, vote("requester"), CodeIndependentReview)
	wantCode(t, api.ApproveOutcomeReview(ctx, a.Digest, 1), CodeInvalidStanding)
	usable := func() error { _, err := api.OutcomeApprovalUsable(ctx, a.Digest); return err }
	wantCode(t, usable(), "OUTCOME_FLOOR_UNMET")
	sender := &offerFeed{reviewFeed: api.Seam.(reviewFeed)}
	api.Seam = sender
	_, err := api.PrepareOutcomeExecution(ctx, a.Digest)
	wantCode(t, err, "OUTCOME_FLOOR_UNMET")
	require.Empty(t, sender.got)
	require.NoError(t, vote("voter"))
	state, err := api.PrepareOutcomeExecution(ctx, a.Digest)
	require.ErrorIs(t, err, ErrSeamUnserved)
	require.Nil(t, state)
	require.Equal(t, a.Evidence, sender.got.Review)
	require.Equal(t, []o.Reviewer{{Principal: "voter", Session: "voter-session", Incarnation: "identity-1"}}, sender.got.Reviewers)
	return api, f, pub, sender, last
}

func TestOutcomeRequestReturnsStoredVotes(t *testing.T) {
	api, f, _, sender, _ := approvedOutcome(t)
	ctx := tenantCtx(tenantA)
	saved, err := api.OutcomeReview(ctx, sender.got.ReviewDigest)
	require.NoError(t, err)
	f.now = f.now.Add(time.Second)
	got, err := api.RequestOutcomeReview(ctx, "a", 1, "another")
	require.NoError(t, err)
	require.Equal(t, saved, got)
	require.Equal(t, sender.got.ReviewDigest, got.Digest)
}

func TestOutcomeRequestAfterOptInChangedIsExpired(t *testing.T) {
	api, _, _, sender, _ := approvedOutcome(t)
	ctx := tenantCtx(tenantA)
	repeat := func() IntentPromotion {
		got, err := api.RequestIntentActivation(ctx, "a", 1, "outcome:"+sender.got.ReviewDigest, person, false)
		require.NoError(t, err)
		return got
	}
	require.Equal(t, "APPROVED", repeat().State)
	_, _ = api.SetIntentActuationPolicy(ctx, false, person) // this seam cannot confirm the stop
	policy, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)
	require.Greater(t, policy.Generation, int64(1))
	got := repeat()
	require.Equal(t, "EXPIRED", got.State)
	require.Equal(t, []string{"voter"}, got.Reviewers)
}

func TestOutcomeRequestKeepsRevocationUntilNextDecision(t *testing.T) {
	api, f, _, sender, _ := approvedOutcome(t)
	ctx, digest := tenantCtx(tenantA), sender.got.ReviewDigest
	require.NoError(t, api.RevokeOutcomeApproval(ctx, digest, person))
	saved, err := api.OutcomeReview(ctx, digest)
	require.NoError(t, err)
	require.NotNil(t, saved.RevokedAt)
	got, err := api.RequestOutcomeReview(ctx, "a", 1, "another")
	require.NoError(t, err)
	require.Equal(t, saved, got)
	_, err = api.OutcomeApprovalUsable(ctx, digest)
	wantCode(t, err, "OUTCOME_REVOKED")

	f.now = f.now.Add(time.Minute)
	require.NoError(t, api.tickOutcomes(ctx))
	next, err := api.RequestOutcomeReview(ctx, "a", 1, "another")
	require.NoError(t, err)
	require.NotEqual(t, saved.Digest, next.Digest)
	require.NotEqual(t, saved.DecisionDigest, next.DecisionDigest)
	require.Nil(t, next.RevokedAt)
	_, err = api.OutcomeApprovalUsable(ctx, next.Digest)
	wantCode(t, err, "OUTCOME_FLOOR_UNMET")
}

func TestOutcomeUnknownRevokeStaysLocal(t *testing.T) {
	api, _, _, sender, _ := approvedOutcome(t)
	err := api.RevokeOutcomeApproval(tenantCtx(tenantA), "unknown", person)
	require.Empty(t, sender.revoked)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestOutcomeForeignDigestIsMissing(t *testing.T) {
	api, _, _, sender, _ := approvedOutcome(t)
	ctx, digest := tenantCtx(tenantB), sender.got.ReviewDigest
	row, err := api.OutcomeReview(ctx, digest)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Empty(t, row)
	require.ErrorIs(t, api.RevokeOutcomeApproval(ctx, digest, person), gorm.ErrRecordNotFound)
	require.Empty(t, sender.revoked)
	_, err = api.OutcomeApprovalUsable(tenantCtx(tenantA), digest)
	require.NoError(t, err)
}

func TestOutcomeWithdrawalRetriesLostReply(t *testing.T) {
	api, f, _, sender, _ := approvedOutcome(t)
	ctx, digest := tenantCtx(tenantA), sender.got.ReviewDigest
	for _, cause := range []error{
		context.DeadlineExceeded, ErrSeamUnserved, &SeamError{Code: SeamBusy},
		errors.New(`Post "http://device-management:8080/graphql": dial tcp 10.0.0.1:8080: connect: connection refused`),
		errors.New("device-management refused revokeOutcomeOffer: OFFER_UNAVAILABLE"),
	} {
		sender.revoked, sender.revokeErr = "", cause
		// The served call, which passes the withdrawn receipt on beside the refusal.
		out, err := api.RevokeIntentApproval(ctx, "a", "outcome:"+digest, person)
		refusal := wantCode(t, err, CodeWithdrawalUnconfirmed)
		require.Equal(t, "the review is withdrawn here, but it is not confirmed that device-management stopped; repeat it", refusal.Message)
		require.NotErrorIs(t, err, cause)
		require.Equal(t, "REVOKED", out.State)
		require.Equal(t, digest, sender.revoked)
	}
	seam := api.Seam
	api.Seam = nil
	wantCode(t, api.RevokeOutcomeApproval(ctx, digest, person), CodeWithdrawalUnconfirmed)
	api.Seam = seam
	first, err := api.OutcomeReview(ctx, digest)
	require.NoError(t, err)
	require.Equal(t, new(person), first.RevokedBy)
	require.Equal(t, &f.now, first.RevokedAt)

	f.now = f.now.Add(time.Minute)
	sender.revoked, sender.revokeErr = "", nil
	require.NoError(t, api.RevokeOutcomeApproval(ctx, digest, "another"))
	require.Equal(t, digest, sender.revoked)
	again, err := api.OutcomeReview(ctx, digest)
	require.NoError(t, err)
	require.Equal(t, first, again)
}

func TestOutcomeWithdrawalWithPreviewOff(t *testing.T) {
	api, _, _, sender, _ := approvedOutcome(t)
	ctx, digest := tenantCtx(tenantA), sender.got.ReviewDigest
	api.OutcomePreview = false
	require.NoError(t, api.RetireOutcome(ctx, "a", 1))
	require.NoError(t, api.RevokeOutcomeApproval(ctx, digest, person))
	require.Equal(t, digest, sender.revoked)
	row, err := api.OutcomeReview(ctx, digest)
	require.NoError(t, err)
	require.NotNil(t, row.RevokedAt)
	require.Equal(t, sender.got.Review, row.Evidence)
}

func TestOutcomePreviewOffRefusesNewWork(t *testing.T) {
	api, f, publish, sender, _ := approvedOutcome(t)
	ctx, digest := tenantCtx(tenantA), sender.got.ReviewDigest
	api.OutcomePreview = false
	require.ErrorIs(t, publish("b", 1), ErrSeamUnserved)
	require.ErrorIs(t, api.tickOutcomes(ctx), ErrSeamUnserved)
	_, err := api.RequestOutcomeReview(ctx, "a", 1, person)
	require.ErrorIs(t, err, ErrSeamUnserved)
	require.ErrorIs(t, api.ApproveOutcomeReview(reviewContext(tenantA, "another", f.now), digest, 1), ErrSeamUnserved)
	_, err = api.PrepareOutcomeExecution(ctx, digest)
	require.ErrorIs(t, err, ErrSeamUnserved)
}

func TestOutcomeStoredTrialWithPreviewOff(t *testing.T) {
	api, _, _, _, last := approvedOutcome(t)
	api.OutcomePreview = false
	report, err := api.OutcomeTrialReport(tenantCtx(tenantA), "a", 1)
	require.NoError(t, err)
	require.Equal(t, last.Digest, report.Last.Digest)
}

func TestOutcomeReview(t *testing.T) {
	api, f, pub, sender, last := approvedOutcome(t)
	ctx, digest := tenantCtx(tenantA), sender.got.ReviewDigest
	usable := func() error { _, err := api.OutcomeApprovalUsable(ctx, digest); return err }
	require.NoError(t, usable())
	f.now = f.now.Add(time.Minute)
	require.NoError(t, api.tickOutcomes(ctx))
	require.NoError(t, usable())
	pruner := Pruner{API: api, Limits: PruneLimits{Keep: 1}}
	require.NoError(t, pruner.Pass(t.Context()))
	require.NoError(t, pruner.Pass(t.Context()))
	require.Contains(t, decisions(t, api), last)
	f.now = f.now.Add(6 * time.Minute)
	wantCode(t, usable(), "OUTCOME_STALE_DECISION")
	f.now, f.change = f.now.Add(time.Minute), o.BaselineChanged
	require.NoError(t, api.tickOutcomes(ctx))
	f.now, f.change = f.now.Add(time.Minute), ""
	require.NoError(t, api.tickOutcomes(ctx))
	wantCode(t, usable(), "OUTCOME_BASELINE_CHANGED")
	require.NoError(t, pub("a", 2))
	wantCode(t, usable(), CodeVersionMismatch)
	require.NoError(t, api.RevokeOutcomeApproval(ctx, digest, person))
	require.Equal(t, digest, sender.revoked)
	wantCode(t, usable(), "OUTCOME_REVOKED")
}

func outcomeDriver(t *testing.T) (*Api, *trialFeed, *executorFake) {
	api, feed, _, sender, _ := approvedOutcome(t)
	terms, err := sender.got.TermsDigest()
	require.NoError(t, err)
	f := &executorFake{outcome: OutcomePermit{"7", sender.got.ReviewDigest, terms}}
	api.Execution = f
	return api, feed, f
}

func TestOutcomePolicyOffWithdrawsWithPreviewOff(t *testing.T) {
	api, _, f := outcomeDriver(t)
	api.OutcomePreview = false
	require.NoError(t, api.ConfirmPermits(t.Context()))
	require.Empty(t, f.replies)
	ctx := tenantCtx(tenantA)
	off := func() error {
		_, err := api.SetIntentActuationPolicy(ctx, false, person)
		return err
	}
	f.lost = ErrSeamUnserved // Listed, but a different pod cannot acknowledge closure.
	wantCode(t, off(), CodeWithdrawalUnconfirmed)
	require.Equal(t, []wave{{"7", permitWithdrawn}}, f.replies)
	f.lost = nil
	require.NoError(t, off())
	require.Equal(t, []wave{{"7", permitWithdrawn}, {"7", permitWithdrawn}}, f.replies)
	f.missing = context.DeadlineExceeded
	wantCode(t, off(), CodeWithdrawalUnconfirmed)
	f.missing = ErrSeamUnserved
	require.NoError(t, off())
}

func TestPolicyOffWithoutOutcomeReviewsAsksNothingAboutOutcomes(t *testing.T) {
	api, _, _ := reviewTrial(t)
	f := &executorFake{missing: context.DeadlineExceeded}
	api.Execution, api.OutcomePreview = f, false
	_, err := api.SetIntentActuationPolicy(tenantCtx(tenantA), false, person)
	require.NoError(t, err)
	require.Equal(t, 1, f.reads, "the fixed permits were asked for")
}

func TestOutcomeRefusedPublicationCannotConfirmAfterRollback(t *testing.T) {
	api, feed, f := outcomeDriver(t)
	ctx := tenantCtx(tenantA)
	for _, change := range []o.Reason{o.TargetChanged, ""} {
		feed.change, feed.now = change, feed.now.Add(time.Minute)
		require.NoError(t, api.tickOutcomes(ctx))
	}
	rows := decisions(t, api)
	require.Equal(t, string(o.TargetChanged), rows[len(rows)-1].Reason)
	require.NoError(t, api.ConfirmPermits(t.Context()))
	require.Equal(t, []wave{{"7", permitWithdrawn}}, f.replies)
}

func TestOutcomeConfirmsAfterStep(t *testing.T) {
	api, feed, f := outcomeDriver(t)
	feed.applied, feed.now, feed.change = feed.now, feed.now.Add(time.Minute), o.BaselineChanged
	require.NoError(t, api.tickOutcomes(tenantCtx(tenantA)))
	require.NoError(t, api.ConfirmPermits(t.Context()))
	require.Equal(t, []wave{{"7", ""}}, f.replies)
}

func TestOutcomeUnknownStandingWaits(t *testing.T) {
	api, _, f := outcomeDriver(t)
	api.PromotionStanding = nil
	_ = api.ConfirmPermits(t.Context())
	require.Empty(t, f.replies)
}

func TestOutcomeRetiredWithdraws(t *testing.T) {
	api, _, f := outcomeDriver(t)
	api.OutcomePreview = false
	require.NoError(t, api.RetireOutcome(tenantCtx(tenantA), "a", 1))
	require.Equal(t, []wave{{"7", permitWithdrawn}}, f.replies)
	f.replies = nil
	api.OutcomePreview = true
	require.NoError(t, api.ConfirmPermits(t.Context()))
	require.Equal(t, []wave{{"7", permitWithdrawn}}, f.replies)
}

func TestOutcomeOldPodWaits(t *testing.T) {
	api, _, f := outcomeDriver(t)
	f.missing = ErrSeamUnserved
	require.NoError(t, api.ConfirmPermits(t.Context()))
	require.Empty(t, f.replies)
}

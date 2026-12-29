// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
	o "github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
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
	got     o.Offer
	revoked string
}

func (f *offerFeed) OfferOutcomeExecution(_ context.Context, in o.Offer) (*ExecutionState, error) {
	f.got = in
	return nil, ErrSeamUnserved
}

func (f *offerFeed) RevokeOutcomeOffer(_ context.Context, digest string) error {
	f.revoked = digest
	return nil
}

func approvedOutcome(t *testing.T) (*Api, *trialFeed, func(string, int64) error, *offerFeed, OutcomeDecision) {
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
	_, err = api.PrepareOutcomeExecution(ctx, a.Digest)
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
	require.NoError(t, api.RetireOutcome(tenantCtx(tenantA), "a", 1))
	require.Equal(t, []wave{{"7", permitWithdrawn}}, f.replies)
	f.replies = nil
	require.NoError(t, api.ConfirmPermits(t.Context()))
	require.Equal(t, []wave{{"7", permitWithdrawn}}, f.replies)
}

func TestOutcomeOldPodWaits(t *testing.T) {
	api, _, f := outcomeDriver(t)
	f.missing = ErrSeamUnserved
	require.NoError(t, api.ConfirmPermits(t.Context()))
	require.Empty(t, f.replies)
}

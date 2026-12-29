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

func TestOutcomeReview(t *testing.T) {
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
	usable := func() error { return api.OutcomeApprovalUsable(ctx, a.Digest) }
	wantCode(t, usable(), "OUTCOME_FLOOR_UNMET")
	require.NoError(t, vote("voter"))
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
	require.NoError(t, api.RevokeOutcomeApproval(ctx, a.Digest, person))
	wantCode(t, usable(), "OUTCOME_REVOKED")
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// The report, the review and its use compare values read back from the store, on the store's clock.
func postgresOutcomeReview(t *testing.T) (*Api, *trialFeed, OutcomeApproval) {
	st := pgStorage(t)
	api, f, _ := trial(t, st)
	api.Seam = &offerFeed{reviewFeed: reviewFeed{trialFeed: f}}
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error { return nil })
	ctx := tenantCtx(tenantA)
	db := api.RDB.DB(ctx)
	_, err := api.SetIntentActuationPolicy(ctx, true, person)
	require.NoError(t, err)

	// The store's clock cannot be moved, so the publication is made a day older.
	var rt outcomeRuntime
	require.NoError(t, db.Take(&rt).Error)
	var s trialState
	require.NoError(t, json.Unmarshal([]byte(rt.State), &s))
	p := s.Published["a"]
	p.Since = p.Since.Add(-25 * time.Hour)
	s.Published["a"] = p
	state, err := json.Marshal(s)
	require.NoError(t, err)
	require.NoError(t, st.raw("UPDATE outcome_runtime SET state = ? WHERE tenant_id = ?", string(state), tenantA))
	require.NoError(t, api.tickOutcomes(ctx))
	last := decisions(t, api)[0]
	rows := make([]OutcomeDecision, trialMinutes-1)
	for i := range rows {
		row := last
		row.EvaluatedAt, row.Digest = last.EvaluatedAt.UTC().Add(-time.Duration(i+1)*time.Minute), ""
		row.Digest, err = ledger.Digest(row)
		require.NoError(t, err)
		rows[i] = row
	}
	require.NoError(t, rdb.CreateChunked(db, &rows).Error)

	a, err := api.RequestOutcomeReview(ctx, "a", 1, "requester")
	require.NoError(t, err)
	require.Equal(t, last.Digest, a.DecisionDigest)
	return api, f, a
}

func TestOutcomeDeclineLosesToApprovalOnPostgres(t *testing.T) {
	api, f, a := postgresOutcomeReview(t)
	tag := "outcome:" + a.Digest
	standing := api.PromotionStanding
	api.PromotionStanding = promotionStandingFunc(func(context.Context, []PromotionSession) error {
		api.PromotionStanding = standing
		_, err := api.ApproveIntentActivation(reviewContext(tenantA, "voter", f.now), "a", 1, tag, 1)
		return err
	})
	_, err := api.DeclineOutcomeReview(reviewContext(tenantA, "other", f.now), "a", 1, tag, 1)
	wantCode(t, err, CodeConflict)
	got, err := api.RequestIntentActivation(tenantCtx(tenantA), "a", 1, tag, person, false)
	require.NoError(t, err)
	require.Equal(t, "APPROVED", got.State)
}

func TestOutcomeReviewAsRuntimeRole(t *testing.T) {
	api, f, a := postgresOutcomeReview(t)
	ctx := tenantCtx(tenantA)
	page, err := api.OutcomeIntents(ctx, OutcomeFilter{}, nil, 25)
	require.NoError(t, err)
	require.Equal(t, "outcome:"+a.Digest, page.Rows[0].Approval.Digest)
	_, err = api.OutcomeApprovalUsable(ctx, a.Digest)
	wantCode(t, err, "OUTCOME_FLOOR_UNMET")
	outcomeInboxRetired(t, api, a)
	waiting := outcomeInbox(t, api, "voter").Reviews
	require.Len(t, waiting, 1)
	require.Equal(t, page.Rows[0].ReviewedEvidence, waiting[0].ReviewedEvidence)
	require.NoError(t, api.ApproveOutcomeReview(reviewContext(tenantA, "voter", f.now), a.Digest, 1))
	require.Empty(t, outcomeInbox(t, api, "another").Reviews)
	for range 2 {
		_, err = api.OutcomeApprovalUsable(ctx, a.Digest)
		require.NoError(t, err)
	}
	require.NoError(t, api.RevokeOutcomeApproval(ctx, a.Digest, person))
	_, err = api.OutcomeApprovalUsable(ctx, a.Digest)
	wantCode(t, err, "OUTCOME_REVOKED")
}

func TestOutcomeListAsRuntimeRole(t *testing.T) { outcomeListTie(t, pgStorage(t)) }

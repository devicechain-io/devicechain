// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	o "github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

func outcomeInbox(t *testing.T, api *Api, who string) WaitingPromotions {
	t.Helper()
	got, err := api.OutcomeApprovalsWaiting(reviewContext(tenantA, who, api.now()))
	require.NoError(t, err)
	require.False(t, got.Limited)
	return got
}

func TestOutcomeInboxIndependentReviewer(t *testing.T) {
	api, _, _, _, _ := pendingOutcome(t)
	require.Len(t, outcomeInbox(t, api, "voter").Reviews, 1)
	for _, who := range []string{"requester", person} {
		require.Empty(t, outcomeInbox(t, api, who).Reviews, who)
	}
}

func TestOutcomeInboxClosed(t *testing.T) {
	api, f, _, a, _ := pendingOutcome(t)
	_, err := api.DeclineOutcomeReview(reviewContext(tenantA, "voter", f.now), "a", 1, "outcome:"+a.Digest, 1)
	require.NoError(t, err)
	require.Empty(t, outcomeInbox(t, api, "another").Reviews)
	api, _, _, _, _ = approvedOutcome(t)
	require.Empty(t, outcomeInbox(t, api, "another").Reviews)
}

func TestOutcomeInboxFrozenReport(t *testing.T) {
	api, f, _, a, _ := pendingOutcome(t)
	f.now = f.now.Add(time.Minute)
	ctx := tenantCtx(tenantA)
	require.NoError(t, api.tickOutcomes(ctx))
	live, err := api.OutcomeTrialReport(ctx, "a", 1)
	require.NoError(t, err)
	frozen, err := o.ParseReview([]byte(a.Evidence), a.Digest)
	require.NoError(t, err)
	require.NotEqual(t, frozen.Report.DecisionsDigest, live.DecisionsDigest)
	rows := outcomeInbox(t, api, "voter").Reviews
	require.Len(t, rows, 1)
	require.Equal(t, frozen.Report, rows[0].ReviewedEvidence.Trial)
	list, err := api.OutcomeIntents(ctx, OutcomeFilter{}, nil, 25)
	require.NoError(t, err)
	require.Len(t, list.Rows, 1)
	require.Equal(t, list.Rows[0].ReviewedEvidence, rows[0].ReviewedEvidence, "the list and the inbox show the same evidence")
}

func TestOutcomeInboxDeadline(t *testing.T) {
	api, f, _, _, _ := pendingOutcome(t)
	f.now = f.now.Add(reviewWindow)
	require.NoError(t, api.tickOutcomes(tenantCtx(tenantA)))
	require.Empty(t, outcomeInbox(t, api, "voter").Reviews)
}

func TestOutcomeInboxRetiredReviewsLeaveRoom(t *testing.T) {
	api, _, _, a, _ := pendingOutcome(t)
	outcomeInboxRetired(t, api, a)
}

// More open reviews of a retired version or an earlier opt-in than one scan reads must not hide the current one.
func outcomeInboxRetired(t *testing.T, api *Api, a OutcomeApproval) {
	current, err := o.ParseReview([]byte(a.Evidence), a.Digest)
	require.NoError(t, err)
	retired := make([]OutcomeApproval, 2*(promotionScanLimit+1))
	for i := range retired {
		r := current
		if i%2 == 0 {
			r.Version += int32(i) + 1
		} else {
			r.PolicyGeneration = -int64(i)
		}
		raw, digest, err := r.Freeze(current.Rule())
		require.NoError(t, err)
		retired[i] = a
		retired[i].Digest, retired[i].Evidence = digest, string(raw)
	}
	require.NoError(t, rdb.CreateChunked(api.RDB.DB(tenantCtx(tenantA)), &retired).Error)
	page := outcomeInbox(t, api, "voter")
	require.Len(t, page.Reviews, 1)
	require.Equal(t, outcomePrefix+a.Digest, page.Reviews[0].Digest)
}

func TestOutcomeInboxTenant(t *testing.T) {
	api, f, _, _, _ := pendingOutcome(t)
	_, err := api.SetIntentActuationPolicy(tenantCtx(tenantB), true, person)
	require.NoError(t, err)
	out, err := api.OutcomeApprovalsWaiting(reviewContext(tenantB, "voter", f.now))
	require.NoError(t, err)
	require.Empty(t, out.Reviews)
	require.False(t, out.Limited)
}

func TestOutcomeInboxSeparateFromFixed(t *testing.T) {
	api, f, _, _, _ := pendingOutcome(t)
	ctx := reviewContext(tenantA, "voter", f.now)
	require.Len(t, outcomeInbox(t, api, "voter").Reviews, 1)
	fixed, err := api.IntentApprovalsWaiting(ctx)
	require.NoError(t, err)
	require.Empty(t, fixed.Reviews)
	require.False(t, fixed.Limited)
	api.OutcomePreview = false
	require.Empty(t, outcomeInbox(t, api, "voter").Reviews)
	api.OutcomePreview = true
	_, err = api.SetIntentActuationPolicy(ctx, false, person)
	// The opt-out commits even without a permit withdrawal seam.
	wantCode(t, err, CodeWithdrawalUnconfirmed)
	require.Empty(t, outcomeInbox(t, api, "voter").Reviews)
}

func TestOutcomeInboxTaggedReceipt(t *testing.T) {
	api, _, _, a, _ := pendingOutcome(t)
	rows := outcomeInbox(t, api, "voter").Reviews
	require.Len(t, rows, 1)
	row := rows[0]
	require.Equal(t, "outcome:"+a.Digest, row.Digest)
	require.Equal(t, "a", row.Evidence.Subject.Token)
	require.Equal(t, int32(1), row.Evidence.Subject.Version)
	require.Equal(t, int32(1), row.Evidence.Subject.CohortSize)
	require.Equal(t, int32(o.ReviewFloor()), row.Evidence.Subject.RequiredApprovals)
	require.Equal(t, int32(1), row.Round)
	require.Equal(t, "requester", row.RequestedBy)
}

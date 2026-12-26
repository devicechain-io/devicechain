// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func waitingFor(t *testing.T, r *automationReviewRig, name string) *AutomationApprovalsWaiting {
	t.Helper()
	ctx, _ := reviewIdentity(name)
	out, err := r.api.AutomationApprovalsWaiting(ctx)
	require.NoError(t, err)
	return out
}

func TestAutomationReviewsWaitOnlyForSomebodyWhoMayApprove(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	r.changeRule(t, "author")
	row := r.run(t)
	for _, own := range []string{"creator", "author"} {
		require.Empty(t, waitingFor(t, r, own).Reviews, own)
	}
	out := waitingFor(t, r, "approver")
	require.Len(t, out.Reviews, 1)
	require.Equal(t, row.Token, out.Reviews[0].Review.Token)
	require.Equal(t, "profile", out.Reviews[0].ProfileToken)
	require.Equal(t, 1, out.Reviews[0].RequiredApprovals)
	require.False(t, out.Limited)

	// The list and the operation agree: what is offered is accepted, and then waits no longer.
	ctx, person := reviewIdentity("approver")
	_, err := r.api.ApproveAutomationReview(ctx, person, row.Token, row.ReviewDigest)
	require.NoError(t, err)
	require.Empty(t, waitingFor(t, r, "other").Reviews)
}

func TestAutomationReviewsWaitingFollowSelfApprovalAndVotes(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	want := DefaultReviewPolicySettings()
	want.Required, want.RequiredApprovals, want.AllowSelfApproval = true, 2, true
	protectReviewRig(t, r, want)
	row := r.run(t)
	require.Len(t, waitingFor(t, r, "creator").Reviews, 1)
	ctx, person := reviewIdentity("creator")
	_, err := r.api.ApproveAutomationReview(ctx, person, row.Token, row.ReviewDigest)
	require.NoError(t, err)
	require.Empty(t, waitingFor(t, r, "creator").Reviews, "already voted")
	second := waitingFor(t, r, "second").Reviews
	require.Len(t, second, 1)
	require.Equal(t, 1, second[0].Approvals)
	require.Equal(t, 2, second[0].RequiredApprovals)
}

func TestAutomationReviewsStopWaitingWhenStale(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	r.run(t)
	require.Len(t, waitingFor(t, r, "approver").Reviews, 1)
	r.changeRule(t, "author")
	require.Empty(t, waitingFor(t, r, "approver").Reviews, "the draft changed")

	r = newAutomationReviewRig(t, true)
	r.run(t)
	ctx, _ := reviewIdentity("before")
	_, err := r.api.PublishDeviceProfile(ctx, "profile", nil, nil, "before")
	require.NoError(t, err)
	require.Empty(t, waitingFor(t, r, "approver").Reviews, "the baseline changed")
}

func TestFailedReviewsDoNotWait(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	r.changeRule(t, "author")
	failed := `{"outcome":"FAILED"}`
	r.comparer.response.Outcome, r.comparer.response.Result = ReviewOutcomeFailed, failed
	r.comparer.response.ResultDigest = strings.TrimPrefix(reviewHash([]byte(failed)), "sha256:")
	r.run(t)
	require.Empty(t, waitingFor(t, r, "approver").Reviews)
}

func TestPolicyChangesWaitForASecondPerson(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	want := DefaultReviewPolicySettings()
	want.Required = true
	protectReviewRig(t, r, want)
	want.Required = false
	ctx, _ := reviewIdentity("proposer")
	view, applied, err := r.api.SetAutomationReviewPolicy(ctx, "profile", want)
	require.NoError(t, err)
	require.False(t, applied)
	require.Empty(t, waitingFor(t, r, "proposer").PolicyChanges)
	out := waitingFor(t, r, "approver").PolicyChanges
	require.Len(t, out, 1)
	require.Equal(t, view.Pending.Token, out[0].Change.Token)
	require.Equal(t, "profile", out[0].ProfileToken)

	approver, _ := reviewIdentity("approver")
	_, err = r.api.ApproveAutomationReviewPolicyChange(approver, out[0].Change.Token)
	require.NoError(t, err)
	require.Empty(t, waitingFor(t, r, "other").PolicyChanges)
}

func TestAutomationApprovalsWaitingAuthorityAndTenant(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	r.changeRule(t, "author")
	r.run(t)
	claims := func(tenant string, authorities ...auth.Authority) context.Context {
		_, person := reviewIdentity("approver")
		c := *person.Claims
		c.Tenant, c.Authorities = tenant, nil
		for _, a := range authorities {
			c.Authorities = append(c.Authorities, string(a))
		}
		return auth.WithClaims(core.WithTenant(context.Background(), tenant), &c)
	}
	// Without event:read the person could not approve a review, so none waits for them.
	out, err := r.api.AutomationApprovalsWaiting(claims("acme", auth.DeviceRead, auth.DeviceWrite))
	require.NoError(t, err)
	require.Empty(t, out.Reviews)
	out, err = r.api.AutomationApprovalsWaiting(claims("other", auth.DeviceRead, auth.DeviceWrite, auth.EventRead))
	require.NoError(t, err)
	require.Empty(t, out.Reviews)
	_, err = r.api.AutomationApprovalsWaiting(claims("acme", auth.DeviceRead, auth.EventRead))
	require.ErrorIs(t, err, auth.ErrForbidden)
}

// A vote recorded by an identity that has since been replaced under the same email is not this person's:
// the approval takes a new one in its place, so the review still waits for them.
func TestAReplacedReviewersVoteDoesNotHideTheReview(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	want := DefaultReviewPolicySettings()
	want.Required, want.RequiredApprovals = true, 2
	protectReviewRig(t, r, want)
	standing := &fakePrincipalStanding{}
	r.api.PrincipalStanding = standing
	row := r.run(t)
	approveRigReview(t, r, row, "approver")
	require.Empty(t, waitingFor(t, r, "approver").Reviews)

	standing.incarnations = map[string]string{"approver": "replaced"}
	again := waitingFor(t, r, "approver").Reviews
	require.Len(t, again, 1)
	require.Equal(t, 0, again[0].Approvals, "the replaced vote does not count")
	approveRigReview(t, r, row, "approver")
	require.Empty(t, waitingFor(t, r, "approver").Reviews)

	// Without an answer about who is asking, the list says it may be incomplete.
	standing.err = context.DeadlineExceeded
	out := waitingFor(t, r, "approver")
	require.Empty(t, out.Reviews)
	require.True(t, out.Limited)
	require.False(t, waitingFor(t, r, "somebody").Limited, "no earlier vote, nothing to ask")
}

// The navigation polls this list, so its cost must not grow with what is pending.
func TestAutomationApprovalsWaitingReadsAFixedNumberOfStatements(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	statements := 0
	require.NoError(t, r.api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:count_waiting", func(*gorm.DB) { statements++ }))
	add := func(token string) {
		ctx, person := reviewIdentity("creator")
		if token != "profile" {
			seedProfileWithRule(t, r.api, ctx, token, "rule-"+token, true)
			_, err := r.api.PublishDeviceProfile(ctx, token, nil, nil, "creator")
			require.NoError(t, err)
		}
		in := reviewRunInput()
		in.ProfileToken, in.RequestId = token, "request-"+token
		_, err := r.api.RunAutomationReview(ctx, person, in)
		require.NoError(t, err)
		want := DefaultReviewPolicySettings()
		want.Required = true
		_, _, err = r.api.SetAutomationReviewPolicy(ctx, token, want)
		require.NoError(t, err)
		want.Required = false
		_, applied, err := r.api.SetAutomationReviewPolicy(ctx, token, want)
		require.NoError(t, err)
		require.False(t, applied)
	}
	measure := func(items int) int {
		statements = 0
		out := waitingFor(t, r, "approver")
		require.Len(t, out.Reviews, items)
		require.Len(t, out.PolicyChanges, items)
		return statements
	}
	add("profile")
	one := measure(1)
	for i := range 8 {
		add(fmt.Sprintf("profile-%d", i))
	}
	require.Equal(t, one, measure(9))
	require.LessOrEqual(t, one, 10)
}

func TestTheBatchDraftDigestMatchesTheSingleOne(t *testing.T) {
	r := newAutomationReviewRig(t, true)
	ctx, _ := reviewIdentity("creator")
	other := seedProfileWithRule(t, r.api, ctx, "other", "r2", false)
	got, err := r.api.draftDigests(ctx, []uint{r.profile.ID, other.ID, 9999})
	require.NoError(t, err)
	require.Len(t, got, 2)
	for _, id := range []uint{r.profile.ID, other.ID} {
		want, err := r.api.CurrentDraftDigest(ctx, id)
		require.NoError(t, err)
		require.Equal(t, want, got[id])
	}
	require.NotEqual(t, got[r.profile.ID], got[other.ID])
}

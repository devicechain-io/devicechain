// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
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

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The waiting list reads the same rows the approve operations decide on, on the database they run on.
func TestPGAutomationApprovalsWaiting(t *testing.T) {
	r := newPGEnforcementRig(t)
	settings := DefaultReviewPolicySettings()
	protectReviewRig(t, r, settings)
	row := pgEnforcementRun(t, r)
	require.Empty(t, waitingFor(t, r, "creator").Reviews)
	out := waitingFor(t, r, "reviewer")
	require.Len(t, out.Reviews, 1)
	require.Equal(t, row.Token, out.Reviews[0].Review.Token)
	approveRigReview(t, r, row, "reviewer")
	require.Empty(t, waitingFor(t, r, "other").Reviews)

	looser := settings
	looser.Required = false
	view, applied, err := r.api.SetAutomationReviewPolicy(r.ctx, "profile", looser)
	require.NoError(t, err)
	require.False(t, applied)
	require.Empty(t, waitingFor(t, r, "creator").PolicyChanges, "the proposer's own change")
	changes := waitingFor(t, r, "reviewer").PolicyChanges
	require.Len(t, changes, 1)
	require.Equal(t, view.Pending.Token, changes[0].Change.Token)
}

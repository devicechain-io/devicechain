// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Run with DC_IT_PGHOST=127.0.0.1 and DC_IT_PGPORT pointing to PostgreSQL 16 or 17.
func TestOTAReceiptSerializesConcurrentFirstDeliveryOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	a, b := e.replica(), e.replica()
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	req := otaRequest(t, ctx, a, "dev-0", "fw-2")

	replies, errs := concurrentOTAAssignments(ctx, req, a, b)
	require.NotEmpty(t, replies[0].AssignmentToken)
	require.NotEmpty(t, replies[0].AttemptToken)
	for i, reply := range replies {
		require.NoError(t, errs[i])
		require.Equal(t, replies[0], reply)
	}
	var assignments []UpdateAssignment
	require.NoError(t, a.RDB.DB(ctx).Find(&assignments).Error)
	require.Len(t, assignments, 1)
	require.Equal(t, replies[0].AssignmentToken, assignments[0].Token)
	require.Equal(t, []string{"update.assignment"}, e.desired.kinds(t, req.DeviceToken))
}

func TestOTAReceiptReplaysLostReplyAfterTerminalAttemptOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	a, b := e.replica(), e.replica()
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	req := otaRequest(t, ctx, a, "dev-0", "fw-2")
	judgeLostOTAReply(t, ctx, req, a, b)
}

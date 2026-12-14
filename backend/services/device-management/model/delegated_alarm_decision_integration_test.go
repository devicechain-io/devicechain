// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// DC_IT_PGHOST=127.0.0.1, with each contender on its own PostgreSQL pool.
func TestDelegatedAlarmConcurrentDecisionsPostgres(t *testing.T) {
	r, ctx := newDelegatedAlarmPGRig(t)
	r.raise(t, "acme-pump", "decision-race", time.Now().UTC().Truncate(time.Microsecond))
	req := DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{r.alarm(t, "decision-race").Token}}
	preview, err := r.api.PreviewDelegatedAlarmACK(ctx, req)
	require.NoError(t, err)
	row, err := r.api.SubmitDelegatedAlarmACK(ctx, req, "race", preview.Digest)
	require.NoError(t, err)
	raceDelegatedAlarmDecisions(t, r.api.RDB.DB(r.operator), newPostgresRdbManager(t).DB(r.operator), row)
	receipt, err := r.api.DelegatedAlarmProposalByToken(ctx, req.Customer, row.Token)
	require.NoError(t, err)
	require.Contains(t, []string{"APPROVED", "REJECTED"}, receipt.Status)
}

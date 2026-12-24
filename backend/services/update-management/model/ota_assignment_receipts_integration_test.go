// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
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

func TestOTAReceiptRejectsPreviousTenantAfterPurgeOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	receiver := e.replica()
	old := otaRequest(t, ctx, receiver, "dev-0", "fw-2")
	sys := core.WithSystemContext(ctx)
	db := e.mgr.Database
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	epoch := time.Now().UTC().Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(sys, db, plan, e.tenant, epoch, epoch, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(sys, db, plan, e.tenant, epoch, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(sys, db, plan, e.tenant, epoch, nil))

	receiver = e.replica()
	_, err = receiver.AssignWithOTAReceipt(ctx, old)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	residue, err := tenantpurge.Residue(sys, db, plan, e.tenant, epoch)
	require.NoError(t, err)
	require.Zero(t, residue.Rows)
	e.availableArtifact(t, "fw-2", "1.0.0", []byte("replacement firmware"))
	fresh := otaRequest(t, ctx, receiver, "dev-0", "fw-2")
	fresh.TenantEpoch = epoch
	judgeLostOTAReply(t, ctx, fresh, receiver, e.replica())
	_, err = receiver.ReadOTAReceipt(ctx, old)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
}

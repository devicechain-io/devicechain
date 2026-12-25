// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claims_dormant

package model

import (
	"bytes"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/stretchr/testify/require"
)

func TestClaimsV20OTAEffectsDormantPostgres(t *testing.T) {
	e, _, s := assignmentIssuerPG(t)
	closeOTAIssuer(t, e, s)
	api, ctx := e.replica(), e.ctx()
	kp, err := secrets.NewInstanceKeyProvider(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	api.Secrets = secrets.NewStore(e.mgr.Database, kp)
	api.DownloadBaseURL = "https://updates.example.test"
	req := otaRequest(t, ctx, api, "dev-0", "fw-2")

	original := e.mgr.Database.Logger
	trace := rdbtest.NewStatementCounter("control_issuer")
	e.mgr.Database.Logger = trace
	t.Cleanup(func() { e.mgr.Database.Logger = original })
	var previous int64
	// Counts measured against 38088fbf4 with this fixture.
	count := func(effect string, want int64) {
		t.Helper()
		all, issuer := trace.Counts()
		require.Zero(t, issuer, effect)
		require.Equal(t, want, all-previous, effect)
		previous = all
	}

	decision, err := api.AssignWithOTAReceipt(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, decision.AssignmentToken)
	count("receipt and delivery", 25)
	views, err := api.CurrentUpdates(ctx, "dev-0")
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.NoError(t, api.PublishSyncAnswer(ctx, "dev-0", views))
	count("sync", 5)

	grant, err := api.GrantDownload(ctx, "dev-0", decision.AssignmentToken)
	require.NoError(t, err)
	count("grant with cold capability key", 9)
	require.NoError(t, api.PublishGrant(ctx, "dev-0", decision.AssignmentToken, grant))
	count("grant delivery", 0)
	require.Len(t, e.desired.sent, 3)
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The revocations of revocation_key_batch_test.go on PostgreSQL, where the limit is the driver's
// own (rdb.MaxBindParameters) and the kick queue can be written at fleet size: every revoked
// device's session is queued and ended.

func requireKickedFleet(t *testing.T, kicker *togglingKicker, tokens []string) {
	t.Helper()
	kicked := kickedTokens(kicker)
	require.Len(t, kicked, len(tokens))
	for _, tok := range tokens {
		require.True(t, kicked[tok], tok)
	}
}

func TestRevokingAProfileReachesAFleetLargerThanOneStatementCanBindOnPostgres(t *testing.T) {
	f := newPgFixture(t)
	f.profile("pp-1", ProvisionAllowNew)
	_, err := f.register("pp-1", "SN-0", material(0))
	require.NoError(t, err)
	tokens := bulkFleet(t, f.api.RDB.DB(f.ctx), core.DeriveDeviceToken("SN-0", "pv-"), bulkFleetSize-1)
	f.kicker.calls = nil

	n, err := f.api.RevokeProvisionedDevices(f.ctx, "pp-1")
	require.NoError(t, err)
	require.Equal(t, bulkFleetSize, n)
	requireKickedFleet(t, f.kicker, tokens)
	require.Empty(t, f.pendingKicks(), "every kick was confirmed")
}

func TestWithdrawingAnAnchorReachesAFleetLargerThanOneStatementCanBindOnPostgres(t *testing.T) {
	f := newPgFixture(t)
	ca := newRootCA(t, "Fleet Root")
	f.anchor("a", ca)
	f.device("dev-0")
	_, err := f.x509Credential("cred-0", "dev-0", ca, "a", "dev-0")
	require.NoError(t, err)
	tokens := bulkFleet(t, f.api.RDB.DB(f.ctx), "dev-0", bulkFleetSize-1)
	f.kicker.calls = nil

	got, err := f.api.UpdateDeviceTrustAnchor(f.ctx, "a", setEnabled(false))
	require.NoError(t, err)
	require.False(t, got.Enabled)
	requireKickedFleet(t, f.kicker, tokens)
	require.Empty(t, f.pendingKicks(), "every kick was confirmed")
}

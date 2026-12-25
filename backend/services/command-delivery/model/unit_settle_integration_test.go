// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"testing"
	"time"

	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/stretchr/testify/require"
)

func TestReplacementSettlePostgres(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcunitsettle", "send")
	f.request = requests[0]
	f.settlesOnlyOnceSendsEnd(t)
}

func TestUnenforcedClaimsObeyTheReplacementGatePostgres(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcunitclaims", "send")
	f.request = requests[0]
	f.unenforcedClaimsObeyTheGate(t)
}

func TestUnenforcedSettleReadsTheTokenPostgres(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcunitsettletoken", "send")
	f.request = requests[0]
	f.unenforcedSettleReadsTheToken(t)
}

// A reservation still committing when the drain asks must be counted. The drain waits for the
// dispatch gate that the reservation holds.
func TestReplacementSettleWaitsForAReservationPostgres(t *testing.T) {
	f, sys, requests := pgDispatchFixture(t, "dcunitsettlerace", "send")
	f.request, f.primaryDeviceID = requests[0], 42
	send := f.reserve(t)
	b := f.closed(t, 42)
	require.NoError(t, sys.Exec("UPDATE command_dispatch_reservations SET state = 'NOT_SENT'").Error)
	tx := sys.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec("SELECT 1 FROM command_dispatch_gates WHERE tenant_id = 'acme' FOR UPDATE").Error)
	require.NoError(t, tx.Exec(`INSERT INTO command_dispatch_reservations
 (tenant_id,incarnation,request_id,reservation_id,winning_nonce,sequence,command_id,device,attempt,original,state,start_before)
 SELECT tenant_id,incarnation,gen_random_uuid(),gen_random_uuid(),'late',sequence,command_id+1000,device,attempt,original,?,start_before
 FROM command_dispatch_reservations WHERE winning_nonce = ?`, h.Reserved, send.Body.Attempts[0].WinningNonce).Error)
	type answer struct {
		unitswap.Settled
		error
	}
	done := make(chan answer, 1)
	go func() {
		got, err := f.settled(b, func(r *unitswap.Request) { r.Deadline = time.Now().Add(20 * time.Second) })
		done <- answer{got, err}
	}()
	waitForLockWaiters(t, sys, 1)
	require.NoError(t, tx.Commit().Error)
	select {
	case got := <-done:
		require.NoError(t, got.error)
		require.Equal(t, 1, got.Open, "the drain missed a reservation that was committing")
	case <-time.After(30 * time.Second):
		t.Fatal("the drain did not answer")
	}
}

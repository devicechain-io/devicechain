// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/handoff"
)

// The same exchange against stored Postgres rows: times read back from the
// database must still name the attempt the holder was given.
func TestReservedPullThroughTheDispatchStoreOnPostgres(t *testing.T) {
	f, sys, _ := pgDispatchFixture(t, "dcpullstore", "stored")
	fake := &pullHandoffFake{t: t, api: f.API}
	client := PullHandoffClient{Reservations: f.DispatchStore, Proofs: storePullProofs{fake}, Outbox: fake, Binding: f.gate.binding("")}
	w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err := f.API.ServeReservedPull(f.ctx, w, "pump", 0, client)
	require.NoError(t, err)
	require.True(t, started)
	require.Contains(t, w.Body.String(), `"token":"stored"`)
	require.Equal(t, 1, fake.completed)
	var r dispatchReservation
	require.NoError(t, sys.Where("tenant_id = 'acme'").Take(&r).Error)
	require.Equal(t, handoff.HandedOff, r.State)
}

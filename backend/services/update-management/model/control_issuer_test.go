// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
)

func issuerProof(tenant string) cj.ActivationProof {
	return cj.ActivationProof{
		ActivationBinding: cj.ActivationBinding{
			TenantId: tenant, Incarnation: 1, Epoch: 2, Revision: 3,
			RequestID: "request", Target: control.ModeEnforce, ErasureEpoch: new(int64),
		},
		ProofRound: 1, CensusHash: make([]byte, 32),
	}
}

func TestIssuerDormant(t *testing.T) {
	e := newUpdateEnv(t)
	counter := rdbtest.NewStatementCounter("control_issuer")
	e.api.RDB.Database.Logger = counter
	s := e.api.issuers()
	require.False(t, s.enabled)
	ctx := tenantCtx("acme")
	boot := issuerBoot{"pod", "boot"}
	require.NoError(t, s.register(t.Context(), boot, ""))
	p := issuerProof("acme")
	_, err := s.close(ctx, p, []issuerBoot{boot})
	require.Error(t, err)
	_, err = s.idle(ctx, p, 1, nil)
	require.Error(t, err)
	require.Error(t, s.advance(ctx, p, 1, cj.OwnerReleased, issuerWait{}))
	k := issuerScope{TenantId: "acme"}
	require.NoError(t, s.admitInTx(nil, boot, k))
	work, err := s.begin(ctx, boot, k)
	require.NoError(t, err)
	require.Zero(t, work)
	require.NoError(t, s.finish(ctx, work))
	require.NoError(t, e.api.admitUpdate(ctx, "device", "target"))
	all, _ := counter.Counts()
	require.Zero(t, all)
}

func TestIssuerElapsedRequiresBothClocks(t *testing.T) {
	start := time.Now()
	wall := start.UTC()
	f := issuerFence{Generation: 8, BindingHash: []byte("bound"), QuiescedAt: &wall}
	w := issuerWait{binding: "bound", generation: 8, quiesced: wall, sampled: wall, started: start}
	const want = 15*time.Minute + 10*time.Second
	require.False(t, w.elapsed(f, wall.Add(time.Hour), start.Add(want-time.Microsecond)), "a DB jump cannot accelerate link expiry")
	require.False(t, w.elapsed(f, wall.Add(want-time.Microsecond), start.Add(time.Hour)), "a slow DB clock extends the wait")
	require.False(t, w.elapsed(f, wall.Add(-time.Hour), start.Add(time.Hour)))
	require.True(t, w.elapsed(f, wall.Add(want), start.Add(want)))
	f.Generation++
	require.False(t, w.elapsed(f, wall.Add(time.Hour), start.Add(time.Hour)))
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type fakeBarrier struct{ clear, gone atomic.Bool }

func (b *fakeBarrier) Clear(context.Context) bool { return b.clear.Load() && !b.gone.Load() }
func (b *fakeBarrier) Unprovable() bool           { return b.gone.Load() }

// lostReply sends, then fails as a publication whose answer never came.
type lostReply struct {
	*recorder
	barrier *fakeBarrier
	notSent bool
}

func (p *lostReply) PublishDesired(ctx context.Context, token string, body []byte, check func() error) error {
	if !p.notSent {
		if err := p.recorder.PublishDesired(ctx, token, body, check); err != nil {
			return err
		}
	}
	return PublishFailure(p.barrier, p.notSent, errors.New("no answer"))
}

func TestUncertainPublicationIsSettledOnlyByItsOwnSocketPostgres(t *testing.T) {
	for _, tc := range []string{"round trip", "reconnected", "never sent", "shutdown", "shutdown without a round trip"} {
		t.Run(tc, func(t *testing.T) {
			e, a, _ := assignmentIssuerPG(t)
			const id = 11
			e.devices.incarnations = map[string]uint64{e.tenant + "/dev-0": id}
			a.Devices, a.PhysicalUnits = &rolloutUnitLookup{syncDevices: e.devices}, true
			channel := &lostReply{recorder: e.desired, barrier: &fakeBarrier{}, notSent: tc == "never sent"}
			a.Desired = channel
			ctx := e.ctx()
			_, err := a.AssignArtifact(ctx, "dev-0", "fw-2")
			require.NoError(t, err)

			b := unitswap.Binding{Tenant: e.tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: id, Next: 7, Operation: uuid.NewString()}
			closed := func() error { _, err := a.CloseReplacedUnit(ctx, b); return err }
			if tc == "never sent" {
				require.NoError(t, closed(), "nothing left the process, so nothing is owed")
				return
			}
			// Published, and frozen before any round trip: the close waits.
			require.ErrorContains(t, closed(), "not settled")
			a.SettlePublications(ctx)
			require.ErrorContains(t, closed(), "not settled")
			switch tc {
			case "round trip":
				channel.barrier.clear.Store(true)
				a.SettlePublications(context.Background())
				require.NoError(t, closed(), "a late round trip after the device was closed")
			case "shutdown":
				channel.barrier.clear.Store(true)
				require.NoError(t, a.RetireControlIssuer(ctx))
				require.NoError(t, closed())
			case "shutdown without a round trip":
				// The broker does not answer before the shutdown ends: the ticket outlives the process.
				require.NoError(t, a.RetireControlIssuer(ctx))
				require.ErrorContains(t, closed(), "not settled")
			case "reconnected":
				channel.barrier.gone.Store(true)
				a.SettlePublications(ctx)
				channel.barrier.gone.Store(false)
				channel.barrier.clear.Store(true)
				a.SettlePublications(ctx)
				require.ErrorContains(t, closed(), "not settled", "a lost socket is never asked again")
			}
		})
	}
}

// A successor cannot speak for the connection its predecessor published on.
func TestSuccessorStillCountsItsPredecessorsTicketPostgres(t *testing.T) {
	e, a, s := assignmentIssuerPG(t)
	ctx := e.ctx()
	_, err := s.beginWork(ctx, firstIssuer, issuerScope{TenantId: e.tenant}, unitWorkPrefix(11))
	require.NoError(t, err)
	require.NoError(t, s.register(ctx, issuerBoot{firstIssuer.PodUID, "boot2"}, firstIssuer.BootID))
	a.PhysicalUnits = true
	b := unitswap.Binding{Tenant: e.tenant, Incarnation: rdb.TenantIncarnation{Known: true}, DeviceID: 11, Next: 7, Operation: uuid.NewString()}
	_, err = a.CloseReplacedUnit(ctx, b)
	require.ErrorContains(t, err, "not settled")
}

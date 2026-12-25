// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/stretchr/testify/require"
)

// The same uncertain answer under ENFORCE stays unknown and is not re-sent, and
// the SHADOW settlement cannot touch it.
func TestEnforcedUncertainPublishIsNotSentAgainPG(t *testing.T) {
	f, _, requests := pgDispatchFixture(t, "dcshadowenforced", "unsure")
	f.request = requests[0]
	request := f.request.Body
	p, _, _, _ := brokerBoot(t, f, request.Binding)
	client, err := cmddownlink.NewReservationClient(f.DispatchStore, p, BrokerSettlementOutbox{Store: f.DispatchStore})
	require.NoError(t, err)
	reserved, err := client.Reserve(f.ctx, request)
	require.NoError(t, err)
	a := reserved.Attempt()
	require.Error(t, reserved.Send(f.ctx, h.Digest{1}, func(time.Time) (h.Outcome, h.Digest, error) {
		return h.Indeterminate, h.Digest{}, context.DeadlineExceeded
	}))
	late := context.WithValue(f.ctx, shadowDispatchKey{}, shadowDispatch{f.API, cj.ShadowBoot{BootID: a.Holder.BootID}})
	open, err := SettleShadowPublish(late, a.CommandID, a.WinningNonce, context.DeadlineExceeded, false)
	require.Error(t, err)
	require.True(t, open)
	stored, err := storedAttempt(f.db, request.Binding)
	require.NoError(t, err)
	require.Equal(t, h.Unknown, stored.State)
	_, moved, err := f.API.ReleaseClaim(f.ctx, a.CommandID, a.WinningNonce)
	require.NoError(t, err)
	require.False(t, moved)
}

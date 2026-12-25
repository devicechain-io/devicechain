// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"crypto/ed25519"
	"testing"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/stretchr/testify/require"
)

// The owner transport alone does not arm a coordinator to activate: only a Collect does. It can
// still finish a recovery, which needs the signed abort calls and no new receipt.
func TestOwnerTransportWithoutCollectLeavesTheCoordinatorUnarmed(t *testing.T) {
	scan := func(context.Context, string, string) cr.Census { return cr.Census{} }
	capabilities := func(context.Context, string, ...string) cr.Census { return cr.Census{} }
	owners := &cr.Owners{Capabilities: capabilities, Abort: (*cr.OwnerClient)(nil), Registered: registeredFixture}
	c := (&Store{}).Coordinator(scan, owners, fixtureKeys(ed25519.NewKeyFromSeed(make([]byte, 32))), "worker")
	c.canEnforce = true
	require.False(t, c.armed(), "no Collect: not armed")
	require.True(t, c.recoveryArmed(), "recovery needs no Collect")
	bare := (&Store{}).Coordinator(scan, nil, fixtureKeys(ed25519.NewKeyFromSeed(make([]byte, 32))), "worker")
	bare.canEnforce = true
	require.ErrorIs(t, bare.Resume(t.Context()), errActivationFenced, "no transport: nothing resumes")
	owners.Collect = func(context.Context, cr.Census, cj.ActivationProof, cr.Requirement, *cj.ActivationReceipt) (cj.ActivationReceipt, error) {
		return cj.ActivationReceipt{}, errActivationFenced
	}
	c = (&Store{}).Coordinator(scan, owners, fixtureKeys(ed25519.NewKeyFromSeed(make([]byte, 32))), "worker")
	c.canEnforce = true
	require.True(t, c.armed(), "control: with Collect it is armed")
}

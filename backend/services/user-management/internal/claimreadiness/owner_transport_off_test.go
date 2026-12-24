// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"testing"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

// This build does not enforce, so no client exists, no transport is built and nothing can dial.
func TestOwnersAreNotBuiltWhenEnforcementIsOff(t *testing.T) {
	capabilities := func(context.Context, string, ...string) Census { return Census{} }
	client := NewOwnerClient("acme", func(context.Context, cj.ActivationPurpose, []byte) ([]byte, error) { return nil, nil },
		func(context.Context) cj.CollectorKeys { return cj.CollectorKeys{} })
	require.Nil(t, client)
	require.Nil(t, NewOwners(client, capabilities))
	require.Nil(t, NewOwners(&OwnerClient{}, nil), "no capability scan, no transport")

	dialled := 0
	live := &OwnerClient{call: func(context.Context, string, cj.OwnerBoot, cj.CollectorKeys, string, []byte) ([]byte, cj.OwnerBoot, error) {
		dialled++
		return nil, cj.OwnerBoot{}, nil
	}}
	_, err := live.Resolve(t.Context(), Census{Writers: map[string][]Writer{cj.CommandDelivery: {{ExpectedArea: true, Trusted: false, IP: "10.0.0.1"}}}}, cj.ActivationProof{}, cj.CommandDelivery)
	require.ErrorIs(t, err, cj.ErrOwnerProof, "an untrusted pod is never asked")
	_, err = (*OwnerClient)(nil).Registered(t.Context(), Census{}, cj.ActivationProof{})
	require.ErrorIs(t, err, cj.ErrOwnerProof)
	require.Zero(t, dialled)
}

func TestFirstOwnerChoosesTheSameTrustedPodEveryTime(t *testing.T) {
	writers := []Writer{{Name: "a", IP: "10.0.0.1", ExpectedArea: true}, {Name: "b", IP: "bad", ExpectedArea: true, Trusted: true},
		{Name: "c", IP: "10.0.0.3", ExpectedArea: true, Trusted: true}, {Name: "d", IP: "10.0.0.4", ExpectedArea: true, Trusted: true}}
	for range 3 {
		w, ok := firstOwner(writers)
		require.True(t, ok)
		require.Equal(t, "c", w.Name)
	}
	_, ok := firstOwner(writers[:2])
	require.False(t, ok)
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstallFinalRuntimeSession(t *testing.T) {
	a := adoptionCheck{offline: func(context.Context) bool { return true }}
	var r DatabaseReport
	a.checkAfterProof(t.Context(), &r, func() bool { return true })
	require.Empty(t, r.Problems)
	a.checkAfterProof(t.Context(), &r, func() bool { return false })
	require.Equal(t, []string{"another fleet runtime session exists"}, r.Problems)
}

func TestIssuerPinPortRange(t *testing.T) {
	const origin = "https://issuer.example.org"
	pins := IssuerPins{Issuer: origin, DiscoveryURL: origin, JWKSURL: origin, AuthorizationURL: origin, TokenURL: origin}
	for _, port := range []string{"1", "443", "65535"} {
		pins.DiscoveryURL = origin + ":" + port + "/discovery"
		require.NoError(t, pins.ValidateURLs())
	}
	for _, port := range []string{"", "0", "65536", "9999999999999999999999999"} {
		pins.DiscoveryURL = origin + ":" + port + "/discovery"
		err := pins.ValidateURLs()
		require.ErrorContains(t, err, "discovery")
		require.NotContains(t, err.Error(), origin)
	}
}

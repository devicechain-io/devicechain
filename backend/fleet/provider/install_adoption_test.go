// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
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

// The catalog still has the project policy, but retire_once was dropped.
type projectPolicyOnly struct{ table string }

func (projectPolicyOnly) QueryRow(_ context.Context, _ string, args ...any) pgx.Row {
	return projectPolicyOnly{args[0].(string)}
}

func (q projectPolicyOnly) Scan(dest ...any) error {
	if q.table != "provider_placements" {
		return pgx.ErrNoRows
	}
	*dest[0].(*bool) = true
	*dest[1].(*[]string) = []string{adoptionPredicate}
	*dest[2].(*bool) = true
	return nil
}

func TestPlacementMissingRetirePolicy(t *testing.T) {
	var r DatabaseReport
	r.checkScopes(t.Context(), projectPolicyOnly{})
	require.Contains(t, r.Problems, "provider_placements missing or unexpected policy")
}

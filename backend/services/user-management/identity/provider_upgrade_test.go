// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProviderUpgradeVerifiesBoundRealm(t *testing.T) {
	p, _, temporary := realmFixture(t)
	ctx := t.Context()
	require.NoError(t, p.Seed(ctx, "install", temporary, false))
	require.NoError(t, p.VerifyUpgrade(ctx))
	for _, field := range []*string{&p.Cluster, &p.Fingerprint, &p.Binding, &p.Client} {
		old := *field
		*field = "different"
		require.Error(t, p.VerifyUpgrade(ctx))
		*field = old
	}
	require.NoError(t, p.VerifyUpgrade(ctx))
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestKeyTrustRetainsOldKeyAfterRefresh(t *testing.T) {
	old, next := trustKey(t), trustKey(t)
	f := newTrustFixture(t, &old.PublicKey)
	cache, advance := newFixtureTrust(t, KeyTrustConfig{Builtin: &f.pins, Managed: noManagedKeys})
	ctx, mode := t.Context(), IdentityIssuerBuiltin
	oldToken, newToken := f.token(t, old), f.token(t, next)

	require.NoError(t, cache.Refresh(ctx, mode))
	advance(time.Second)
	f.setKeys(t, &old.PublicKey, &next.PublicKey)
	require.NoError(t, cache.verifyFixture(ctx, mode, newToken))
	require.NoError(t, cache.verifyFixture(ctx, mode, oldToken), "the refreshed set keeps the retained key")
}

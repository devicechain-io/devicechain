// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProviderRotateSigner(t *testing.T) {
	ctx := t.Context()
	p, m, temp := realmFixture(t)
	require.NoError(t, p.Seed(ctx, "seed", temp, false))
	before, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	old, done, err := p.ProviderSigner(ctx, "rotate", "", true, false)
	require.NoError(t, err)
	require.False(t, done)
	p.BeforeCommit = func(context.Context) error { return errRealm }
	_, _, err = p.ProviderSigner(ctx, "rotate", old, true, true)
	require.Error(t, err)
	p.BeforeCommit = func(context.Context) error { return nil }
	next, done, err := p.ProviderSigner(ctx, "rotate", old, true, true)
	require.NoError(t, err)
	require.True(t, done)
	require.NotEqual(t, old, next)
	after, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	require.NotEqual(t, before.SessionEpoch, after.SessionEpoch)
	replay, done, err := p.ProviderSigner(ctx, "rotate", old, true, true)
	require.NoError(t, err)
	require.True(t, done)
	require.Equal(t, next, replay)
	last, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	require.Equal(t, after.SessionEpoch, last.SessionEpoch)
	_, _, err = p.ProviderSigner(ctx, "rotate", old, false, true)
	require.Error(t, err)
	_, _, err = p.ProviderSigner(ctx, "other", old, true, true)
	require.Error(t, err)
}

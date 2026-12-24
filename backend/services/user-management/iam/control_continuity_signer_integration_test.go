// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/stretchr/testify/require"
)

// A signing snapshot nested inside the admission transaction (or vice versa)
// would need a second connection, even with no competing worker.
func TestClaimsV20ContinuityOneConnection(t *testing.T) {
	s, mgr, in := iam.ClaimsPostgresForTest(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pool, err := mgr.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	root := make([]byte, 32)
	_, err = rand.Read(root)
	require.NoError(t, err)
	vault, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: base64.StdEncoding.EncodeToString(root)}, mgr.Database)
	require.NoError(t, err)
	keys := identity.NewActivationSigner(mgr, vault)
	c := iam.ArmedCoordinatorForTest(s, keys)
	_, err = c.Request(ctx, in)
	require.NoError(t, err)
	for range 6 {
		require.NoError(t, c.Resume(ctx))
	}
	raw, err := c.ReleasedContinuity(ctx, in.Tenant)
	require.NoError(t, err)
	_, err = keys.Verify(iam.SystemDBForTest(ctx, s), cj.PurposeReleasedContinuity, raw)
	require.NoError(t, err)
}

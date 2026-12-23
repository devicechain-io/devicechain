// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package bootstrap

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestInstanceDatabaseV2PauseRefusesIdleSession(t *testing.T) {
	ctx := t.Context()
	census, _ := superuserConn(t)
	cfg := census.Config()
	require.NoError(t, provePauseSessions(ctx, census, cfg.Database))
	cfg.RuntimeParams = map[string]string{"application_name": "idle-pause-client"}
	idle, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { idle.Close(context.Background()) })
	require.ErrorContains(t, provePauseSessions(ctx, census, cfg.Database), "idle-pause-client")
	require.NoError(t, idle.Close(ctx))
	require.NoError(t, provePauseSessions(ctx, census, cfg.Database))
}

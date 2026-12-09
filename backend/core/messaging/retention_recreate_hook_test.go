// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"testing"
	"time"

	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// The recreate hook is how a route owner learns, BEFORE the stream goes, that a stream it
// carries readings on is about to be recreated. It runs with the drained stream still in
// place, and its stream is the one the migration deletes.
func TestTheRecreateHookRunsBeforeTheStreamIsDeleted(t *testing.T) {
	srv := startEmbeddedServer(t)
	m, reader := replicaManager(t, srv, uniqueArea("recreate-hook"), 2)
	consumeCaptured(t, reader)
	old, err := m.js.StreamInfo(captureStreamOn("test"))
	require.NoError(t, err)

	var seen []string
	m.UseRecreateHook(func(ctx context.Context, stream string) error {
		_, ok := ctx.Deadline()
		require.True(t, ok, "the hook was given no deadline")
		info, err := m.js.StreamInfo(stream)
		require.NoError(t, err, "the stream was already gone when the hook ran")
		require.True(t, info.Created.Equal(old.Created), "the hook ran after the stream was recreated")
		seen = append(seen, stream)
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	require.NoError(t, m.MigratePendingRetention(ctx))
	require.Equal(t, []string{captureStreamOn("test")}, seen)

	info, err := m.js.StreamInfo(captureStreamOn("test"))
	require.NoError(t, err)
	require.Equal(t, nats.WorkQueuePolicy, info.Config.Retention)
}

// A hook that refuses leaves the stream exactly as it was, and the migration reports it: the
// owner could not confirm the invalidation, so the recreate must not happen.
func TestARefusingRecreateHookLeavesTheStreamAlone(t *testing.T) {
	srv := startEmbeddedServer(t)
	m, reader := replicaManager(t, srv, uniqueArea("recreate-hook-refuses"), 2)
	consumeCaptured(t, reader)
	old, err := m.js.StreamInfo(captureStreamOn("test"))
	require.NoError(t, err)

	refused := errors.New("ledger unavailable")
	m.UseRecreateHook(func(context.Context, string) error { return refused })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	require.ErrorIs(t, m.MigratePendingRetention(ctx), refused)

	info, err := m.js.StreamInfo(captureStreamOn("test"))
	require.NoError(t, err)
	require.True(t, info.Created.Equal(old.Created), "the stream was recreated although the hook refused")
	require.Equal(t, nats.LimitsPolicy, info.Config.Retention)
	require.Equal(t, []string{captureSuffix}, m.PendingRetentionMigrations(), "a refused migration is still pending")
}

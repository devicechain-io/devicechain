// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUsageCommandWritersOnPostgres(t *testing.T) {
	base := newPostgresApiOn(t, "dcusagestripes")
	other := batchLockReplica(t, base)
	ctx, cancel := context.WithTimeout(machineryCtx(core.WithTenant(t.Context(), "stripes")), 15*time.Second)
	defer cancel()
	sys := base.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec(`TRUNCATE "command-delivery".tenant_usage_commands, "command-delivery".tenant_usage_command_stripes`).Error)
	// Park a batch after the first chunk has fired its statement trigger.
	parked, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	require.NoError(t, base.RDB.Database.Callback().Create().After("gorm:create").Register("test:park-chunk", func(tx *gorm.DB) {
		if tx.Statement.Table == "commands" && tx.Error == nil && tx.RowsAffected == batchInsertChunk {
			close(parked)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	}))
	done := make(chan error, 1)
	go func() {
		_, err := base.CreateCommandBatch(ctx, batchRequest("fleet", deviceTokens(batchInsertChunk+1)))
		done <- err
	}()
	select {
	case <-parked:
	case err := <-done:
		t.Fatalf("batch finished before first chunk was parked: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	single, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	_, err := other.CreateCommand(single, &CommandCreateRequest{Token: "single", DeviceToken: "outside", Name: "reboot"})
	unblock()
	require.NoError(t, <-done)
	require.NoError(t, err)
	// Simulate yesterday, including a pre-upgrade total. Either pod's
	// coverage UPDATE must fold the stripes exactly once.
	require.NoError(t, sys.Exec(`UPDATE "command-delivery".tenant_usage_command_stripes SET day = CURRENT_DATE - 1`).Error)
	require.NoError(t, sys.Exec(`INSERT INTO "command-delivery".tenant_usage_commands VALUES ('stripes', CURRENT_DATE - 1, 7)`).Error)
	for range 2 {
		require.NoError(t, sys.Exec(`UPDATE "command-delivery".usage_command_coverage SET sealed_through = CURRENT_DATE - 1`).Error)
	}
	var total int64
	require.NoError(t, sys.Raw(`SELECT count FROM "command-delivery".tenant_usage_commands WHERE tenant_id = 'stripes'`).Scan(&total).Error)
	require.EqualValues(t, batchInsertChunk+1+1+7, total)
}

func TestUsageCommandFenceOnPostgres(t *testing.T) {
	base := newPostgresApiOn(t, "dcusagefence")
	other := batchLockReplica(t, base)
	ctx, cancel := context.WithTimeout(machineryCtx(core.WithTenant(t.Context(), "fence")), 10*time.Second)
	defer cancel()
	sys := base.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec(`UPDATE "command-delivery".usage_command_coverage SET sealed_through = NULL`).Error)
	parked, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	isFence := func(tx *gorm.DB) bool {
		return strings.Contains(tx.Statement.SQL.String(), `LOCK TABLE "command-delivery".commands IN SHARE MODE`)
	}
	require.NoError(t, base.RDB.Database.Callback().Raw().After("gorm:raw").Register("test:freeze", func(tx *gorm.DB) {
		if isFence(tx) && tx.Error == nil {
			close(parked)
			<-release
		}
	}))
	var fenced atomic.Bool
	require.NoError(t, other.RDB.Database.Callback().Raw().Before("gorm:raw").Register("test:observe", func(tx *gorm.DB) {
		if isFence(tx) {
			fenced.Store(true)
		}
	}))
	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	done := make(chan error, 1)
	go func() {
		_, err := ReadUsageCommands(ctx, base.RDB, "fence", day, day)
		done <- err
	}()
	select {
	case <-parked:
	case err := <-done:
		t.Fatalf("no fence: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err := ReadUsageCommands(ctx, other.RDB, "fence", day, day)
	require.NoError(t, err)
	require.False(t, fenced.Load())
	start := time.Now()
	_, err = other.CreateCommand(ctx, &CommandCreateRequest{Token: "writer", DeviceToken: "outside", Name: "reboot"})
	require.NoError(t, err)
	require.Less(t, time.Since(start), 4*time.Second)
	unblock()
	require.NoError(t, <-done)
}

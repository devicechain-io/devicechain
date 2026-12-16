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
	require.NoError(t, sys.Exec(`UPDATE "command-delivery".usage_command_coverage SET sealed_through = NULL, drained_through = NULL`).Error)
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

func TestUsageMigrationFrozenAfterTriggerPostgres(t *testing.T) {
	base := newPostgresApiOn(t, "dcusagefreeze")
	writer := batchLockReplica(t, base)
	ctx, cancel := context.WithTimeout(machineryCtx(core.WithTenant(t.Context(), "freeze")), 8*time.Second)
	defer cancel()
	parked, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	require.NoError(t, base.RDB.Database.Callback().Raw().After("gorm:raw").Register("test:freeze-ddl", func(tx *gorm.DB) {
		if tx.Error == nil && strings.Contains(tx.Statement.SQL.String(), "CREATE OR REPLACE TRIGGER count_usage_commands") {
			close(parked)
			<-release
		}
	}))
	done := make(chan error, 1)
	for _, m := range Migrations {
		if m.ID == "20270310120000" {
			go func() { done <- m.Migrate(base.RDB.DB(core.WithSystemContext(ctx))) }()
		}
	}
	select {
	case <-parked:
	case err := <-done:
		t.Fatalf("migration finished before trigger was parked: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	writeCtx, stop := context.WithTimeout(ctx, 4*time.Second)
	defer stop()
	_, err := writer.CreateCommand(writeCtx, &CommandCreateRequest{Token: "writer", DeviceToken: "outside", Name: "reboot"})
	unblock()
	require.NoError(t, err)
	require.Error(t, <-done, "the server must have rolled back the frozen migration")
}

func TestPostgresReadUsageAfterTenantReuse(t *testing.T) {
	api := newPostgresApiOn(t, "dcusagereuse")
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	last := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	first := last.AddDate(0, 0, -2)
	epoch := first.Add(time.Hour)
	completed := epoch.AddDate(0, 0, 1)
	require.NoError(t, db.Exec(`TRUNCATE "command-delivery".tenant_usage_commands,
"command-delivery".tenant_usage_command_stripes, "command-delivery".purged_tenants`).Error)
	require.NoError(t, db.Exec(`UPDATE "command-delivery".usage_command_coverage
SET first_day = ?, sealed_through = ?, drained_through = ?`, first, last, last).Error)
	require.NoError(t, db.Exec(`INSERT INTO "command-delivery".purged_tenants (token, epoch, planted_at, completed_at)
VALUES ('reused', ?, ?, ?)`, epoch, epoch, completed).Error)
	require.NoError(t, db.Exec(`INSERT INTO "command-delivery".tenant_usage_commands (tenant_id, day, count)
VALUES ('reused', ?, 101), ('reused', ?, 52), ('reused', ?, 7)`, first, completed, last).Error)
	report, err := ReadUsageCommands(t.Context(), api.RDB, "reused", first, last)
	require.NoError(t, err)
	require.NotNil(t, report.Epoch)
	require.True(t, report.Epoch.Equal(epoch))
	require.Len(t, report.Days, 1)
	require.Equal(t, last.Format(time.DateOnly), report.Days[0].Day)
	require.EqualValues(t, 7, *report.Days[0].Count)
}

func TestUsageBatchResumePostgres(t *testing.T) {
	base := newPostgresApiOn(t, "dcusagebatch")
	sys := base.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec(`SET TIME ZONE 'UTC'`).Error)
	require.NoError(t, sys.Exec(`TRUNCATE "command-delivery".tenant_usage_commands, "command-delivery".tenant_usage_command_stripes`).Error)
	require.NoError(t, sys.Exec(`UPDATE "command-delivery".usage_command_coverage
		SET first_day = CURRENT_DATE - 2, drained_through = CURRENT_DATE - 1, sealed_through = CURRENT_DATE - 2`).Error)
	require.NoError(t, sys.Exec(`INSERT INTO "command-delivery".tenant_usage_command_stripes
		SELECT 'batch', CURRENT_DATE - 1, i, 1 FROM generate_series(1, 513) i`).Error)
	require.NoError(t, sys.Exec(`INSERT INTO "command-delivery".tenant_usage_command_stripes VALUES ('batch', CURRENT_DATE, 1, 5)`).Error)
	require.NoError(t, sys.Exec(`INSERT INTO "command-delivery".tenant_usage_commands VALUES ('batch', CURRENT_DATE - 1, 7)`).Error)
	require.NoError(t, sys.Transaction(func(tx *gorm.DB) error {
		more, err := foldUsageCommands(tx)
		require.True(t, more)
		return err
	}))
	var partial int64
	require.NoError(t, sys.Raw(`SELECT count FROM "command-delivery".tenant_usage_commands, "command-delivery".usage_command_coverage
		WHERE tenant_id = 'batch' AND day > sealed_through`).Scan(&partial).Error)
	require.EqualValues(t, 519, partial)
	day := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	for range 2 {
		report, err := ReadUsageCommands(t.Context(), base.RDB, "batch", day, day)
		require.NoError(t, err)
		require.Len(t, report.Days, 1)
		require.EqualValues(t, 520, *report.Days[0].Count)
	}
	var open int64
	require.NoError(t, sys.Raw(`SELECT count FROM "command-delivery".tenant_usage_command_stripes WHERE tenant_id = 'batch' AND day = CURRENT_DATE`).Scan(&open).Error)
	require.EqualValues(t, 5, open)
}

// The production sealer resumes a committed drain in batches without asking for SHARE
// again: with a writer holding the commands table, a resume must still finish, while a
// sealer that re-took the lock on every pass would block until the deadline.
func TestUsageSealerResumesInBatchesWithoutShareLockPostgres(t *testing.T) {
	base := newPostgresApiOn(t, "dcusageresume")
	sys := base.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, sys.Exec(`SET TIME ZONE 'UTC'`).Error)
	require.NoError(t, sys.Exec(`TRUNCATE "command-delivery".tenant_usage_commands, "command-delivery".tenant_usage_command_stripes`).Error)
	require.NoError(t, sys.Exec(`UPDATE "command-delivery".usage_command_coverage
		SET first_day = CURRENT_DATE - 3, drained_through = CURRENT_DATE - 1, sealed_through = CURRENT_DATE - 3`).Error)
	// Three batches' worth (512 per pass) so the loop must run more than once.
	require.NoError(t, sys.Exec(`INSERT INTO "command-delivery".tenant_usage_command_stripes
		SELECT 'resume', CURRENT_DATE - 1, i, 2 FROM generate_series(1, 1100) i`).Error)
	require.NoError(t, sys.Exec(`INSERT INTO "command-delivery".tenant_usage_command_stripes VALUES ('resume', CURRENT_DATE, 1, 5)`).Error)

	writer := base.RDB.DB(core.WithSystemContext(t.Context())).Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, writer.Exec(`LOCK TABLE "command-delivery".commands IN ROW EXCLUSIVE MODE`).Error)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	require.NoError(t, sealUsageCommands(ctx, base.RDB))

	var sealed, drained string
	require.NoError(t, sys.Raw(`SELECT sealed_through::text FROM "command-delivery".usage_command_coverage`).Scan(&sealed).Error)
	require.NoError(t, sys.Raw(`SELECT drained_through::text FROM "command-delivery".usage_command_coverage`).Scan(&drained).Error)
	require.Equal(t, drained, sealed, "the resumed drain must be published")
	var total, left, open int64
	require.NoError(t, sys.Raw(`SELECT COALESCE(sum(count), 0) FROM "command-delivery".tenant_usage_commands WHERE tenant_id = 'resume'`).Scan(&total).Error)
	require.NoError(t, sys.Raw(`SELECT count(*) FROM "command-delivery".tenant_usage_command_stripes WHERE tenant_id = 'resume' AND day < CURRENT_DATE`).Scan(&left).Error)
	require.NoError(t, sys.Raw(`SELECT count FROM "command-delivery".tenant_usage_command_stripes WHERE tenant_id = 'resume' AND day = CURRENT_DATE`).Scan(&open).Error)
	require.EqualValues(t, 2200, total)
	require.Zero(t, left)
	require.EqualValues(t, 5, open, "the open day's stripe is never folded")
}

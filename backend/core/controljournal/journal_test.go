// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func journalDB(t *testing.T) *rdb.RdbManager {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&Policy{}, &Row{}))
	return &rdb.RdbManager{Database: db}
}

func TestJournalKeepsTimeoutAndBaselineOutcome(t *testing.T) {
	db := journalDB(t)
	journal := &Journal{db: db}
	row := Row{TenantId: "a", Stage: StageCommandEnqueue, EffectID: "cmd-a", Point: "dim",
		Decision: ClaimReadFailure(context.DeadlineExceeded), Baseline: BaselineCommitted}
	journal.persist(context.Background(), row.TenantId, []Row{row})
	// Retrying the same append after losing its acknowledgement must not change the record.
	row.Decision = control.DecisionFromVerdict(control.Verdict{Outcome: control.OutcomeAdmitted})
	journal.persist(context.Background(), row.TenantId, []Row{row})
	var rows []Row
	require.NoError(t, db.Database.Find(&rows).Error)
	require.Len(t, rows, 1)
	got := rows[0]
	require.Equal(t, control.OutcomeUnknown, got.Decision.Result)
	require.Equal(t, control.ReasonTimeout, got.Decision.Reason)
	require.Empty(t, got.Decision.ClaimToken)
	require.Nil(t, got.Decision.Generation)
	require.Equal(t, control.ModeShadow, got.Mode)
	require.Equal(t, control.ActionContinue, got.Action)
	require.Equal(t, BaselineCommitted, got.Baseline)
	require.Equal(t, control.UnknownDecision(control.ReasonClaimStoreUnavailable), ClaimReadFailure(errors.New("offline")))
}

func TestPolicyReadsAreTenantSpecificAndFailToShadow(t *testing.T) {
	db := journalDB(t)
	for _, p := range []Policy{
		{TenantId: "a", Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: 3},
		{TenantId: "b", Requested: control.Mode("ENFORCE"), Effective: control.Mode("ENFORCE"), Revision: 8},
		{TenantId: "blank", Revision: 1},
	} {
		require.NoError(t, db.Database.Create(&p).Error)
	}
	for _, tc := range []struct {
		tenant string
		rev    int64
		fails  bool
	}{{"a", 3, false}, {"b", 0, true}, {"blank", 0, true}, {"absent", 0, false}} {
		mode, revision, err := readPolicy(core.WithTenant(context.Background(), tc.tenant), db)
		require.Equal(t, control.ModeShadow, mode, tc.tenant)
		require.Equal(t, tc.rev, revision, tc.tenant)
		require.Equal(t, tc.fails, err != nil, tc.tenant)
	}
	require.NoError(t, db.Database.Migrator().DropTable(&Policy{}))
	mode, _, err := readPolicy(core.WithTenant(context.Background(), "a"), db)
	require.Error(t, err)
	require.Equal(t, control.ModeShadow, mode)
}

func TestJournalMaterializesCurrentPolicyWithoutDowngrading(t *testing.T) {
	db := journalDB(t)
	ctx := core.WithTenant(context.Background(), "a")
	source := func(context.Context, string) (Policy, error) {
		return Policy{TenantId: "a", Requested: control.ModeShadow, Effective: control.ModeShadow, Revision: 7}, nil
	}
	j := &Journal{db: db, source: source}
	require.NoError(t, j.refreshPolicy(ctx, "a"))
	mode, revision, err := readPolicy(ctx, db)
	require.NoError(t, err)
	require.Equal(t, control.ModeShadow, mode)
	require.Equal(t, int64(7), revision)
	j.source = func(context.Context, string) (Policy, error) {
		return Policy{TenantId: "a", Requested: control.ModeInherit, Effective: control.ModeShadow, Revision: 6}, nil
	}
	require.NoError(t, db.Database.Model(&Policy{}).Where("tenant_id = ?", "a").Update("synced_at", time.Time{}).Error)
	require.NoError(t, j.refreshPolicy(ctx, "a"))
	_, revision, err = readPolicy(ctx, db)
	require.NoError(t, err)
	require.Equal(t, int64(7), revision)
}

func TestAuditQueueSaturationAndRetryAreBounded(t *testing.T) {
	queue := make(chan Row, 1)
	done := make(chan struct{})
	close(done)
	journal := &Journal{queue: queue, done: done}
	row := Row{TenantId: "a", Stage: StageCommandEnqueue, EffectID: "first"}
	require.True(t, journal.Try(row))
	row.EffectID = "second"
	require.False(t, journal.Try(row))
	require.Equal(t, "first", (<-queue).EffectID)

	attempts := 0
	err := retryAppend(context.Background(), func(context.Context) error {
		attempts++
		return errors.New("offline")
	})
	require.Error(t, err)
	require.Equal(t, 2, attempts)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, journal.Close(ctx))
	require.False(t, journal.Try(row))
}

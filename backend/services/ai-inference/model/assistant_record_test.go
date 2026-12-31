// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-ai-inference/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// checkRecords is run on SQLite here and on PostgreSQL by the integration test.
func checkRecords(t *testing.T, db *gorm.DB) {
	require.NoError(t, rdb.RegisterTenantScoping(db))
	system := core.WithSystemContext(context.Background())
	for range 2 { // and its replay
		require.NoError(t, schema.NewAssistantTurnRecordsMigration().Migrate(db.WithContext(system)))
		require.NoError(t, schema.NewAssistantDailyTurnsMigration().Migrate(db.WithContext(system)))
	}
	api := replica(db)
	acme := core.WithTenant(context.Background(), "acme")
	other := core.WithTenant(context.Background(), "other")
	records := func(ctx context.Context) (out []AssistantTurnRecord) {
		require.NoError(t, db.WithContext(ctx).Order("ended_at").Find(&out).Error)
		return out
	}

	left, cancel := context.WithCancel(acme)
	cancel()
	require.NoError(t, api.RecordAssistantTurn(left, "ada@example.com", "ANSWERED"), "a person who left is recorded too")
	require.NoError(t, api.RecordAssistantTurn(acme, "ada@example.com", "ANSWERED"))
	require.ErrorIs(t, api.RecordAssistantTurn(context.Background(), "ada@example.com", "ANSWERED"), core.ErrNoTenant)
	rows := records(acme)
	require.Len(t, rows, 2)
	require.Equal(t, "ada@example.com", rows[0].AskedBy)
	require.Equal(t, "ANSWERED", rows[0].Outcome)
	require.WithinDuration(t, time.Now(), rows[0].EndedAt, time.Minute)
	require.Empty(t, records(other))

	// "other" asked once, long ago, and never again: its record goes too.
	for ctx, tenant := range map[context.Context]string{acme: "acme", other: "other"} {
		for id, age := range map[string]time.Duration{"old": AssistantRecordRetention + time.Hour, "kept": AssistantRecordRetention - time.Hour} {
			require.NoError(t, db.WithContext(ctx).Create(&AssistantTurnRecord{Id: tenant + id, TenantId: tenant, AskedBy: "bo", EndedAt: time.Now().UTC().Add(-age), Outcome: "FAILED"}).Error)
		}
	}
	require.NoError(t, api.PruneAssistantTurns(context.Background()))
	require.Len(t, records(acme), 3)
	require.Equal(t, "acmekept", records(acme)[0].Id)
	require.Len(t, records(other), 1)
	require.Equal(t, "otherkept", records(other)[0].Id)
}

func TestAssistantRecordsAreKeptThirtyDays(t *testing.T) { checkRecords(t, allowanceDB(t)) }

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestPostgresAlarmClassificationIsolatesTenantFailure(t *testing.T) {
	mgr := newPostgresRdbManager(t)
	db := mgr.Database
	bad := fmt.Sprintf("sweep-alarm-%d-bad", time.Now().UnixNano())
	good := bad + "-healthy"
	rawAlarm(t, db, bad, "blocked", "{}")
	for i := range tenantSweepPageSize + 1 {
		rawAlarm(t, db, good, fmt.Sprintf("page-%d", i), "{}")
	}
	// The first tenant's write fails in PostgreSQL. The second tenant needs two pages.
	require.NoError(t, db.Exec(fmt.Sprintf(`ALTER TABLE "device-management".alarms
		ADD CONSTRAINT sweep_alarm_failure CHECK (tenant_id <> '%s' OR position_derived IS NULL)`, bad)).Error)
	t.Cleanup(func() {
		require.NoError(t, db.Exec(`ALTER TABLE "device-management".alarms DROP CONSTRAINT sweep_alarm_failure`).Error)
		require.NoError(t, db.Exec(`DELETE FROM "device-management".alarms WHERE tenant_id IN ?`, []string{bad, good}).Error)
	})

	n, err := NewApi(mgr).ClassifyUnclassifiedAlarms(context.Background())
	require.ErrorContains(t, err, "sweep_alarm_failure")
	var classified int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".alarms
		WHERE tenant_id = ? AND position_derived IS FALSE AND position_classified_version = contributor_version`, good).Scan(&classified).Error)
	require.EqualValues(t, tenantSweepPageSize+1, classified, "the healthy tenant must commit both pages")
	require.GreaterOrEqual(t, n, classified)
	require.Nil(t, positionOf(t, db, bad, "blocked"))
}

func seedReaperProposal(t *testing.T, mgr *rdb.RdbManager, tenant, token string, expiry time.Time) context.Context {
	t.Helper()
	ctx := core.WithTenant(context.Background(), tenant)
	require.NoError(t, mgr.DB(ctx).Create(&AgentProposal{Record: actiongate.Record{
		Token: token, RequestId: token, Kind: string(actiongate.KindAlarmAck), State: string(actiongate.StateProposed),
		Payload: datatypes.JSON("{}"), TargetSet: datatypes.JSON("[]"), Dependencies: datatypes.JSON("{}"),
		Approvals: datatypes.JSON("[]"), Reasons: datatypes.JSON("[]"), ExpiresAt: expiry,
	}}).Error)
	t.Cleanup(func() {
		require.NoError(t, mgr.DB(ctx).Unscoped().Where("token = ?", token).Delete(&AgentProposal{}).Error)
	})
	return ctx
}

func TestPostgresProposalReaperIsolatesTenantFailure(t *testing.T) {
	mgr := newPostgresRdbManager(t)
	db := mgr.Database
	now, err := rdb.WallNow(db, db.NowFunc)
	require.NoError(t, err)
	badTenant := fmt.Sprintf("sweep-proposal-%d-bad", now.UnixNano())
	bad := seedReaperProposal(t, mgr, badTenant, "due", now.Add(-time.Minute))
	good := seedReaperProposal(t, mgr, badTenant+"-healthy", "due", now.Add(-time.Minute))
	require.NoError(t, db.Exec(fmt.Sprintf(`ALTER TABLE "device-management".agent_proposals
		ADD CONSTRAINT sweep_proposal_failure CHECK (tenant_id <> '%s' OR state <> 'EXPIRED')`, badTenant)).Error)
	t.Cleanup(func() {
		require.NoError(t, db.Exec(`ALTER TABLE "device-management".agent_proposals DROP CONSTRAINT sweep_proposal_failure`).Error)
	})

	api := NewApi(mgr)
	n, err := api.ExpireAgentProposals(core.WithSystemContext(context.Background()))
	require.ErrorContains(t, err, "sweep_proposal_failure")
	healthy, err := api.AgentProposalByToken(good, "due", nil)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExpired), healthy.State, "the healthy tenant must commit")
	require.Positive(t, n)
	blocked, err := api.AgentProposalByToken(bad, "due", nil)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateProposed), blocked.State)
	require.Nil(t, blocked.DecidedAt)
}

func TestPostgresProposalReaperIgnoresFastReplicaClock(t *testing.T) {
	mgr := newPostgresRdbManager(t)
	db := mgr.Database
	now, err := rdb.WallNow(db, db.NowFunc)
	require.NoError(t, err)
	tenant := fmt.Sprintf("sweep-clock-%d", now.UnixNano())
	ctx := seedReaperProposal(t, mgr, tenant, "future", now.Add(30*time.Minute))
	seedReaperProposal(t, mgr, tenant, "due", now.Add(-time.Minute))
	mgr.Database = db.Session(&gorm.Session{NowFunc: func() time.Time { return now.Add(time.Hour) }})

	api := NewApi(mgr)
	_, err = api.ExpireAgentProposals(context.Background())
	require.NoError(t, err)
	future, err := api.AgentProposalByToken(ctx, "future", nil)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateProposed), future.State, "the replica clock must not expire a future proposal")
	require.Nil(t, future.DecidedAt)
	due, err := api.AgentProposalByToken(ctx, "due", nil)
	require.NoError(t, err)
	require.Equal(t, string(actiongate.StateExpired), due.State)
	require.NotNil(t, due.DecidedAt)
	after, err := rdb.WallNow(db, db.NowFunc)
	require.NoError(t, err)
	require.False(t, due.DecidedAt.Before(now) || due.DecidedAt.After(after), "expiry stamp %v is outside database time [%v, %v]", due.DecidedAt, now, after)
	require.True(t, due.UpdatedAt.Equal(*due.DecidedAt))
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAgentProposalsCountAndPageShareSnapshot(t *testing.T) {
	// WAL lets a separate writer commit between COUNT and Find while the
	// reader holds its snapshot on the only connection in its pool.
	dsn := filepath.Join(t.TempDir(), "proposals.db") + "?_pragma=journal_mode(WAL)"
	writer := newProposalRigOn(t, sqlitetest.OpenDSN(t, dsn, nil))
	first := writer.propose(t, rigAgent, clearReq("first", "a1")).Proposal
	db := sqlitetest.OpenDSN(t, dsn, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	conns, err := db.DB()
	require.NoError(t, err)
	conns.SetMaxOpenConns(1)
	// Record the options requested for PostgreSQL while SQLite supplies the snapshot.
	pool := &fleetEvidenceTestPool{DB: conns}
	db.Dialector = fleetEvidenceTestPostgres{db.Dialector}
	db.ConnPool, db.Statement.ConnPool = pool, pool
	api := NewApi(&rdb.RdbManager{Database: db})

	var second *AgentProposal
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:after_proposal_count", func(tx *gorm.DB) {
		if _, count := tx.Statement.Dest.(*int64); count && tx.Statement.Table == "agent_proposals" && second == nil {
			second = writer.propose(t, rigAgent, clearReq("second", "a1")).Proposal
		}
	}))
	ctx, cancel := context.WithTimeout(tenantCtx(rigTenant), 5*time.Second)
	defer cancel()
	criteria := AgentProposalSearchCriteria{Search: actiongate.Search{Kinds: []string{string(actiongate.KindAlarmAck), string(actiongate.KindAlarmClear)}}, Pagination: rdb.Pagination{PageNumber: 1, PageSize: 10}}
	page, err := api.AgentProposals(ctx, criteria, &rigAgent)
	require.NoError(t, err)
	require.NotNil(t, second)
	require.EqualValues(t, 1, page.Pagination.TotalRecords)
	require.Len(t, page.Results, 1)
	require.Equal(t, first.Token, page.Results[0].Token)
	require.Equal(t, []sql.TxOptions{{Isolation: sql.LevelRepeatableRead, ReadOnly: true}}, pool.options)
	require.Zero(t, pool.Stats().WaitCount)

	page, err = api.AgentProposals(ctx, criteria, &rigAgent)
	require.NoError(t, err)
	require.EqualValues(t, 2, page.Pagination.TotalRecords)
	require.Len(t, page.Results, 2)
	require.Equal(t, second.Token, page.Results[0].Token)
	require.Equal(t, first.Token, page.Results[1].Token)
}

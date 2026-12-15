// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAgentProposalsCountAndPageShareSnapshot(t *testing.T) {
	// WAL lets a second connection commit while the reader holds its snapshot.
	dsn := filepath.Join(t.TempDir(), "ledger.db") + "?_pragma=journal_mode(WAL)"
	db := sqlitetest.OpenDSN(t, dsn, nil)
	writer := sqlitetest.OpenDSN(t, dsn, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&AgentProposal{}))
	rig := newCommandRig(t)
	ctx, late := rig.ctx, rig.pending(t)
	api := NewApi(&rdb.RdbManager{Database: db})

	inserted := false
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:after_count", func(q *gorm.DB) {
		if _, counting := q.Statement.Dest.(*int64); counting && !inserted {
			inserted = true
			require.NoError(t, writer.WithContext(ctx).Create(late).Error)
		}
	}))
	page, err := api.AgentProposals(ctx, AgentProposalSearchCriteria{}, &rigAgent)
	require.NoError(t, err)
	require.True(t, inserted)
	require.Zero(t, page.Pagination.TotalRecords)
	require.Empty(t, page.Results, "a proposal committed after COUNT leaked into the page")

	next, err := api.AgentProposals(ctx, AgentProposalSearchCriteria{}, &rigAgent)
	require.NoError(t, err)
	require.EqualValues(t, 1, next.Pagination.TotalRecords)
	require.Len(t, next.Results, 1)
}

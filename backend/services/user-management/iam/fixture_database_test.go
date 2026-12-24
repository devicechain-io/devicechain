// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// The fixture's database must outlive a pooled connection. A bare ":memory:" database belongs to
// one connection: a second connection opened for a concurrent query, or a replacement for one that
// database/sql discarded after a cancelled transaction, sees an empty database and every query
// fails "no such table". That took TestRecoveryFitsTheOwnersReadinessSpacing out of the merge queue.
func TestFixtureDatabaseSurvivesCancelledQueriesAndSecondConnections(t *testing.T) {
	s := newTestStore(t)
	require.NoError(t, s.CreateTenant(t.Context(), &Tenant{Token: "acme"}))
	db := s.sys(t.Context())

	// A transaction whose context ends before it commits has its connection discarded.
	ctx, cancel := context.WithCancel(t.Context())
	tx := db.WithContext(ctx).Begin()
	require.NoError(t, tx.Error)
	cancel()
	_ = tx.Rollback()

	// And two transactions at once need two connections.
	first, second := db.Begin(), db.Begin()
	require.NoError(t, first.Error)
	require.NoError(t, second.Error)
	var n int64
	require.NoError(t, first.Model(&Tenant{}).Count(&n).Error)
	require.EqualValues(t, 1, n)
	require.NoError(t, second.Model(&Tenant{}).Count(&n).Error, "a second connection must see the same tables")
	require.EqualValues(t, 1, n)
	require.NoError(t, first.Rollback().Error)
	require.NoError(t, second.Rollback().Error)

	require.NoError(t, db.Model(&Tenant{}).Count(&n).Error, "the table must survive the discarded connection")
	require.EqualValues(t, 1, n)
}

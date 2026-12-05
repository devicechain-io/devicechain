// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestViewDependencyWalkReachesStackedViews(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{})
	// Supply catalog edges to the same recursive query PostgreSQL uses. The
	// outermost view has two paths to the protected table, and one edge cycles.
	var reached []int
	require.NoError(t, db.Raw(`WITH RECURSIVE
		rels(oid, name) AS (VALUES (1, 'device_states')),
		view_edges(view_oid, referenced_oid) AS (VALUES (2, 1), (3, 2), (4, 3), (4, 2), (2, 4), (5, 6)),`+
		viewDependentsCTE+` SELECT view_oid FROM view_dependents ORDER BY view_oid`).Scan(&reached).Error)
	require.Equal(t, []int{1, 2, 3, 4}, reached)
}

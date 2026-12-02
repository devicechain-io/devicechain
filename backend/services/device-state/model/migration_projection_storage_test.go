// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The three tables the StateProcessor updates per event each get the tuning, qualified by
// the area schema, and the statement is a SET that can be replayed.
func TestProjectionStorageCoversEveryHotTable(t *testing.T) {
	stmts := projectionStorageStatements()
	require.Len(t, stmts, 3)
	for i, table := range []string{"device_states", "latest_measurements", "latest_locations"} {
		require.True(t, strings.HasPrefix(stmts[i], `ALTER TABLE "device-state".`+table+` SET (`), stmts[i])
		require.Contains(t, stmts[i], "fillfactor = 75")
		require.Contains(t, stmts[i], "autovacuum_vacuum_scale_factor = 0")
		require.Contains(t, stmts[i], "autovacuum_vacuum_threshold = 10000")
		require.Contains(t, stmts[i], "autovacuum_vacuum_cost_limit = 2000")
	}
}

// The migration never edits the chain before it: the inactivity alarm time restore
// (20261106120000) and its final pass (20261107120000) follow it, then the incarnation and text
// columns, then the digest, sibling and text storage tuning. The run is located by its first ID
// rather than counted back from the end, so a migration registered later does not move it.
func TestProjectionStorageMigrationOrderIsPreserved(t *testing.T) {
	want := []string{
		"20261104120000", "20261106120000", "20261107120000", "20261115120000",
		"20261123120000", "20261128120000", "20261128120100", "20261128120200",
	}
	at := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == want[0] })
	require.GreaterOrEqual(t, at, 0, "the projection storage migration is in the chain")
	require.GreaterOrEqual(t, len(Migrations)-at, len(want))
	for i, id := range want {
		require.Equal(t, id, Migrations[at+i].ID)
	}
}

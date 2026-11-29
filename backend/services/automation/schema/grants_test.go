// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// The baseline creates none of the area's own tables, so the manifest names exactly the three
// tables core/rdb creates in every area schema, and covers them in both directions. The control
// adds a table the chain could create: it is reported ungranted, and a grant for a table that does
// not exist is reported unknown.
func TestTheManifestCoversTheBaselineExactly(t *testing.T) {
	baseline := []string{rdb.MigrationTableName(Area), "audit_events", rdb.FenceTable}
	ungranted, unknown := ManifestCoverage(baseline, RuntimeGrants)
	require.Empty(t, ungranted)
	require.Empty(t, unknown)

	ungranted, _ = ManifestCoverage(append(slices.Clone(baseline), "intents"), RuntimeGrants)
	require.Equal(t, []string{"intents"}, ungranted, "control: a table with no grant is reported")
	_, unknown = ManifestCoverage(baseline[:2], RuntimeGrants)
	require.Equal(t, []string{rdb.FenceTable}, unknown, "control: a grant naming no table is reported")
}

// Every grant is a row privilege on a table of the area's own schema, and none is DELETE or UPDATE:
// nothing in the baseline is ever changed or removed by a serving pod. The migration table is
// read-only to the runtime role, so it cannot forge an applied chain.
func TestTheManifestGrantsOnlyWhatServingNeeds(t *testing.T) {
	for _, g := range RuntimeGrants {
		require.Empty(t, g.Columns, g.Table)
		for _, p := range g.Privs {
			require.Containsf(t, []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert}, p, "%s: %v", g.Table, p)
		}
		if g.Table == rdb.MigrationTableName(Area) {
			require.Equal(t, []rdb.Priv{rdb.PrivSelect}, g.Privs, "the runtime role must not write the migration table")
		}
	}
	require.Equal(t, "automation", Area)
}

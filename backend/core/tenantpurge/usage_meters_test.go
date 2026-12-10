// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package tenantpurge

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The usage meters' tables are created by a LATER release than these rules. A purge
// worker of this release, running beside the release that creates them, must classify
// every one of them, or it refuses every tenant purge mid-roll. The shapes below are the
// shapes the meters' migrations create: two tenant-free bookkeeping tables, and three
// per-tenant totals swept by their tenant column with no rule of their own.
func TestUsageMeterTablesAreClassifiedAheadOfTheirMigrations(t *testing.T) {
	columns := []column{
		col("device-management", "usage_inventory_seals", "day", "date"),
		col("command-delivery", "usage_command_coverage", "singleton", "boolean"),
		col("command-delivery", "usage_command_coverage", "first_day", "date"),
		col("command-delivery", "usage_command_coverage", "sealed_through", "date"),
	}
	direct := []Table{
		{Schema: "device-management", Name: "tenant_usage_inventory"},
		{Schema: "command-delivery", Name: "tenant_usage_commands"},
		{Schema: "event-management", Name: "tenant_usage_dimensions"},
	}
	for _, table := range direct {
		columns = append(columns,
			col(table.Schema, table.Name, "tenant_id", "character varying"),
			col(table.Schema, table.Name, "day", "date"),
			col(table.Schema, table.Name, "count", "bigint"))
	}
	plan, err := classify(columns, nil, nil)
	require.NoError(t, err)
	require.NoError(t, checkClassified(plan))

	for _, table := range []Table{
		{Schema: "device-management", Name: "usage_inventory_seals"},
		{Schema: "command-delivery", Name: "usage_command_coverage"},
	} {
		e := classOf(t, plan, table.Schema, table.Name)
		require.Equal(t, ClassExempt, e.Class, table.String())
		require.NotEmpty(t, e.Reason, table.String())
	}
	for _, table := range direct {
		e := classOf(t, plan, table.Schema, table.Name)
		require.Equal(t, ClassDirect, e.Class, table.String())
		require.Equal(t, "tenant_id", e.Column, table.String())
	}

	// The rules are exact. The same name in another area, or a near name in the same
	// area, is still unexplained and still stops a purge.
	for _, table := range []Table{
		{Schema: "event-management", Name: "usage_inventory_seals"},
		{Schema: "device-management", Name: "usage_command_coverage"},
		{Schema: "command-delivery", Name: "usage_command_coverage_v2"},
	} {
		plan, err := classify([]column{col(table.Schema, table.Name, "day", "date")}, nil, nil)
		require.NoError(t, err)
		var unclassified *ErrUnclassified
		require.ErrorAs(t, checkClassified(plan), &unclassified, table.String())
		require.Equal(t, table, unclassified.Entries[0].Table)
	}
}

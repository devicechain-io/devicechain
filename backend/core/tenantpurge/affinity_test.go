// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package tenantpurge

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProjectionAffinityTablesAreClassifiedAheadOfMigration(t *testing.T) {
	const schema = "device-state"
	shared := []string{
		"projection_affinity_bootstrap", "projection_affinity_worker_leases",
		"projection_affinity_bucket_leases", "projection_affinity_relay_leases",
		"projection_affinity_relay_progress", "projection_affinity_bucket_checkpoints",
	}
	tenant := []string{"projection_affinity_source_dedup", "projection_affinity_source_dispositions"}
	var columns []column
	for _, table := range shared {
		columns = append(columns, col(schema, table, "id", "bigint"))
	}
	for _, table := range tenant {
		columns = append(columns, col(schema, table, "tenant_id", "text"))
	}
	plan, err := classify(columns, nil, nil)
	require.NoError(t, err)
	require.NoError(t, checkClassified(plan))
	for _, table := range shared {
		e := classOf(t, plan, schema, table)
		require.Equal(t, ClassExempt, e.Class, table)
		require.NotEmpty(t, e.Reason, table)
	}
	for _, table := range tenant {
		e := classOf(t, plan, schema, table)
		require.Equal(t, ClassDirect, e.Class, table)
		require.Equal(t, "tenant_id", e.Column, table)
		require.NotEmpty(t, e.Reason, table)
	}

	// An unreviewed name in the same namespace must still stop a purge. A
	// tenant ledger that loses its tenant column must also fail closed.
	for _, table := range []string{"projection_affinity_unplanned", tenant[0], tenant[1]} {
		plan, err := classify([]column{col(schema, table, "id", "bigint")}, nil, nil)
		require.NoError(t, err)
		var unclassified *ErrUnclassified
		require.ErrorAs(t, checkClassified(plan), &unclassified)
		require.Equal(t, Table{Schema: schema, Name: table}, unclassified.Entries[0].Table)
	}
}

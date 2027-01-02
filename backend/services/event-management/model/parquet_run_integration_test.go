// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
)

func TestIntegrationParquetRunReplay(t *testing.T) {
	m := NewParquetRunsSchema()
	mgr := newPostgresManagerWith(t, freshInstance(t, "itruns"), migrationsBefore(t, m.ID))
	checkParquetRunReplay(t, systemDB(mgr))
}

func TestIntegrationParquetRunActive(t *testing.T) {
	checkParquetActive(t, systemDB(newPostgresManager(t, freshInstance(t, "itactive"))))
}

func TestIntegrationParquetRunMembership(t *testing.T) {
	checkParquetMembership(t, systemDB(newPostgresManager(t, freshInstance(t, "itmember"))))
}

func TestIntegrationParquetRunPurge(t *testing.T) {
	db := systemDB(newPostgresManager(t, freshInstance(t, "itrunpurge")))
	plan, err := tenantpurge.Classify(db.Statement.Context, db)
	require.NoError(t, err)
	for _, name := range []string{"parquet_jobs", "parquet_runs", "parquet_run_markers"} {
		require.Contains(t, plan.OfClass(tenantpurge.ClassDirect), tenantpurge.Entry{
			Table: tenantpurge.Table{Schema: "event-management", Name: name}, Class: tenantpurge.ClassDirect, Column: "tenant_id",
		})
	}
	checkParquetRunPurge(t, db, plan)
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func runFixture(tenant string, cycle time.Time) ParquetRun {
	return ParquetRun{
		TenantId: tenant, ExportID: "x", Revision: 1, DestinationID: "dest",
		Cycle: cycle, State: ParquetRunActive, LeaseOwner: "pod", Epoch: 2,
		LeaseUntil: cycle.Add(time.Minute),
	}
}

func requireParquetConflict(t *testing.T, db *gorm.DB, err error) {
	t.Helper()
	if db.Dialector.Name() == "postgres" {
		require.True(t, rdb.IsUniqueViolation(err), "want unique violation, got %v", err)
	} else {
		require.ErrorContains(t, err, "UNIQUE constraint failed")
	}
}

func checkParquetRunReplay(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, createParquetTables(db))
	m := NewParquetRunsSchema()
	require.NoError(t, m.Migrate(db))
	cycle := time.Now().UTC().Truncate(time.Hour)
	job := ParquetJob{TenantId: "t", ExportID: "x", Revision: 1, DestinationID: "dest",
		Schedule: "HOURLY", NextCycle: cycle.Add(time.Hour)}
	require.NoError(t, db.Create(&job).Error)
	run := runFixture("t", cycle)
	run.State, run.ErrorClass = ParquetRunHold, "CONFLICT"
	require.NoError(t, db.Create(&run).Error)
	require.NotEmpty(t, run.RunID)
	link := ParquetRunMarker{TenantId: "t", ExportID: "x", BatchID: 7, RunID: run.RunID}
	require.NoError(t, db.Create(&link).Error)

	require.NoError(t, m.Migrate(db))
	var got ParquetRun
	require.NoError(t, db.First(&got).Error)
	require.Equal(t, run.State, got.State)
	require.Equal(t, run.Epoch, got.Epoch)
	require.Equal(t, run.ErrorClass, got.ErrorClass)
	require.True(t, run.LeaseUntil.Equal(got.LeaseUntil))
	var saved ParquetRunMarker
	require.NoError(t, db.First(&saved).Error)
	require.Equal(t, link, saved)
	var savedJob ParquetJob
	require.NoError(t, db.First(&savedJob).Error)
	require.True(t, savedJob.NextCycle.Equal(job.NextCycle))
}

func checkParquetActive(t *testing.T, db *gorm.DB) {
	t.Helper()
	cycle := time.Now().UTC().Truncate(time.Hour)
	first := runFixture("a", cycle)
	require.NoError(t, db.Create(&first).Error)
	other := runFixture("b", cycle)
	require.NoError(t, db.Create(&other).Error)
	second := runFixture("a", cycle.Add(time.Hour))
	second.ExportID = "y"
	requireParquetConflict(t, db, db.Create(&second).Error)
	require.NoError(t, db.Model(&first).Update("state", ParquetRunHold).Error)
	requireParquetConflict(t, db, db.Create(&second).Error)
	require.NoError(t, db.Model(&first).Update("state", ParquetRunPublished).Error)
	duplicate := runFixture("a", cycle)
	requireParquetConflict(t, db, db.Create(&duplicate).Error)
	// A backlog larger than one run goes on in the same cycle.
	duplicate.RunID, duplicate.Part, duplicate.State = "", 1, ParquetRunPublished
	require.NoError(t, db.Create(&duplicate).Error)
	require.NoError(t, db.Create(&second).Error)
	require.NotEqual(t, first.RunID, second.RunID)
}

func checkParquetMembership(t *testing.T, db *gorm.DB) {
	t.Helper()
	cycle := time.Now().UTC().Truncate(time.Hour)
	first := runFixture("t", cycle)
	first.State = ParquetRunPublished
	second := runFixture("t", cycle.Add(time.Hour))
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&second).Error)
	link := ParquetRunMarker{TenantId: "t", ExportID: "x", BatchID: 1, RunID: first.RunID}
	require.NoError(t, db.Create(&link).Error)
	link.RunID = second.RunID
	requireParquetConflict(t, db, db.Create(&link).Error)
	link.BatchID++
	require.NoError(t, db.Create(&link).Error)
}

func checkParquetRunPurge(t *testing.T, db *gorm.DB, plan *tenantpurge.Plan) {
	t.Helper()
	for _, tenant := range []string{"gone", "kept"} {
		job := ParquetJob{TenantId: tenant, ExportID: "x", Revision: 1, DestinationID: "dest", Schedule: "DAILY"}
		require.NoError(t, db.Create(&job).Error)
		run := runFixture(tenant, time.Now().UTC().Truncate(time.Hour))
		require.NoError(t, db.Create(&run).Error)
		link := ParquetRunMarker{TenantId: tenant, ExportID: "x", BatchID: 1, RunID: run.RunID}
		require.NoError(t, db.Create(&link).Error)
	}
	_, err := tenantpurge.Sweep(db.Statement.Context, db, plan, "gone", time.Now().UTC(), nil)
	require.NoError(t, err)
	for _, row := range []any{&ParquetJob{}, &ParquetRun{}, &ParquetRunMarker{}} {
		var tenants []string
		require.NoError(t, db.Model(row).Pluck("tenant_id", &tenants).Error)
		require.Equal(t, []string{"kept"}, tenants, "%T", row)
	}
}

func parquetRunDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, createParquetTables(db))
	require.NoError(t, NewParquetRunsSchema().Migrate(db))
	return db
}

func TestParquetRunReplay(t *testing.T) {
	require.Equal(t, "20270622000402", Migrations[migrationPosition(t, NewParquetRunsSchema().ID)].ID)
	checkParquetRunReplay(t, sqlitetest.OpenMemory(t, nil))
}

func TestParquetRunActive(t *testing.T) {
	checkParquetActive(t, parquetRunDB(t))
}

func TestParquetRunMembership(t *testing.T) {
	checkParquetMembership(t, parquetRunDB(t))
}

func TestParquetRunPurge(t *testing.T) {
	db := parquetRunDB(t)
	plan := &tenantpurge.Plan{}
	for _, name := range []string{"parquet_jobs", "parquet_runs", "parquet_run_markers"} {
		require.True(t, db.Migrator().HasColumn(name, "tenant_id"))
		plan.Entries = append(plan.Entries, tenantpurge.Entry{
			Table: tenantpurge.Table{Schema: "main", Name: name}, Class: tenantpurge.ClassDirect, Column: "tenant_id",
		})
	}
	checkParquetRunPurge(t, db, plan)
}

func TestParquetRunVocabulary(t *testing.T) {
	db := parquetRunDB(t)
	job := ParquetJob{TenantId: "t", Schedule: "WEEKLY"}
	require.ErrorContains(t, db.Create(&job).Error, "parquet_jobs_schedule")
	run := runFixture("t", time.Now())
	run.State = "UNKNOWN"
	require.ErrorContains(t, db.Create(&run).Error, "parquet_runs_state")
}

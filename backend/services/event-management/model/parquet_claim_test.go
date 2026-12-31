// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func claimDB(t *testing.T) *gorm.DB {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Migrator().CreateTable(&rdb.PurgedTenant{}))
	require.NoError(t, createParquetTables(db))
	require.NoError(t, NewParquetRunsSchema().Migrate(db))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	return db.WithContext(core.WithSystemContext(t.Context()))
}

func seedClaim(t *testing.T, db *gorm.DB, tenant string, ids ...int64) ParquetClaims {
	t.Helper()
	cycle := time.Now().UTC().Truncate(time.Hour).Add(-500 * 24 * time.Hour)
	require.NoError(t, db.Create(&ParquetExport{TenantId: tenant, Token: "x", Enabled: true, Revision: 1}).Error)
	require.NoError(t, db.Create(&ParquetJob{TenantId: tenant, ExportID: "x", Revision: 1,
		DestinationID: "dest", Schedule: ParquetHourly, NextCycle: cycle}).Error)
	for _, id := range ids {
		require.NoError(t, db.Create(&ParquetMarker{TenantId: tenant, ExportID: "x", BatchID: id, Count: 1}).Error)
	}
	return ParquetClaims{DB: db.WithContext(core.WithTenant(t.Context(), tenant)), page: 1, capacity: 2}
}

func firstClaim(t *testing.T, c ParquetClaims) ParquetRun {
	t.Helper()
	run, err := c.Claim("one")
	require.NoError(t, err)
	require.NotNil(t, run)
	return *run
}

func checkParquetLate(t *testing.T, db *gorm.DB) {
	c := seedClaim(t, db, "a", 20, 30, 40)
	require.NoError(t, db.Create(&ParquetMarker{TenantId: "a", ExportID: "old", BatchID: 1, Count: 1}).Error)
	r := firstClaim(t, c)
	// Batch numbers are allocated before commit.
	require.NoError(t, db.Create(&ParquetMarker{TenantId: "a", ExportID: "x", BatchID: 10, Count: 1}).Error)
	done, err := c.Assign(r)
	require.NoError(t, err)
	require.True(t, done)
	var ids []int64
	require.NoError(t, db.Model(&ParquetRunMarker{}).Where("run_id = ?", r.RunID).Order("batch_id").Pluck("batch_id", &ids).Error)
	require.Equal(t, []int64{10, 20}, ids)
}

func TestParquetLateLowerBatch(t *testing.T) { checkParquetLate(t, claimDB(t)) }

func checkParquetParts(t *testing.T, db *gorm.DB) {
	c := seedClaim(t, db, "a", 1, 2, 3)
	r := firstClaim(t, c)
	done, err := c.Assign(r)
	require.NoError(t, err)
	require.True(t, done)
	var job ParquetJob
	require.NoError(t, db.First(&job).Error)
	require.True(t, job.NextCycle.Equal(r.Cycle))
	require.NoError(t, db.Model(&r).Update("state", ParquetRunPublished).Error)
	second := firstClaim(t, c)
	require.Equal(t, 1, second.Part)
	require.True(t, second.Cycle.Equal(r.Cycle))
	require.NoError(t, db.First(&job).Error)
	require.True(t, job.NextCycle.After(time.Now()))
	require.Zero(t, job.NextCycle.Minute())
	var links []ParquetRunMarker
	require.NoError(t, db.Where("run_id = ?", second.RunID).Find(&links).Error)
	require.Len(t, links, 1)
	require.EqualValues(t, 3, links[0].BatchID)
}

func TestParquetSameCycleParts(t *testing.T) { checkParquetParts(t, claimDB(t)) }

func TestParquetTwoOwners(t *testing.T) {
	c := seedClaim(t, claimDB(t), "a", 1, 2)
	firstClaim(t, c)
	other, err := c.Claim("two")
	require.NoError(t, err)
	require.Nil(t, other)
}

func checkParquetTakeover(t *testing.T, db *gorm.DB) {
	c := seedClaim(t, db, "a", 1, 2)
	old := firstClaim(t, c)
	require.NoError(t, db.Model(&old).Update("lease_until", old.Cycle).Error)
	require.ErrorIs(t, c.Renew(old), ErrParquetLeaseLost)
	got, err := c.Claim("two")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, old.RunID, got.RunID)
	require.Equal(t, old.Epoch+1, got.Epoch)
	var links []ParquetRunMarker
	require.NoError(t, db.Find(&links).Error)
	require.Equal(t, []ParquetRunMarker{{TenantId: "a", ExportID: "x", BatchID: 1, RunID: old.RunID}}, links)
	require.ErrorIs(t, c.Renew(old), ErrParquetLeaseLost)
	_, err = c.Assign(old)
	require.ErrorIs(t, err, ErrParquetLeaseLost)
	require.ErrorIs(t, c.Transition(old, ParquetRunHold, nil, "CONFLICT"), ErrParquetLeaseLost)
	require.NoError(t, c.Renew(*got))
}

func TestParquetTakeover(t *testing.T) { checkParquetTakeover(t, claimDB(t)) }

func TestParquetHold(t *testing.T) {
	db := claimDB(t)
	c := seedClaim(t, db, "a", 1, 2)
	r := firstClaim(t, c)
	require.NoError(t, c.Transition(r, ParquetRunHold, nil, "CONFLICT"))
	require.ErrorIs(t, c.Renew(r), ErrParquetLeaseLost)
	got, err := c.Claim("two")
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestParquetRetry(t *testing.T) {
	db := claimDB(t)
	c := seedClaim(t, db, "a", 1)
	r := firstClaim(t, c)
	retry := time.Now().UTC().Add(time.Hour)
	require.Error(t, c.Transition(r, ParquetRunPublished, nil, "CONFLICT"))
	require.Error(t, c.Transition(r, ParquetRunActive, &retry, "raw detail"))
	require.NoError(t, c.Transition(r, ParquetRunActive, &retry, "TRANSIENT"))
	require.ErrorIs(t, c.Renew(r), ErrParquetLeaseLost)
	got, err := c.Claim("two")
	require.NoError(t, err)
	require.Nil(t, got)
	sys := ParquetClaims{DB: db.WithContext(core.WithSystemContext(t.Context()))}
	due, err := sys.Due(retry, 1)
	require.NoError(t, err)
	require.Equal(t, []string{"a"}, due)
}

func TestParquetFairTurns(t *testing.T) {
	db := claimDB(t)
	a := seedClaim(t, db, "a", 1, 2, 3)
	seedClaim(t, db, "b")
	sys := ParquetClaims{DB: db.WithContext(core.WithSystemContext(t.Context()))}
	for _, tenant := range []string{"a", "b"} {
		due, err := sys.Due(time.Now(), 1)
		require.NoError(t, err)
		require.Equal(t, []string{tenant}, due)
		r := firstClaim(t, a)
		require.NoError(t, db.Model(&r).Update("state", ParquetRunPublished).Error)
	}
	require.NoError(t, db.Model(&ParquetJob{}).Where("tenant_id = ?", "b").Update("schedule", ParquetDaily).Error)
	empty, err := (ParquetClaims{DB: db.WithContext(core.WithTenant(t.Context(), "b"))}).Claim("pod")
	require.NoError(t, err)
	require.Nil(t, empty)
	var job ParquetJob
	require.NoError(t, db.Where("tenant_id = ?", "b").First(&job).Error)
	require.True(t, job.NextCycle.After(time.Now()))
	require.Zero(t, job.NextCycle.UTC().Hour())
}

func TestParquetIdentity(t *testing.T) {
	db := claimDB(t)
	c := seedClaim(t, db, "a", 1)
	r := firstClaim(t, c)
	for _, change := range []func(*ParquetRun){
		func(p *ParquetRun) { p.Epoch++ },
		func(p *ParquetRun) { p.State = ParquetRunHold },
		func(p *ParquetRun) { p.Incarnation = p.Cycle },
		func(p *ParquetRun) { p.ExportID = "old" },
		func(p *ParquetRun) { p.Revision++ },
		func(p *ParquetRun) { p.TenantId = "b" },
		func(p *ParquetRun) { p.LeaseOwner = "other" },
	} {
		stale := r
		change(&stale)
		require.ErrorIs(t, c.Renew(stale), ErrParquetLeaseLost)
	}
	require.NoError(t, db.Model(&ParquetExport{}).Where("tenant_id = ?", "a").Update("enabled", false).Error)
	require.ErrorIs(t, c.Renew(r), ErrParquetLeaseLost)
}

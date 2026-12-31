// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationParquetClaim(t *testing.T) {
	db := systemDB(newPostgresManager(t, freshInstance(t, "itclaim")))
	checkParquetLate(t, db)
	// The pending search must skip an arbitrarily long assigned prefix.
	require.NoError(t, db.Exec(`INSERT INTO parquet_markers
		(tenant_id,export_id,batch_id,earliest,latest,count,assigned)
		SELECT 'a','x',i,now(),now(),1,true FROM generate_series(-100000,-1) i`).Error)
	require.NoError(t, db.Exec("ANALYZE parquet_markers").Error)
	var plan []string
	require.NoError(t, db.Raw(`EXPLAIN (ANALYZE, BUFFERS) SELECT batch_id FROM parquet_markers
		WHERE tenant_id='a' AND export_id='x' AND assigned IS NULL
		ORDER BY batch_id LIMIT 5001 FOR UPDATE NOWAIT`).Scan(&plan).Error)
	require.Contains(t, strings.Join(plan, " "), "idx_parquet_markers_pending")
	checkParquetParts(t, systemDB(newPostgresManager(t, freshInstance(t, "itparts"))))
	checkParquetTakeover(t, systemDB(newPostgresManager(t, freshInstance(t, "ittake"))))
}

func TestIntegrationParquetClaimRace(t *testing.T) {
	db := systemDB(newPostgresManager(t, freshInstance(t, "itrace")))
	c := seedClaim(t, db, "a", 1, 2)
	type result struct {
		run *ParquetRun
		err error
	}
	out := make(chan result, 2)
	claim := func(owner string) {
		run, err := c.Claim(owner)
		out <- result{run, err}
	}
	// The job lock forces real overlap. Both claimers must have acquired
	// their table locks before we let either proceed.
	await := func(tx *gorm.DB, n int) {
		require.Eventually(t, func() bool {
			var count int
			err := tx.Raw(`SELECT count(*) FROM pg_locks WHERE relation = 'parquet_jobs'::regclass
				AND database = (SELECT oid FROM pg_database WHERE datname=current_database())
				AND locktype = 'relation' AND mode = 'RowShareLock' AND pid <> pg_backend_pid()`).Row().Scan(&count)
			return err == nil && count == n
		}, 10*time.Second, 10*time.Millisecond)
	}
	tx := db.Begin()
	defer tx.Rollback()
	require.NoError(t, tx.Exec("SELECT 1 FROM parquet_jobs FOR UPDATE").Error)
	go claim("one")
	go claim("two")
	await(tx, 2)
	require.NoError(t, tx.Commit().Error)
	a, b := <-out, <-out
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	require.NotEqual(t, a.run == nil, b.run == nil)

	plan, err := tenantpurge.Classify(t.Context(), db)
	require.NoError(t, err)
	require.NoError(t, db.Model(&ParquetRun{}).Where("tenant_id = ?", "a").Update("lease_until", time.Now().Add(-time.Hour)).Error)
	tx = db.Begin()
	defer tx.Rollback()
	require.NoError(t, tx.Exec("SELECT 1 FROM parquet_jobs FOR UPDATE").Error)
	go claim("three")
	await(tx, 1)
	_, err = tenantpurge.Sweep(tx.Statement.Context, tx, plan, "a", time.Now().UTC(), nil)
	require.NoError(t, err)
	require.NoError(t, tx.Commit().Error)
	require.ErrorIs(t, (<-out).err, ErrParquetLeaseLost)
	for _, row := range []any{&ParquetRun{}, &ParquetRunMarker{}, &ParquetMarker{}} {
		var count int64
		require.NoError(t, db.Model(row).Count(&count).Error)
		require.Zero(t, count)
	}
}

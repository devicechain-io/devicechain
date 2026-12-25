// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func fleetExecutionV2Postgres(t *testing.T) *gorm.DB {
	t.Helper()
	env := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	dsn := url.URL{Scheme: "postgres", Path: "/postgres", RawQuery: "sslmode=disable&connect_timeout=5",
		Host: net.JoinHostPort(env("DC_IT_PGHOST", "127.0.0.1"), env("DC_IT_PGPORT", "5432")),
		User: url.UserPassword(env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres")),
	}
	open := func() *gorm.DB {
		db, err := gorm.Open(postgres.Open(dsn.String()), &gorm.Config{})
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, pool.Close()) })
		return db
	}
	admin := open()
	name := fmt.Sprintf("dc_fleet_execution_v2_%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec("CREATE DATABASE "+name).Error)
	t.Cleanup(func() { require.NoError(t, admin.Exec("DROP DATABASE "+name).Error) })
	dsn.Path = "/" + name
	dsn.RawQuery += "&search_path=device-management"
	db := open()
	require.NoError(t, db.Exec(`CREATE SCHEMA "device-management"`).Error)
	require.NoError(t, NewFleetOperationsSchema().Migrate(db))
	return db
}

func TestFleetExecutionV2PostgresReplayAndOldShape(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	checkFleetExecutionV2ReplayAndOldShape(t, db)
}

func TestFleetExecutionV2PostgresPurgeLineWriter(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, NewFleetExecutionV2Schema().Migrate(db))
	require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "race", "2")).Error)
	require.NoError(t, insertLn(db, 1, 1, "NULL", "PLANNED"))
	ctx, cancel := context.WithTimeout(core.WithSystemContext(context.Background()), 30*time.Second)
	defer cancel()
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	writer := db.WithContext(ctx).Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	var holder int
	require.NoError(t, writer.Raw("SELECT pg_backend_pid() FROM fleet_operation_lines WHERE operation_id = 1 FOR UPDATE").Scan(&holder).Error)
	require.Positive(t, holder)

	pid := make(chan int, 1)
	done := make(chan error, 1)
	go func() {
		_, err := tenantpurge.Sweep(ctx, db, plan, "acme", time.Now(), func(tx *gorm.DB) error {
			var waiter int
			if err := tx.Raw("SELECT pg_backend_pid()").Scan(&waiter).Error; err != nil {
				return err
			}
			pid <- waiter
			return tx.Exec("SET LOCAL devicechain.attr_purge_tenant = 'acme'").Error
		})
		done <- err
	}()
	var waiter int
	select {
	case waiter = <-pid:
	case err := <-done:
		t.Fatalf("sweep ended before its precondition: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Eventually(t, func() bool {
		var blocked bool
		return writer.Raw("SELECT ? = ANY(pg_blocking_pids(?))", holder, waiter).Scan(&blocked).Error == nil && blocked
	}, 10*time.Second, 10*time.Millisecond)
	// A counters-first sweep now holds the very row the CAS trigger needs.
	cas := writer.Exec("UPDATE fleet_operation_lines SET posting = 'SKIPPED' WHERE operation_id = 1 AND posting = 'PLANNED'")
	require.NoError(t, cas.Error)
	require.EqualValues(t, 1, cas.RowsAffected)
	checkFleetExecutionV2Recount(t, writer, 1)
	require.NoError(t, writer.Commit().Error)
	require.NoError(t, <-done)
	for _, table := range []string{"fleet_operation_lines", "fleet_operation_counters"} {
		var n int64
		require.NoError(t, db.Table(table).Where("tenant_id = ?", "acme").Count(&n).Error)
		require.Zero(t, n, table)
	}
}

func TestFleetExecutionV2PostgresCounters(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "snapshot", "2")).Error)
	require.NoError(t, insertLn(db, 1, 1, "NULL", "PLANNED"))
	migration := NewFleetExecutionV2Schema()
	require.NoError(t, migration.Migrate(db))
	checkFleetExecutionV2Recount(t, db, 1)
	require.NoError(t, migration.Migrate(db))
	checkFleetExecutionV2Recount(t, db, 1)

	for _, wave := range []int32{0, 1} {
		require.NoError(t, db.Create(&fleetExecutionV2Wave{TenantId: "acme", OperationId: 1, WaveNo: wave, FrozenSize: 3}).Error)
	}
	// The pre-wave line can be moved into wave zero without changing the operation total.
	require.NoError(t, db.Exec(`UPDATE fleet_operation_lines SET wave_no = 0 WHERE operation_id = 1`).Error)
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_lines (tenant_id, operation_id, ordinal, wave_no, posting, settlement, refused_at_plan, code)
VALUES ('acme', 1, 2, 0, 'POSTED', NULL, false, ''),
       ('acme', 1, 3, 1, 'POSTED', 'AMBIGUOUS', false, 'NO_EVIDENCE'),
       ('acme', 1, 4, 1, 'POSTED', NULL, false, ''),
       ('acme', 1, 5, 1, 'POSTED', 'AMBIGUOUS', false, 'NO_EVIDENCE'),
       ('acme', 1, 6, NULL, 'REFUSED', NULL, true, ''),
       ('acme', 1, 7, NULL, 'REFUSED', NULL, false, '')`).Error)
	checkFleetExecutionV2Recount(t, db, 1)
	// Protocol 2 cannot use the service's settling/resolution entry points yet.
	// Exercise the winning and losing database CAS directly.
	rollback := errors.New("roll back the line CAS")
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec(`UPDATE fleet_operation_lines SET posting = 'POSTED' WHERE operation_id = 1 AND ordinal = 1 AND posting = 'PLANNED'`).Error)
		checkFleetExecutionV2Recount(t, tx, 1)
		return rollback
	}), rollback)
	checkFleetExecutionV2Recount(t, db, 1)

	const settle = `UPDATE fleet_operation_lines SET settlement = 'FAILED', evidence_revision = 5
WHERE operation_id = 1 AND ordinal = 2 AND posting = 'POSTED' AND settlement IS NULL AND evidence_revision IS NULL`
	for _, won := range []int64{1, 0} {
		res := db.Exec(settle)
		require.NoError(t, res.Error)
		require.Equal(t, won, res.RowsAffected)
		checkFleetExecutionV2Recount(t, db, 1)
	}
	resolved := db.Exec(`UPDATE fleet_operation_lines SET settlement = 'RESOLVED_FAILED', resolution_id = 8
WHERE operation_id = 1 AND ordinal = 3 AND posting = 'POSTED' AND settlement = 'AMBIGUOUS' AND redacted_at IS NULL AND code <> 'TARGET_ERASED'`)
	require.NoError(t, resolved.Error)
	require.EqualValues(t, 1, resolved.RowsAffected)
	checkFleetExecutionV2Recount(t, db, 1)

	// Pre-upgrade foreground erasure knows nothing about waves or counters.
	require.NoError(t, db.Exec(`UPDATE fleet_operation_lines SET redacted_at = clock_timestamp(), code = 'TARGET_ERASED',
  posting = CASE WHEN posting = 'PLANNED' THEN 'SKIPPED' ELSE posting END,
  settlement = CASE WHEN posting = 'POSTED' THEN 'AMBIGUOUS' ELSE settlement END
WHERE operation_id = 1 AND ordinal IN (1, 4, 5) AND redacted_at IS NULL`).Error)
	checkFleetExecutionV2Recount(t, db, 1)
	require.NoError(t, db.Exec(`DELETE FROM fleet_operation_lines WHERE operation_id = 1 AND ordinal IN (2, 7)`).Error)
	checkFleetExecutionV2Recount(t, db, 1)

	// Old retention can delete a dropped snapshot header without touching its totals.
	require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "drop", "2")).Error)
	require.NoError(t, insertLn(db, 2, 1, "NULL", "PLANNED"))
	require.NoError(t, db.Exec(`DELETE FROM fleet_operation_lines WHERE operation_id = 2`).Error)
	checkFleetExecutionV2Recount(t, db, 2)
	require.NoError(t, db.Exec(`DELETE FROM fleet_operations WHERE id = 2`).Error)
	var leftover int64
	require.NoError(t, db.Model(&fleetExecutionV2Counter{}).Where("operation_id = 2").Count(&leftover).Error)
	require.Zero(t, leftover)

	// A delete that reaches the waves before the lines (a tenant purge walks its tables in
	// catalog order, and only some purge plans set the marker) must not be refused for the
	// wave it already removed.
	require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "waves-first", "2")).Error)
	require.NoError(t, db.Create(&fleetExecutionV2Wave{TenantId: "acme", OperationId: 3, WaveNo: 0, FrozenSize: 1}).Error)
	require.NoError(t, insertLn(db, 3, 1, "NULL", "PLANNED"))
	require.NoError(t, db.Exec(`UPDATE fleet_operation_lines SET wave_no = 0 WHERE operation_id = 3`).Error)
	require.NoError(t, db.Exec(`DELETE FROM fleet_operation_waves WHERE operation_id = 3`).Error)
	require.NoError(t, db.Exec(`DELETE FROM fleet_operation_lines WHERE operation_id = 3`).Error)
	require.NoError(t, db.Exec(`DELETE FROM fleet_operations WHERE id = 3`).Error)
	for _, table := range []string{"fleet_operation_counters", "fleet_operation_waves"} {
		require.NoError(t, db.Table(table).Where("operation_id = 3").Count(&leftover).Error)
		require.Zero(t, leftover, table)
	}

	require.Error(t, db.Exec(`INSERT INTO fleet_operation_lines (tenant_id, operation_id, ordinal, wave_no, posting)
VALUES ('acme', 1, 8, 99, 'PLANNED')`).Error)
	var nonexistent int64
	require.NoError(t, db.Table("fleet_operation_lines").Where("operation_id = 1 AND ordinal = 8").Count(&nonexistent).Error)
	require.Zero(t, nonexistent, "a counter write failing must roll back the line")
	checkFleetExecutionV2Recount(t, db, 1)

	ctx := core.WithSystemContext(context.Background())
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	res, err := tenantpurge.Sweep(ctx, db, plan, "acme", time.Now(), nil)
	require.NoError(t, err)
	require.True(t, res.Complete())
	for table, want := range map[string]int64{"fleet_operation_counters": 1, "fleet_operation_lines": 5, "fleet_operation_waves": 2} {
		var n int64
		require.NoError(t, db.Table(table).Where("tenant_id = ?", "acme").Count(&n).Error)
		require.Zero(t, n, table)
		for _, item := range res.Tables {
			if item.Table.Name == table {
				require.Equal(t, tenantpurge.ClassDirect, item.Class)
				n = item.Rows
			}
		}
		require.Equal(t, want, n, table)
	}
}

func TestFleetExecutionV2PostgresBackfillsMixedHistoricalLines(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	want := seedFleetExecutionV2History(t, db)
	require.NoError(t, NewFleetExecutionV2Schema().Migrate(db))
	require.Equal(t, want, readFleetExecutionV2Counter(t, db, "acme", 1).Buckets)
}

func TestFleetExecutionV2PostgresReplayPreservesProtocolTwoCounter(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	want := seedFleetExecutionV2History(t, db)
	migration := NewFleetExecutionV2Schema()
	require.NoError(t, migration.Migrate(db))
	require.Equal(t, want, readFleetExecutionV2Counter(t, db, "acme", 1).Buckets)
	require.NoError(t, db.Exec(`UPDATE fleet_operation_counters SET plan_generation = 3 WHERE tenant_id = 'acme' AND operation_id = 1`).Error)
	updated := db.Exec(`UPDATE fleet_operation_lines SET posting = 'POSTED' WHERE tenant_id = 'acme' AND operation_id = 1 AND ordinal = 1`)
	require.NoError(t, updated.Error)
	require.EqualValues(t, 1, updated.RowsAffected)
	want.Planned--
	want.Posted++
	want.AwaitingEvidence++
	require.NoError(t, migration.Migrate(db))
	counter := readFleetExecutionV2Counter(t, db, "acme", 1)
	require.EqualValues(t, 3, counter.PlanGeneration)
	require.Equal(t, want, counter.Buckets)
}

func TestFleetExecutionV2PostgresRejectsMoveToMissingWave(t *testing.T) {
	db := fleetExecutionV2PostgresWithWaveLine(t)
	want := fleetExecutionV2Buckets{Planned: 1}
	requireFleetExecutionV2WaveZeroCounts(t, db, "acme", 1, want)

	result := db.Exec(`UPDATE fleet_operation_lines SET wave_no = 99 WHERE tenant_id = 'acme' AND operation_id = 1 AND ordinal = 1`)
	require.ErrorContains(t, result.Error, "missing fleet operation wave for line counter delta")
	var waveNo int32
	line := db.Raw(`SELECT wave_no FROM fleet_operation_lines WHERE tenant_id = 'acme' AND operation_id = 1 AND ordinal = 1`).Scan(&waveNo)
	require.NoError(t, line.Error)
	require.EqualValues(t, 1, line.RowsAffected)
	require.Zero(t, waveNo)
	requireFleetExecutionV2WaveZeroCounts(t, db, "acme", 1, want)
}

func TestFleetExecutionV2PostgresPurgeMarkerOnlySkipsMarkedTenant(t *testing.T) {
	db := fleetExecutionV2PostgresWithWaveLine(t)
	betaOperation := strings.Replace(fmt.Sprintf(protocolInsert, "beta-wave", "2"), "'acme'", "'beta'", 1)
	require.NoError(t, db.Exec(betaOperation).Error)
	seedFleetExecutionV2WaveLine(t, db, "beta", 2)
	planned := fleetExecutionV2Buckets{Planned: 1}
	requireFleetExecutionV2WaveZeroCounts(t, db, "acme", 1, planned)
	requireFleetExecutionV2WaveZeroCounts(t, db, "beta", 2, planned)

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec(`SELECT set_config(?, 'acme', true)`, attrprotocol.PurgeTenantSetting).Error)
		deleted := tx.Exec(`DELETE FROM fleet_operation_lines WHERE tenant_id IN ('acme', 'beta')`)
		require.NoError(t, deleted.Error)
		require.EqualValues(t, 2, deleted.RowsAffected)
		requireFleetExecutionV2WaveZeroCounts(t, tx, "acme", 1, planned)
		requireFleetExecutionV2WaveZeroCounts(t, tx, "beta", 2, fleetExecutionV2Buckets{})
		return nil
	}))
}

func TestFleetExecutionV2PostgresHeaderDeleteCleansEmptyWave(t *testing.T) {
	db := fleetExecutionV2PostgresWithWaveLine(t)
	deleted := db.Exec(`DELETE FROM fleet_operation_lines WHERE tenant_id = 'acme' AND operation_id = 1`)
	require.NoError(t, deleted.Error)
	require.EqualValues(t, 1, deleted.RowsAffected)
	requireFleetExecutionV2WaveZeroCounts(t, db, "acme", 1, fleetExecutionV2Buckets{})
	deleted = db.Exec(`DELETE FROM fleet_operations WHERE tenant_id = 'acme' AND id = 1`)
	require.NoError(t, deleted.Error)
	require.EqualValues(t, 1, deleted.RowsAffected)
	for _, table := range []string{"fleet_operation_counters", "fleet_operation_waves"} {
		var count int64
		require.NoError(t, db.Table(table).Where("tenant_id = 'acme' AND operation_id = 1").Count(&count).Error)
		require.Zero(t, count, table)
	}
}

func TestFleetExecutionV2PostgresWaveTracksDispatchAndPostingUnknown(t *testing.T) {
	db := fleetExecutionV2PostgresWithWaveLine(t)
	requireFleetExecutionV2WaveZeroCounts(t, db, "acme", 1, fleetExecutionV2Buckets{Planned: 1})
	for _, step := range []struct {
		posting string
		want    fleetExecutionV2Buckets
	}{
		{"DISPATCHING", fleetExecutionV2Buckets{Dispatching: 1}},
		{"POSTING_UNKNOWN", fleetExecutionV2Buckets{PostingUnknown: 1}},
	} {
		updated := db.Exec(`UPDATE fleet_operation_lines SET posting = ? WHERE tenant_id = 'acme' AND operation_id = 1 AND ordinal = 1`, step.posting)
		require.NoError(t, updated.Error)
		require.EqualValues(t, 1, updated.RowsAffected)
		requireFleetExecutionV2WaveZeroCounts(t, db, "acme", 1, step.want)
	}
}

func seedFleetExecutionV2History(t *testing.T, db *gorm.DB) fleetExecutionV2Buckets {
	t.Helper()
	require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "historical", "2")).Error)
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_lines (tenant_id, operation_id, ordinal, posting, settlement, refused_at_plan)
VALUES ('acme', 1, 1, 'PLANNED', NULL, false),
       ('acme', 1, 2, 'POSTED', NULL, false),
       ('acme', 1, 3, 'POSTED', 'FAILED', false),
       ('acme', 1, 4, 'REFUSED', NULL, false)`).Error)
	return fleetExecutionV2Buckets{Planned: 1, Posted: 2, Refused: 1, PostTimeRefusals: 1, AwaitingEvidence: 1, Failures: 2}
}

func fleetExecutionV2PostgresWithWaveLine(t *testing.T) *gorm.DB {
	t.Helper()
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, NewFleetExecutionV2Schema().Migrate(db))
	require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "wave", "2")).Error)
	seedFleetExecutionV2WaveLine(t, db, "acme", 1)
	return db
}

func seedFleetExecutionV2WaveLine(t *testing.T, db *gorm.DB, tenant string, operation int64) {
	t.Helper()
	require.NoError(t, db.Create(&fleetExecutionV2Wave{TenantId: tenant, OperationId: operation, WaveNo: 0, FrozenSize: 1}).Error)
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_lines (tenant_id, operation_id, ordinal, wave_no, posting)
VALUES (?, ?, 1, 0, 'PLANNED')`, tenant, operation).Error)
}

func readFleetExecutionV2Counter(t *testing.T, db *gorm.DB, tenant string, operation int64) fleetExecutionV2Counter {
	t.Helper()
	var counter fleetExecutionV2Counter
	require.NoError(t, db.Where("tenant_id = ? AND operation_id = ?", tenant, operation).Take(&counter).Error)
	return counter
}

func requireFleetExecutionV2WaveZeroCounts(t *testing.T, db *gorm.DB, tenant string, operation int64, want fleetExecutionV2Buckets) {
	t.Helper()
	require.Equal(t, want, readFleetExecutionV2Counter(t, db, tenant, operation).Buckets, "operation totals for %s/%d", tenant, operation)
	var wave fleetExecutionV2Wave
	require.NoError(t, db.Where("tenant_id = ? AND operation_id = ? AND wave_no = 0", tenant, operation).Take(&wave).Error)
	require.Equal(t, want, wave.Buckets, "wave zero for %s/%d", tenant, operation)
}

func checkFleetExecutionV2Recount(t *testing.T, db *gorm.DB, operation int64) {
	t.Helper()
	checkFleetRecount(t, db, operation, false)
}

func checkFleetRecount(t *testing.T, db *gorm.DB, operation int64, striped bool) {
	t.Helper()
	var lines []struct {
		ID            int64
		WaveNo        sql.NullInt32
		Posting       string
		Settlement    sql.NullString
		Code          string
		RefusedAtPlan bool
	}
	require.NoError(t, db.Table("fleet_operation_lines").Where("tenant_id = ? AND operation_id = ?", "acme", operation).Find(&lines).Error)
	buckets := func(wave sql.NullInt32, stripe int16) (out fleetExecutionV2Buckets) {
		for _, line := range lines {
			if stripe >= 0 && line.ID%16 != int64(stripe) {
				continue
			}
			if wave.Valid && line.WaveNo != wave {
				continue
			}
			switch line.Posting {
			case "PLANNED":
				out.Planned++
			case "POSTED":
				out.Posted++
				switch {
				case !line.Settlement.Valid && line.Code != "TARGET_ERASED":
					out.AwaitingEvidence++
				case line.Settlement.String == "FAILED":
					out.Failures++
				case line.Settlement.String == "AMBIGUOUS" && line.Code != "TARGET_ERASED":
					out.Ambiguities++
				}
			case "REFUSED":
				out.Refused++
				if !line.RefusedAtPlan {
					out.PostTimeRefusals++
					out.Failures++
				}
			case "SKIPPED":
				out.Skipped++
			case "CANCELLED":
				out.Cancelled++
			case "DISPATCHING":
				out.Dispatching++
			case "POSTING_UNKNOWN":
				out.PostingUnknown++
			}
		}
		return out
	}
	if striped {
		var rows []fleetStripedRow
		require.NoError(t, db.Where("tenant_id = ? AND operation_id = ?", "acme", operation).Find(&rows).Error)
		require.Len(t, rows, 16*3)
		for _, row := range rows {
			wave := sql.NullInt32{Int32: row.WaveNo, Valid: row.WaveNo != -1}
			require.Equal(t, buckets(wave, row.Stripe), fleetExecutionV2Buckets(row.Buckets), "stripe %d wave %d", row.Stripe, row.WaveNo)
		}
		return
	}
	var totals fleetExecutionV2Counter
	require.NoError(t, db.Where("tenant_id = ? AND operation_id = ?", "acme", operation).Take(&totals).Error)
	require.Equal(t, buckets(sql.NullInt32{}, -1), totals.Buckets, "operation totals")
	var waves []fleetExecutionV2Wave
	require.NoError(t, db.Where("tenant_id = ? AND operation_id = ?", "acme", operation).Find(&waves).Error)
	for _, wave := range waves {
		require.Equal(t, buckets(sql.NullInt32{Int32: wave.WaveNo, Valid: true}, -1), wave.Buckets, "wave %d", wave.WaveNo)
	}
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

// Execute the production signed-delta query, including its key ordering.
// The old operation also uses protocol 2, but has no wave or stripe split.
func TestFleetStripedTransitionOrder(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	for _, stmt := range []string{
		`ATTACH DATABASE ':memory:' AS "device-management"`,
		`CREATE TABLE "device-management".fleet_operations
(tenant_id text, id integer, driver_protocol integer, dispatch text)`,
		`INSERT INTO "device-management".fleet_operations VALUES
('a',1,2,'RUNNING'), ('a',2,2,'READY'), ('a',3,1,'READY')`,
		`CREATE TABLE "device-management".fleet_operation_formats (tenant_id text, operation_id integer)`,
		`INSERT INTO "device-management".fleet_operation_formats VALUES ('a',2),('other',1)`,
		`CREATE TABLE old_lines (id integer, tenant_id text, operation_id integer, wave_no integer,
posting text, settlement text, refused_at_plan boolean, code text)`,
		`CREATE TABLE new_lines AS SELECT * FROM old_lines`,
		`INSERT INTO old_lines VALUES (31,'a',2,0,'PLANNED',NULL,false,''), (16,'a',2,0,'POSTED',NULL,false,'')`,
		`INSERT INTO new_lines VALUES
(31,'a',2,1,'REFUSED',NULL,false,''), (16,'a',2,0,'POSTED','FAILED',false,''),
(7,'a',1,NULL,'PLANNED',NULL,false,''), (8,'a',1,NULL,'PLANNED',NULL,false,''),
(9,'a',3,NULL,'PLANNED',NULL,false,'')`,
	} {
		require.NoError(t, db.Exec(stmt).Error)
	}
	type delta struct {
		OperationId int64
		Fmt         int16
		Stripe      int16
		WaveNo      sql.NullInt32
		Buckets     fleetStripedBuckets `gorm:"embedded"`
	}
	var got []delta
	require.NoError(t, db.Raw(fleetStripedDeltaPrefix+fleetExecutionV2UpdateRows+fleetStripedDeltaSuffix).Scan(&got).Error)
	var total sql.NullInt32
	zero := sql.NullInt32{Valid: true}
	one := sql.NullInt32{Int32: 1, Valid: true}
	settled := fleetStripedBuckets{AwaitingEvidence: -1, Failures: 1}
	refused := fleetStripedBuckets{Refused: 1, Failures: 1, PostTimeRefusals: 1}
	require.Equal(t, []delta{
		{1, 0, 0, total, fleetStripedBuckets{Planned: 2}},
		{2, 1, 0, total, settled},
		{2, 1, 0, zero, settled},
		{2, 1, 15, total, fleetStripedBuckets{Planned: -1, Refused: 1, PostTimeRefusals: 1, Failures: 1}},
		{2, 1, 15, zero, fleetStripedBuckets{Planned: -1}},
		{2, 1, 15, one, refused},
	}, got)

	// Lines 16 and 32 share stripe 0 and wave 0. Each must count, not each distinct
	// change: equal deltas in one group are what a batch cancellation produces.
	for _, stmt := range []string{
		"DELETE FROM old_lines", "DELETE FROM new_lines",
		`INSERT INTO old_lines VALUES (32,'a',2,0,'PLANNED',NULL,false,''), (16,'a',2,0,'PLANNED',NULL,false,'')`,
		`INSERT INTO new_lines VALUES (16,'a',2,0,'CANCELLED',NULL,false,''), (32,'a',2,0,'CANCELLED',NULL,false,'')`,
	} {
		require.NoError(t, db.Exec(stmt).Error)
	}
	for _, tc := range []struct {
		rows string
		want fleetStripedBuckets
	}{
		{fleetExecutionV2UpdateRows, fleetStripedBuckets{Planned: -2, Cancelled: 2}},
		{fleetExecutionV2InsertRows, fleetStripedBuckets{Cancelled: 2}},
		{fleetExecutionV2DeleteRows, fleetStripedBuckets{Planned: -2}},
	} {
		got = nil
		require.NoError(t, db.Raw(fleetStripedDeltaPrefix+tc.rows+fleetStripedDeltaSuffix).Scan(&got).Error)
		require.Equal(t, []delta{{2, 1, 0, total, tc.want}, {2, 1, 0, zero, tc.want}}, got)
	}

	t.Run("line IDs wrap independently of wave", func(t *testing.T) {
		require.NoError(t, db.Exec("DELETE FROM new_lines").Error)
		require.NoError(t, db.Exec(`INSERT INTO new_lines VALUES
(47,'a',2,0,'PLANNED',NULL,false,''), (63,'a',2,1,'PLANNED',NULL,false,''),
(64,'a',2,1,'PLANNED',NULL,false,'')`).Error)
		var got []delta
		require.NoError(t, db.Raw(fleetStripedDeltaPrefix+fleetExecutionV2InsertRows+fleetStripedDeltaSuffix).Scan(&got).Error)
		planned := fleetStripedBuckets{Planned: 1}
		require.Equal(t, []delta{
			{2, 1, 0, total, planned},
			{2, 1, 0, one, planned},
			{2, 1, 15, total, fleetStripedBuckets{Planned: 2}},
			{2, 1, 15, zero, planned},
			{2, 1, 15, one, planned},
		}, got)
	})

	t.Run("running posters in one wave target disjoint rows", func(t *testing.T) {
		require.NoError(t, db.Exec(`UPDATE "device-management".fleet_operations SET dispatch='RUNNING' WHERE id=2`).Error)
		for _, id := range []int{49, 50} {
			require.NoError(t, db.Exec("DELETE FROM old_lines").Error)
			require.NoError(t, db.Exec("DELETE FROM new_lines").Error)
			require.NoError(t, db.Exec("INSERT INTO old_lines VALUES (?,'a',2,0,'PLANNED',NULL,false,'')", id).Error)
			require.NoError(t, db.Exec("INSERT INTO new_lines VALUES (?,'a',2,0,'POSTED',NULL,false,'')", id).Error)
			var got []delta
			require.NoError(t, db.Raw(fleetStripedDeltaPrefix+fleetExecutionV2UpdateRows+fleetStripedDeltaSuffix).Scan(&got).Error)
			change := fleetStripedBuckets{Planned: -1, Posted: 1, AwaitingEvidence: 1}
			stripe := int16(id - 48)
			require.Equal(t, []delta{{2, 1, stripe, total, change}, {2, 1, stripe, zero, change}}, got)
		}
	})
}

func TestFleetStripedMigrationBoundaries(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewFleetOperationsSchema().Migrate(db))
	require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "old", "2")).Error)
	for range 2 {
		require.NoError(t, NewFleetStripedAccountingSchema().Migrate(db))
	}
	require.False(t, db.Migrator().HasColumn("fleet_operations", "accounting_format"))
	var n int64
	require.NoError(t, db.Table("fleet_operation_formats").Count(&n).Error)
	require.Zero(t, n)
	require.Contains(t, fleetStripedAccountingSteps[0], fleetAccountingFormatGuardTrigger)
	require.NotContains(t, fleetStripedAccountingSteps[0], fleetStripedAccountingFunction)
	require.Contains(t, fleetStripedAccountingSteps[1], fleetStripedAccountingFunction)
}

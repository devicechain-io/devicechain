// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestFleetExecutionV2ReplayAndOldShapeInserts(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewFleetOperationsSchema().Migrate(db))
	checkFleetExecutionV2ReplayAndOldShape(t, db)
	// SQLite places the schema qualifier on the index. This fixture's table is in main.
	index := strings.Replace(fleetExecutionV2PlannedIndex, `"device-management".`, "", 1)
	require.NoError(t, db.Exec(index).Error)
	require.NoError(t, db.Exec(index).Error)
	var keys []string
	require.NoError(t, db.Raw(`SELECT name FROM pragma_index_info('ix_fleet_lines_wave_due') ORDER BY seqno`).Scan(&keys).Error)
	require.Equal(t, []string{"tenant_id", "operation_id", "wave_no", "next_attempt_at", "ordinal"}, keys)
}

func TestFleetExecutionV2PlannedIndexIncludesWaveZero(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewFleetOperationsSchema().Migrate(db))
	require.NoError(t, NewFleetExecutionV2Schema().Migrate(db))
	require.NoError(t, insertOp(db, "wave-zero", "READY"))
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_lines (tenant_id, operation_id, ordinal, posting, wave_no)
VALUES ('acme', 1, 1, 'PLANNED', 0)`).Error)
	index := strings.Replace(fleetExecutionV2PlannedIndex, `"device-management".`, "", 1)
	require.NoError(t, db.Exec(index).Error)

	var ordinals []int32
	require.NoError(t, db.Raw(`SELECT ordinal FROM fleet_operation_lines INDEXED BY ix_fleet_lines_wave_due
WHERE tenant_id = 'acme' AND operation_id = 1 AND posting = 'PLANNED' AND wave_no IS NOT NULL AND wave_no = 0`).Scan(&ordinals).Error)
	require.Equal(t, []int32{1}, ordinals)
}

func checkFleetExecutionV2ReplayAndOldShape(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, insertOp(db, "before-expand", "READY"))
	require.NoError(t, insertLn(db, 1, 1, "NULL", "PLANNED"))

	migration := NewFleetExecutionV2Schema()
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, insertOp(db, "after-expand", "READY"))
	require.NoError(t, insertLn(db, 2, 1, "NULL", "PLANNED"))
	require.NoError(t, db.Create(&fleetExecutionV2Counter{TenantId: "acme", OperationId: 1, PlanGeneration: 3}).Error)
	require.NoError(t, migration.Migrate(db))

	var lines []fleetExecutionV2Line
	require.NoError(t, db.Find(&lines).Error)
	require.Equal(t, []fleetExecutionV2Line{{ImageVersion: 1}, {ImageVersion: 1}}, lines)
	var headers []fleetExecutionV2Header
	require.NoError(t, db.Find(&headers).Error)
	require.Equal(t, []fleetExecutionV2Header{{}, {}}, headers)
	var counters []fleetExecutionV2Counter
	require.NoError(t, db.Find(&counters).Error)
	require.Equal(t, []fleetExecutionV2Counter{{TenantId: "acme", OperationId: 1, PlanGeneration: 3}}, counters)
}

func TestFleetExecutionV2InterruptedMigrationReplays(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewFleetOperationsSchema().Migrate(db))
	interrupted := errors.New("interrupted before wave creation")
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:interrupt_wave_ddl", func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.SQL.String(), "CREATE TABLE `fleet_operation_waves`") {
			_ = tx.AddError(interrupted)
		}
	}))
	require.ErrorIs(t, NewFleetExecutionV2Schema().Migrate(db), interrupted)
	// Each table expands in a transaction of its own, so no step holds one fleet table's lock
	// while it waits for another's. What committed stays, and the replay finishes the rest.
	require.True(t, db.Migrator().HasTable(&fleetExecutionV2Counter{}))
	require.True(t, db.Migrator().HasColumn(&fleetExecutionV2Header{}, "active_wave"))
	require.True(t, db.Migrator().HasColumn(&fleetExecutionV2Line{}, "image_version"))
	require.False(t, db.Migrator().HasTable(&fleetExecutionV2Wave{}))
	require.NoError(t, db.Callback().Raw().Remove("test:interrupt_wave_ddl"))
	require.NoError(t, NewFleetExecutionV2Schema().Migrate(db))
	require.True(t, db.Migrator().HasTable(&fleetExecutionV2Wave{}))
}

// Exercise the migration's transaction boundaries in the untagged suite. SQLite
// records each PostgreSQL statement as a row in the transaction that issued it.
type fleetExecutionV2RecordingDialect struct{ gorm.Dialector }

func (fleetExecutionV2RecordingDialect) Name() string { return "postgres" }

func TestFleetExecutionV2BackfillErrorRollsBackLineStep(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewFleetOperationsSchema().Migrate(db))
	require.NoError(t, db.Exec("CREATE TABLE applied (statement text)").Error)
	db.Dialector = fleetExecutionV2RecordingDialect{db.Dialector}
	interrupted := errors.New("interrupted backfill")
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:record_fleet_step", func(tx *gorm.DB) {
		statement := tx.Statement.SQL.String()
		if statement == fleetExecutionV2Backfill {
			_ = tx.AddError(interrupted)
			return
		}
		for _, step := range fleetExecutionV2Steps {
			if slices.Contains(step, statement) {
				tx.Statement.SQL.Reset()
				tx.Statement.SQL.WriteString("INSERT INTO applied VALUES (?)")
				tx.Statement.Vars = []any{statement}
				return
			}
		}
	}))

	require.ErrorIs(t, NewFleetExecutionV2Schema().Migrate(db), interrupted)
	var applied []string
	require.NoError(t, db.Raw("SELECT statement FROM applied ORDER BY rowid").Scan(&applied).Error)
	require.Equal(t, fleetExecutionV2Steps[0], applied, "only the header step should have committed")
}

func TestFleetExecutionV2TenantKeysUseVarchar(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=127.0.0.1"), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	require.NoError(t, err)
	for _, tc := range []struct {
		model any
		keys  []string
	}{
		{&fleetExecutionV2Counter{}, []string{"tenant_id", "operation_id"}},
		{&fleetStripedFormat{}, []string{"tenant_id", "operation_id"}},
		{&fleetStripedRow{}, []string{"tenant_id", "operation_id", "stripe", "wave_no"}},
		{&fleetExecutionV2Wave{}, []string{"tenant_id", "operation_id", "wave_no"}},
	} {
		stmt := &gorm.Statement{DB: db}
		require.NoError(t, stmt.Parse(tc.model))
		require.Equal(t, tc.keys, stmt.Schema.PrimaryFieldDBNames)
		require.Equal(t, "varchar(128)", db.Migrator().FullDataTypeOf(stmt.Schema.LookUpField("tenant_id")).SQL)
	}
}

func TestFleetExecutionV2SignedDeltasAndKeyOrder(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Exec(`ATTACH DATABASE ':memory:' AS "device-management"`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE "device-management".fleet_operations
		(tenant_id varchar(128), id bigint, driver_protocol integer)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO "device-management".fleet_operations VALUES
		('acme', 1, 2), ('acme', 2, 2), ('acme', 3, 1), ('beta', 0, 2), ('acme', 5, 3)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE changed
		(tenant_id varchar(128), operation_id bigint, wave_no integer, posting varchar(24),
		 settlement varchar(24), refused_at_plan boolean, code varchar(64), direction integer)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO changed VALUES
		('beta', 0, NULL, 'PLANNED', NULL, false, '', 1),
		('acme', 2, 2, 'POSTED', NULL, false, '', -1),
		('acme', 2, 2, 'POSTED', 'FAILED', false, '', 1),
		('acme', 2, 1, 'POSTED', 'AMBIGUOUS', false, 'NO_EVIDENCE', -1),
		('acme', 2, 1, 'POSTED', 'RESOLVED_FAILED', false, 'NO_EVIDENCE', 1),
		('acme', 2, 0, 'POSTED', 'AMBIGUOUS', false, 'NO_EVIDENCE', -1),
		('acme', 2, 0, 'POSTED', 'AMBIGUOUS', false, 'TARGET_ERASED', 1),
		('acme', 1, NULL, 'PLANNED', NULL, false, '', -1),
		('acme', 1, NULL, 'REFUSED', NULL, false, '', 1),
		('acme', 1, NULL, 'REFUSED', NULL, true, '', 1),
		('acme', 1, NULL, 'DISPATCHING', NULL, false, '', 1),
		('acme', 1, NULL, 'POSTING_UNKNOWN', NULL, false, '', 1),
		('acme', 1, NULL, 'CANCELLED', NULL, false, '', 1),
		('acme', 1, NULL, 'SKIPPED', NULL, false, '', 1),
		('acme', 3, NULL, 'PLANNED', NULL, false, '', 1),
		('acme', 5, NULL, 'PLANNED', NULL, false, '', 1),
		('beta', 2, NULL, 'PLANNED', NULL, false, '', 1)`).Error)
	type delta struct {
		TenantId    string
		OperationId int64
		WaveNo      sql.NullInt32
		Buckets     fleetExecutionV2Buckets `gorm:"embedded"`
	}
	var deltas []delta
	require.NoError(t, db.Raw(fleetExecutionV2DeltaPrefix+"SELECT * FROM changed"+fleetExecutionV2DeltaSuffix).Scan(&deltas).Error)
	require.Equal(t, []delta{
		{TenantId: "acme", OperationId: 1, Buckets: fleetExecutionV2Buckets{
			Planned: -1, Refused: 2, Dispatching: 1, PostingUnknown: 1, Cancelled: 1, Skipped: 1, PostTimeRefusals: 1, Failures: 1,
		}},
		{TenantId: "acme", OperationId: 2, Buckets: fleetExecutionV2Buckets{AwaitingEvidence: -1, Failures: 1, Ambiguities: -2}},
		{TenantId: "acme", OperationId: 2, WaveNo: sql.NullInt32{Int32: 0, Valid: true}, Buckets: fleetExecutionV2Buckets{Ambiguities: -1}},
		{TenantId: "acme", OperationId: 2, WaveNo: sql.NullInt32{Int32: 1, Valid: true}, Buckets: fleetExecutionV2Buckets{Ambiguities: -1}},
		{TenantId: "acme", OperationId: 2, WaveNo: sql.NullInt32{Int32: 2, Valid: true}, Buckets: fleetExecutionV2Buckets{AwaitingEvidence: -1, Failures: 1}},
		{TenantId: "beta", OperationId: 0, Buckets: fleetExecutionV2Buckets{Planned: 1}},
	}, deltas)

	// Evaluate the actual trigger transition queries. A lost CAS has two empty
	// transition relations. A winning update contributes NEW minus OLD once.
	require.NoError(t, db.Exec(`CREATE TABLE old_lines AS
SELECT tenant_id, operation_id, wave_no, posting, settlement, refused_at_plan, code FROM changed WHERE false`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE new_lines AS SELECT * FROM old_lines`).Error)
	deltas = nil
	require.NoError(t, db.Raw(fleetExecutionV2DeltaPrefix+fleetExecutionV2UpdateRows+fleetExecutionV2DeltaSuffix).Scan(&deltas).Error)
	require.Empty(t, deltas)
	require.NoError(t, db.Exec(`INSERT INTO old_lines VALUES ('acme', 1, NULL, 'POSTED', NULL, false, '')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO new_lines VALUES ('acme', 1, NULL, 'POSTED', 'FAILED', false, '')`).Error)
	for _, tc := range []struct {
		source string
		want   fleetExecutionV2Buckets
	}{
		{fleetExecutionV2InsertRows, fleetExecutionV2Buckets{Posted: 1, Failures: 1}},
		{fleetExecutionV2UpdateRows, fleetExecutionV2Buckets{AwaitingEvidence: -1, Failures: 1}},
		{fleetExecutionV2DeleteRows, fleetExecutionV2Buckets{Posted: -1, AwaitingEvidence: -1}},
	} {
		deltas = nil
		require.NoError(t, db.Raw(fleetExecutionV2DeltaPrefix+tc.source+fleetExecutionV2DeltaSuffix).Scan(&deltas).Error)
		require.Equal(t, []delta{{TenantId: "acme", OperationId: 1, Buckets: tc.want}}, deltas)
	}
}

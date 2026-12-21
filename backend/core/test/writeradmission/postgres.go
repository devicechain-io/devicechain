// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Package writeradmission exercises both owners against the same PostgreSQL
// interleavings. It only runs in disposable integration databases.
//
// Pattern-exempt: test-only witnesses for the owner admission migrations.
package writeradmission

import (
	"database/sql"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// v1.18 refreshPolicyFor assigns these four columns even on a same-revision
// refresh. A late refresh can change synced_at without moving the revision.
const legacyUpsert = `INSERT INTO control_admission_policies
 (tenant_id,requested,effective,revision,synced_at)
 VALUES ('peer','INHERIT','SHADOW',1,clock_timestamp())
 ON CONFLICT (tenant_id) DO UPDATE SET requested=excluded.requested,
 effective=excluded.effective,revision=excluded.revision,synced_at=excluded.synced_at
 WHERE control_admission_policies.revision <= excluded.revision`

func checkMajor(t *testing.T, db *gorm.DB) {
	t.Helper()
	var major int
	require.NoError(t, db.Raw("SELECT current_setting('server_version_num')::int / 10000").Scan(&major).Error)
	require.Contains(t, []int{16, 17}, major)
	if want := os.Getenv("DC_IT_PGMAJOR"); want != "" {
		require.Equal(t, want, strconv.Itoa(major))
	}
}

// Compatibility keeps a prepared legacy upsert and a business write warm
// across installation. The purge must remove only the victim's rows.
func Compatibility(t *testing.T, db *gorm.DB, install func(), write func(*gorm.DB, int), area string) {
	t.Helper()
	checkMajor(t, db)
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("PREPARE legacy_refresh AS "+legacyUpsert).Error)
		defer conn.Exec("DEALLOCATE legacy_refresh")
		for n := 1; n <= 3; n++ {
			if n == 2 {
				install()
			}
			result := conn.Exec("EXECUTE legacy_refresh")
			require.NoError(t, result.Error)
			require.EqualValues(t, 1, result.RowsAffected)
			write(conn, n)
		}
		return nil
	}))
	require.NoError(t, db.Exec(`INSERT INTO control_admission_policies (tenant_id,requested,effective,revision)
 VALUES ('victim','SHADOW','SHADOW',7)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO control_writer_generations SELECT rolname,oid,3,NULL FROM pg_roles WHERE rolname=session_user`).Error)
	ctx := db.Statement.Context
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	var direct []string
	for _, entry := range plan.OfClass(tenantpurge.ClassDirect) {
		if entry.Table.Schema == area && entry.Column == "tenant_id" {
			direct = append(direct, entry.Table.Name)
		}
	}
	require.Subset(t, direct, []string{"control_writer_admission", "control_writer_generations"})
	now := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(ctx, db, plan, "victim", now, now, nil)
	require.NoError(t, err)
	_, err = tenantpurge.Sweep(ctx, db, plan, "victim", now, nil)
	require.NoError(t, err)
	require.NoError(t, tenantpurge.LiftFence(ctx, db, plan, "victim", now, nil))
	var ok bool
	require.NoError(t, db.Raw(`SELECT NOT EXISTS (SELECT FROM control_admission_policies WHERE tenant_id='victim')
 AND EXISTS (SELECT FROM control_admission_policies WHERE tenant_id='peer' AND revision=1 AND effective='SHADOW')
 AND EXISTS (SELECT FROM control_writer_admission WHERE minimum_protocol=0 AND generation=1 AND raised_at IS NULL AND tenant_id IS NULL)
 AND EXISTS (SELECT FROM control_writer_generations WHERE role_name=session_user AND protocol=3 AND tenant_id IS NULL)`).Scan(&ok).Error)
	require.True(t, ok)
}

// Catalog plants each defect in isolation and rolls it back before the next.
func Catalog(t *testing.T, db *gorm.DB, check func(*gorm.DB) error) {
	t.Helper()
	checkMajor(t, db)
	for _, plant := range []string{
		"ALTER TABLE control_admission_policies DISABLE TRIGGER dc_admit_control_writer",
		"ALTER TABLE control_activation_undo ENABLE TRIGGER dc_admit_control_writer",
		"DROP TRIGGER dc_admit_control_writer ON control_activation_aborts",
		"CREATE OR REPLACE TRIGGER dc_admit_control_writer BEFORE INSERT ON control_activation_stages FOR EACH STATEMENT EXECUTE FUNCTION dc_admit_control_writer(); ALTER TABLE control_activation_stages ENABLE ALWAYS TRIGGER dc_admit_control_writer",
		"CREATE OR REPLACE FUNCTION dc_admit_control_writer() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog AS $$BEGIN RETURN NULL; END$$",
		"GRANT UPDATE ON control_writer_admission TO PUBLIC",
		"GRANT INSERT(protocol) ON control_writer_generations TO PUBLIC",
		"GRANT EXECUTE ON FUNCTION dc_admit_control_writer() TO PUBLIC",
		"ALTER TABLE control_writer_generations ALTER COLUMN tenant_id TYPE text",
	} {
		require.NoError(t, check(db))
		tx := db.Begin()
		require.NoError(t, tx.Error)
		require.NoError(t, tx.Exec(plant).Error)
		err := check(tx)
		require.NoError(t, tx.Rollback().Error)
		require.ErrorContains(t, err, "catalog", plant)
	}
	require.NoError(t, check(db))
}

const raise = "UPDATE control_writer_admission SET minimum_protocol=3"

// Race tests both orders. The first writer holds the share lock past its
// statement. The next writer has a snapshot before the raise and waits on it.
func Race(t *testing.T, db *gorm.DB, replay func(), protected []string) {
	t.Helper()
	checkMajor(t, db)
	first := db.Begin()
	require.NoError(t, first.Error)
	defer first.Rollback()
	require.NoError(t, first.Exec(legacyUpsert).Error)
	busy := db.Begin()
	require.NoError(t, busy.Error)
	defer busy.Rollback()
	require.NoError(t, busy.Exec("SET LOCAL lock_timeout='150ms'").Error)
	require.True(t, rdb.IsLockNotAvailable(busy.Exec(raise).Error), "raise passed an admitted writer")
	require.NoError(t, busy.Rollback().Error)
	require.NoError(t, first.Commit().Error)
	const projection = "SELECT revision,synced_at FROM control_admission_policies WHERE tenant_id='peer' AND effective='SHADOW'"
	var before, after time.Time
	var revision int
	require.NoError(t, db.Raw(projection).Row().Scan(&revision, &before))

	admin := db.Begin()
	require.NoError(t, admin.Error)
	defer admin.Rollback()
	require.NoError(t, admin.Exec(raise).Error)
	type waiter struct {
		level  sql.IsolationLevel
		result chan error
	}
	var waits []waiter
	for _, level := range []sql.IsolationLevel{sql.LevelReadCommitted, sql.LevelRepeatableRead, sql.LevelSerializable} {
		tx := db.Begin(&sql.TxOptions{Isolation: level})
		require.NoError(t, tx.Error)
		var pid int
		require.NoError(t, tx.Raw("SELECT pg_backend_pid() FROM control_writer_admission WHERE minimum_protocol=0").Row().Scan(&pid))
		done := make(chan error, 1)
		go func() {
			err := tx.Exec(legacyUpsert).Error
			tx.Rollback()
			done <- err
		}()
		waits = append(waits, waiter{level, done})
		require.Eventually(t, func() bool {
			var blocked bool
			return admin.Raw("SELECT pg_backend_pid() = ANY(pg_blocking_pids(?))", pid).Scan(&blocked).Error == nil && blocked
		}, 5*time.Second, 10*time.Millisecond, level.String())
	}
	require.NoError(t, admin.Commit().Error)
	for _, w := range waits {
		want := "40001"
		if w.level == sql.LevelReadCommitted {
			want = "DCA01"
		}
		select {
		case err := <-w.result:
			require.Equal(t, want, rdb.SQLState(err), "%s: %v", w.level, err)
		case <-time.After(5 * time.Second):
			t.Fatalf("blocked %s upsert", w.level)
		}
	}
	var stamp time.Time
	require.NoError(t, db.Raw("SELECT raised_at FROM control_writer_admission WHERE generation=1 AND minimum_protocol=3").Row().Scan(&stamp))
	require.False(t, stamp.IsZero())
	for _, stmt := range []string{"UPDATE control_writer_admission SET minimum_protocol=0", "DELETE FROM control_writer_admission", "TRUNCATE control_writer_admission"} {
		require.Equal(t, "DCA02", rdb.SQLState(db.Exec(stmt).Error), stmt)
	}
	for _, table := range protected {
		require.Equal(t, "DCA01", rdb.SQLState(db.Exec("DELETE FROM "+table+" WHERE false").Error), table)
	}
	require.NoError(t, db.Exec(`INSERT INTO control_writer_generations SELECT rolname,oid,2,NULL FROM pg_roles WHERE rolname=session_user`).Error)
	require.Equal(t, "DCA01", rdb.SQLState(db.Exec(legacyUpsert).Error))
	require.NoError(t, db.Exec("UPDATE control_writer_generations SET protocol=3, principal=1::oid").Error)
	require.Equal(t, "DCA01", rdb.SQLState(db.Exec(legacyUpsert).Error))
	require.NoError(t, db.Exec("UPDATE control_writer_generations SET principal=(SELECT oid FROM pg_roles WHERE rolname=session_user)").Error)
	replay()
	require.NoError(t, db.Raw(projection).Row().Scan(&revision, &after))
	require.Equal(t, 1, revision)
	require.Equal(t, before, after)
	require.NoError(t, db.Exec(legacyUpsert).Error)
	// A registration change must UPDATE the singleton even at a fixed floor.
	// Locking it alone lets the old strict snapshot keep its revoked mapping.
	for _, level := range []sql.IsolationLevel{sql.LevelRepeatableRead, sql.LevelSerializable} {
		tx := db.Begin(&sql.TxOptions{Isolation: level})
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		require.NoError(t, tx.Exec("SELECT 1 FROM control_writer_admission").Error)
		require.NoError(t, db.Exec("UPDATE control_writer_generations SET protocol=2").Error)
		err := tx.Exec(legacyUpsert).Error
		require.NoError(t, tx.Rollback().Error)
		require.Equal(t, "40001", rdb.SQLState(err), "revoked writer admitted at %s: %v", level, err)
		require.NoError(t, db.Exec("UPDATE control_writer_generations SET protocol=3").Error)
	}
	var ok bool
	require.NoError(t, db.Raw("SELECT minimum_protocol=3 AND generation=8 AND raised_at=? FROM control_writer_admission", stamp).Scan(&ok).Error)
	require.True(t, ok)
}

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
	"fmt"
	"os"
	"strconv"
	"strings"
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
	nonOwner(t, db)
}

// nonOwner writes a guarded table at floor 0 as a role that holds DML on it
// and nothing on the interlock. The guard reads the floor as its owner, so the
// write is admitted as before. The control makes the guard SECURITY INVOKER and
// must be refused for the missing privilege on the floor.
func nonOwner(t *testing.T, db *gorm.DB) {
	t.Helper()
	role := fmt.Sprintf("dc_writer_nonowner_%d", time.Now().UnixNano())
	schema := currentSchema(t, db)
	require.NoError(t, db.Exec(`CREATE ROLE "`+role+`" NOLOGIN`).Error)
	defer func() {
		require.NoError(t, db.Exec(`DROP OWNED BY "`+role+`"`).Error)
		require.NoError(t, db.Exec(`DROP ROLE "`+role+`"`).Error)
	}()
	require.NoError(t, db.Exec(`GRANT USAGE ON SCHEMA "`+schema+`" TO "`+role+`"`).Error)
	require.NoError(t, db.Exec(`GRANT SELECT, INSERT, UPDATE, DELETE ON control_admission_policies TO "`+role+`"`).Error)
	write := func(plant string) error {
		tx := db.Begin()
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		if plant != "" {
			require.NoError(t, tx.Exec(plant).Error)
		}
		require.NoError(t, tx.Exec(`SET LOCAL ROLE "`+role+`"`).Error)
		return tx.Exec(`INSERT INTO control_admission_policies (tenant_id,requested,effective,revision)
 VALUES ('nonowner','SHADOW','SHADOW',1)`).Error
	}
	require.NoError(t, write(""), "non-owner writer at floor 0")
	require.Equal(t, "42501", rdb.SQLState(write("ALTER FUNCTION dc_admit_control_writer() SECURITY INVOKER")),
		"control: an invoker guard needs the writer to read the floor")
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
		"ALTER FUNCTION dc_admit_control_writer() SECURITY INVOKER",
		"ALTER FUNCTION dc_preserve_writer_floor() SECURITY DEFINER",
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
			if err == nil {
				// An admitted late writer commits, so the projection check below sees it too.
				err = tx.Commit().Error
			} else {
				tx.Rollback()
			}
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

	// Registrations are revoked row by row; TRUNCATE would lock them before the singleton.
	require.Equal(t, "DCA02", rdb.SQLState(db.Exec("TRUNCATE control_writer_generations").Error))
	require.NoError(t, db.Raw("SELECT count(*)=1 FROM control_writer_generations WHERE role_name=session_user AND protocol=3").Scan(&ok).Error)
	require.True(t, ok, "a refused TRUNCATE left the registration")

	// READ COMMITTED revocation: a registered writer waits on the revocation's singleton
	// update and must re-read the registration afterwards. The control reads the
	// registration before locking the singleton and must let the revoked writer in.
	var guard string
	require.NoError(t, db.Raw("SELECT prosrc FROM pg_proc WHERE proname='dc_admit_control_writer' AND pronamespace=current_schema()::regnamespace").Scan(&guard).Error)
	require.Equal(t, "DCA01", rdb.SQLState(revokeWhileWaiting(t, db, "rc-witness")), "revoked READ COMMITTED writer")
	lockLast := `DECLARE minimum bigint; BEGIN
  IF NOT EXISTS (SELECT FROM control_writer_generations WHERE role_name = session_user AND protocol >= 3) THEN
    RAISE EXCEPTION 'writer below control protocol floor' USING ERRCODE = 'DCA01';
  END IF;
  PERFORM pg_catalog.pg_sleep(0.3);
  SELECT minimum_protocol INTO minimum FROM control_writer_admission WHERE singleton FOR SHARE;
  RETURN NULL; END`
	require.NoError(t, db.Exec("CREATE OR REPLACE FUNCTION dc_admit_control_writer() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog, "+
		`"`+currentSchema(t, db)+`"`+" AS $control$"+lockLast+"$control$").Error)
	controlErr := revokeWhileWaiting(t, db, "rc-control")
	require.NoError(t, db.Exec("CREATE OR REPLACE FUNCTION dc_admit_control_writer() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $writer$"+guard+"$writer$").Error)
	require.NoError(t, controlErr, "control: a guard that reads the registration first admits the revoked writer")
}

func currentSchema(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var schema string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&schema).Error)
	return schema
}

// revokeWhileWaiting registers this login, starts a READ COMMITTED insert for
// tenant while a revocation holds the singleton, commits the revocation, and
// returns the insert's outcome. The registration is restored afterwards. A plain
// INSERT fires the statement guard once; an upsert would fire it again for its
// UPDATE event, after the revocation, and hide what the first call decided.
func revokeWhileWaiting(t *testing.T, db *gorm.DB, tenant string) error {
	t.Helper()
	require.NoError(t, db.Exec("UPDATE control_writer_generations SET protocol=3 WHERE role_name=session_user").Error)
	admin := db.Begin()
	require.NoError(t, admin.Error)
	defer admin.Rollback()
	writer := db.Begin(&sql.TxOptions{Isolation: sql.LevelReadCommitted})
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	var pid int
	require.NoError(t, writer.Raw("SELECT pg_backend_pid()").Row().Scan(&pid))
	done := make(chan error, 1)
	// The revocation's trigger updates the singleton before the writer reaches it.
	require.NoError(t, admin.Exec("UPDATE control_writer_generations SET protocol=2 WHERE role_name=session_user").Error)
	go func() {
		err := writer.Exec(`INSERT INTO control_admission_policies
 (tenant_id,requested,effective,revision,synced_at) VALUES (?,'INHERIT','SHADOW',1,clock_timestamp())`, tenant).Error
		if err == nil {
			err = writer.Commit().Error
		} else {
			writer.Rollback()
		}
		done <- err
	}()
	// Commit only once the writer is blocked or (control) has read the registration.
	require.Eventually(t, func() bool {
		var waiting bool
		return db.Raw(`SELECT EXISTS (SELECT FROM pg_stat_activity WHERE pid=? AND
 (wait_event_type='Lock' OR (wait_event_type='Timeout' AND wait_event='PgSleep')))`, pid).Scan(&waiting).Error == nil && waiting
	}, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, admin.Commit().Error)
	var err error
	select {
	case err = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("blocked READ COMMITTED writer")
	}
	require.NoError(t, db.Exec("UPDATE control_writer_generations SET protocol=3 WHERE role_name=session_user").Error)
	return err
}

// SnapshotBeforeInstall opens strict snapshots before the interlock is installed
// and writes a protected table after it: at floor 0 they are admitted as before.
// A planted guard that requires the singleton row (the original STRICT read)
// must fail the same write, and a floor row missing from a snapshot that sees its
// table is refused.
func SnapshotBeforeInstall(t *testing.T, db *gorm.DB, install func()) {
	t.Helper()
	checkMajor(t, db)
	open := func(level sql.IsolationLevel) *gorm.DB {
		tx := db.Begin(&sql.TxOptions{Isolation: level})
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		require.NoError(t, tx.Exec("SELECT count(*) FROM control_admission_policies").Error)
		return tx
	}
	control := open(sql.LevelRepeatableRead)
	writers := []*gorm.DB{open(sql.LevelRepeatableRead), open(sql.LevelSerializable)}
	install()
	var guard string
	require.NoError(t, db.Raw("SELECT prosrc FROM pg_proc WHERE proname='dc_admit_control_writer' AND pronamespace=current_schema()::regnamespace").Scan(&guard).Error)
	strict := strings.Replace(guard, "INTO minimum", "INTO STRICT minimum", 1)
	require.NotEqual(t, guard, strict)
	replace := func(body string) {
		require.NoError(t, db.Exec("CREATE OR REPLACE FUNCTION dc_admit_control_writer() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $writer$"+body+"$writer$").Error)
	}
	replace(strict)
	controlErr := control.Exec(legacyUpsert).Error
	replace(guard)
	require.Equal(t, "P0002", rdb.SQLState(controlErr), "control: a STRICT floor read refuses a pre-install snapshot")
	for _, tx := range writers {
		result := tx.Exec(legacyUpsert)
		require.NoError(t, result.Error)
		require.EqualValues(t, 1, result.RowsAffected)
		require.NoError(t, tx.Rollback().Error)
	}
	// A floor row that a current snapshot cannot find is refused, not read as zero.
	gone := db.Begin()
	require.NoError(t, gone.Error)
	defer gone.Rollback()
	require.NoError(t, gone.Exec("ALTER TABLE control_writer_admission DISABLE TRIGGER dc_preserve_writer_floor").Error)
	require.NoError(t, gone.Exec("DELETE FROM control_writer_admission").Error)
	require.Equal(t, "DCA02", rdb.SQLState(gone.Exec(legacyUpsert).Error))
}

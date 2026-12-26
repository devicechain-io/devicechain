// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// Package writeradmission exercises both owners against the same PostgreSQL
// interleavings. It only runs in disposable integration databases.
//
// Pattern-exempt: test-only witnesses for the owner admission migrations.
package writeradmission

import (
	"context"
	"database/sql"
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
	"gorm.io/gorm/logger"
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
// across installation. Every row that the tables in legacy held before it must be
// there, unchanged, afterwards. The purge must remove only the victim's rows.
func Compatibility(t *testing.T, db *gorm.DB, install func(), write func(*gorm.DB, int), area string, legacy ...string) {
	t.Helper()
	checkMajor(t, db)
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("PREPARE legacy_refresh AS "+legacyUpsert).Error)
		defer conn.Exec("DEALLOCATE legacy_refresh")
		for n := 1; n <= 3; n++ {
			if n == 2 {
				before := legacyRows(t, conn, legacy)
				install()
				require.Equal(t, before, legacyRows(t, conn, legacy), "the installation changed rows written before it")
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
	for _, floor := range rdb.WriterFloorTables {
		require.NotContains(t, direct, floor, "the purge's login has no rights on it")
		var null bool // Why the purge may leave it out.
		require.NoError(t, db.Raw("SELECT EXISTS (SELECT FROM pg_constraint WHERE conrelid=CAST(? AS regclass) AND convalidated AND pg_get_constraintdef(oid)='CHECK ((tenant_id IS NULL))')", floor).Scan(&null).Error)
		require.True(t, null, "%s can hold a tenant's row", floor)
	}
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
	onlyOwnerWrites(t, db)
}

// legacyRows returns every row of the tables, whole, and requires each to have some.
func legacyRows(t *testing.T, db *gorm.DB, tables []string) map[string][]string {
	t.Helper()
	require.NotEmpty(t, tables)
	rows := map[string][]string{}
	for _, table := range tables {
		var got []string
		require.NoError(t, db.Raw("SELECT r::text FROM "+table+" r ORDER BY 1").Scan(&got).Error)
		require.NotEmpty(t, got, "%s has no row from before the installation", table)
		rows[table] = got
	}
	return rows
}

// guardedWriters counts who could write a guarded table besides its owner: every
// table or column grant to another grantee, and every other login that can write one
// by any route, membership in the owner included. SET ROLE reaches a role's rights
// even without inheriting them, so each role the login can become is asked too.
const guardedWriters = `WITH guarded AS (
 SELECT c.oid, c.relowner, c.relacl FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
 WHERE t.tgname = 'dc_admit_control_writer' AND c.relnamespace = current_schema()::regnamespace
), grants AS (
 SELECT oid, relowner, relacl AS acl FROM guarded WHERE relacl IS NOT NULL
 UNION ALL SELECT g.oid, g.relowner, a.attacl FROM guarded g JOIN pg_catalog.pg_attribute a ON a.attrelid = g.oid
 WHERE a.attacl IS NOT NULL
)
SELECT (SELECT count(*) FROM grants CROSS JOIN LATERAL aclexplode(acl) x
  WHERE x.grantee <> relowner AND x.privilege_type IN ('INSERT','UPDATE','DELETE','TRUNCATE'))
 + (SELECT count(*) FROM pg_catalog.pg_roles r WHERE r.rolcanlogin AND NOT r.rolsuper AND EXISTS (
  SELECT FROM guarded g JOIN pg_catalog.pg_roles m ON m.oid = r.oid OR pg_has_role(r.oid, m.oid, 'SET')
  WHERE r.oid <> g.relowner AND (has_table_privilege(m.oid, g.oid, 'INSERT,UPDATE,DELETE,TRUNCATE')
   OR has_any_column_privilege(m.oid, g.oid, 'INSERT,UPDATE'))))`

// onlyOwnerWrites pins who the writers are. Above floor 0 the guard runs as the writer
// and reads the floor, and only the schema owner may do that. Every area pod writes as
// that owner today, so any other role able to write a guarded table would be a writer
// that a raise refuses whatever its protocol. Each control plants one such route in a rolled-back transaction.
func onlyOwnerWrites(t *testing.T, db *gorm.DB) {
	t.Helper()
	var n int
	require.NoError(t, db.Raw(guardedWriters).Scan(&n).Error)
	require.Zero(t, n, "a role other than the schema owner can write a guarded table")
	const joinOwner = "; DO $$BEGIN EXECUTE format('GRANT %I TO dc_wa_login', current_user); END$$"
	for _, plant := range []string{
		"GRANT INSERT ON control_admission_policies TO PUBLIC",
		"GRANT INSERT (tenant_id) ON control_admission_policies TO PUBLIC",
		"CREATE ROLE dc_wa_group NOLOGIN; GRANT UPDATE (effective) ON control_admission_policies TO dc_wa_group",
		"CREATE ROLE dc_wa_login LOGIN" + joinOwner,
		"CREATE ROLE dc_wa_login LOGIN NOINHERIT" + joinOwner,
		"CREATE ROLE dc_wa_login LOGIN; GRANT pg_write_all_data TO dc_wa_login",
	} {
		tx := db.Begin()
		require.NoError(t, tx.Error)
		err := tx.Exec(plant).Error
		if err == nil {
			err = tx.Raw(guardedWriters).Scan(&n).Error
		}
		require.NoError(t, tx.Rollback().Error)
		require.NoError(t, err, plant)
		require.Positive(t, n, "control: not counted: %s", plant)
	}
}

// Catalog plants each defect in isolation and rolls it back before the next.
// pass is one full owner readiness inspection: it must read the interlock catalog
// once, however many tables it checks, and still refuse every planted defect.
func Catalog(t *testing.T, db *gorm.DB, check, pass func(*gorm.DB) error) {
	t.Helper()
	checkMajor(t, db)
	counted := &catalogReads{Interface: db.Logger}
	require.NoError(t, pass(db.Session(&gorm.Session{Logger: counted})))
	require.Equal(t, 1, counted.n, "interlock catalog reads in one readiness pass")
	for _, plant := range []string{
		"ALTER TABLE control_admission_policies DISABLE TRIGGER dc_admit_control_writer",
		"ALTER TABLE control_activation_undo ENABLE TRIGGER dc_admit_control_writer",
		"DROP TRIGGER dc_admit_control_writer ON control_activation_aborts",
		"CREATE OR REPLACE TRIGGER dc_admit_control_writer BEFORE INSERT ON control_activation_stages FOR EACH STATEMENT EXECUTE FUNCTION dc_admit_control_writer(); ALTER TABLE control_activation_stages ENABLE ALWAYS TRIGGER dc_admit_control_writer",
		"CREATE OR REPLACE TRIGGER dc_admit_control_writer BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON control_activation_stages FOR EACH STATEMENT WHEN (false) EXECUTE FUNCTION dc_admit_control_writer(); ALTER TABLE control_activation_stages ENABLE ALWAYS TRIGGER dc_admit_control_writer",
		"CREATE OR REPLACE TRIGGER dc_admit_control_writer BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON control_activation_stages FOR EACH STATEMENT EXECUTE FUNCTION dc_admit_control_writer(); ALTER TABLE control_activation_stages ENABLE ALWAYS TRIGGER dc_admit_control_writer",
		"CREATE OR REPLACE FUNCTION dc_admit_control_writer() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog AS $$BEGIN RETURN NULL; END$$",
		"CREATE SEQUENCE control_writer_floor_raised",
		"GRANT UPDATE ON control_writer_admission TO PUBLIC",
		"GRANT INSERT(protocol) ON control_writer_generations TO PUBLIC",
		"GRANT EXECUTE ON FUNCTION dc_admit_control_writer() TO PUBLIC",
		"ALTER FUNCTION dc_admit_control_writer() SECURITY DEFINER",
		"ALTER FUNCTION dc_preserve_writer_floor() SECURITY DEFINER",
		"ALTER TABLE control_writer_generations ALTER COLUMN tenant_id TYPE text",
	} {
		require.NoError(t, check(db))
		tx := db.Begin()
		require.NoError(t, tx.Error)
		require.NoError(t, tx.Exec(plant).Error)
		err, passErr := check(tx), pass(tx)
		require.NoError(t, tx.Rollback().Error)
		require.ErrorContains(t, err, "catalog", plant)
		require.ErrorContains(t, passErr, "catalog", plant)
	}
	require.NoError(t, check(db))
}

// catalogReads counts the statements that read the whole interlock catalog.
type catalogReads struct {
	logger.Interface
	n int
}

func (c *catalogReads) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if stmt, _ := fc(); strings.Contains(stmt, "dc_truncate_writer_registrations") {
		c.n++
	}
	c.Interface.Trace(ctx, begin, fc, err)
}

const (
	lockFloor = "LOCK TABLE control_writer_admission IN ACCESS EXCLUSIVE MODE"
	raise     = lockFloor + "; UPDATE control_writer_admission SET minimum_protocol=3"
)

// raiseNeedsTheLock tries to raise the floor with too weak a lock, and with a guard
// missing.
func raiseNeedsTheLock(t *testing.T, db *gorm.DB) {
	t.Helper()
	bare := strings.TrimPrefix(raise, lockFloor+"; ")
	for stmt, want := range map[string]string{
		bare: "DCA03",
		"LOCK TABLE control_writer_admission IN EXCLUSIVE MODE; " + bare:                          "DCA03",
		"SAVEPOINT s; " + lockFloor + "; ROLLBACK TO s; " + bare:                                  "DCA03",
		"DROP TRIGGER dc_admit_control_writer ON control_admission_policies; " + raise:            "DCA02",
		"ALTER TABLE control_admission_policies ENABLE TRIGGER dc_admit_control_writer; " + raise: "DCA02",
	} {
		tx := db.Begin()
		require.NoError(t, tx.Error)
		err := tx.Exec(stmt).Error
		require.NoError(t, tx.Rollback().Error)
		require.Equal(t, want, rdb.SQLState(err), stmt)
	}
}

// raiseMeetsReadersAndPurge tries to raise the floor beside a backup and a tenant
// purge. It waits for the backup's lock on the floor table and gives up at its
// lock_timeout. The purge has a guarded table and needs the floor table next, so the
// raise must fail at once and let it through.
func raiseMeetsReadersAndPurge(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, c := range []struct{ held, refusal, next string }{
		{"LOCK TABLE control_writer_admission IN ACCESS SHARE MODE", "lock timeout", "SELECT 1"},
		{
			"DELETE FROM control_admission_policies WHERE tenant_id='nobody'", "could not obtain lock on relation",
			"SET LOCAL lock_timeout='1s'; DELETE FROM control_writer_admission WHERE tenant_id='nobody'",
		},
	} {
		tx := db.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		require.NoError(t, tx.Exec(c.held).Error)
		require.ErrorContains(t, tryRaise(t, db), c.refusal, c.held)
		require.NoError(t, tx.Exec(c.next).Error)
		require.NoError(t, tx.Commit().Error)
		require.NoError(t, tryRaise(t, db))
	}
}

// Race tests both orders. The first writer holds its table lock past its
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
	raiseNeedsTheLock(t, db)
	raiseMeetsReadersAndPurge(t, db)
	const projection = "SELECT revision,synced_at FROM control_admission_policies WHERE tenant_id='peer' AND effective='SHADOW'"
	var before, after time.Time
	var revision int
	require.NoError(t, db.Raw(projection).Row().Scan(&revision, &before))

	// Strict snapshots that see floor 0 and hold no lock on it.
	type waiter struct {
		level  sql.IsolationLevel
		tx     *gorm.DB
		pid    int
		result chan error
	}
	var waits []waiter
	for _, level := range []sql.IsolationLevel{sql.LevelReadCommitted, sql.LevelRepeatableRead, sql.LevelSerializable} {
		tx := db.Begin(&sql.TxOptions{Isolation: level})
		require.NoError(t, tx.Error)
		w := waiter{level: level, tx: tx, result: make(chan error, 1)}
		require.NoError(t, tx.Raw("SELECT pg_backend_pid() FROM control_admission_policies LIMIT 1").Row().Scan(&w.pid))
		waits = append(waits, w)
	}
	admin := db.Begin()
	require.NoError(t, admin.Error)
	defer admin.Rollback()
	Raise(t, admin, func(tx *gorm.DB) error { return tx.Exec(raise).Error })
	for _, w := range waits {
		tx := w.tx
		go func() {
			err := tx.Exec(legacyUpsert).Error
			if err == nil {
				// An admitted late writer commits, so the projection check below sees it too.
				err = tx.Commit().Error
			} else {
				tx.Rollback()
			}
			w.result <- err
		}()
		require.Eventually(t, func() bool {
			var blocked bool
			return admin.Raw("SELECT pg_backend_pid() = ANY(pg_blocking_pids(?))", w.pid).Scan(&blocked).Error == nil && blocked
		}, 5*time.Second, 10*time.Millisecond, w.level.String())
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
	for _, stmt := range []string{lockFloor + "; UPDATE control_writer_admission SET minimum_protocol=0", "DELETE FROM control_writer_admission", "TRUNCATE control_writer_admission"} {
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
	// The table lock alone lets the old strict snapshot keep its revoked mapping.
	for _, level := range []sql.IsolationLevel{sql.LevelRepeatableRead, sql.LevelSerializable} {
		tx := db.Begin(&sql.TxOptions{Isolation: level})
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		require.NoError(t, tx.Exec("SELECT 1 FROM control_admission_policies").Error)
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

	// READ COMMITTED revocation: a registered writer waits on the revocation's table
	// lock and must read the registration afterwards. The control reads the
	// registration before locking the floor and must let the revoked writer in.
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
	require.NoError(t, db.Exec("CREATE OR REPLACE FUNCTION dc_admit_control_writer() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog, "+
		`"`+currentSchema(t, db)+`"`+" AS $control$"+lockLast+"$control$").Error)
	controlErr := revokeWhileWaiting(t, db, "rc-control")
	require.NoError(t, db.Exec("CREATE OR REPLACE FUNCTION dc_admit_control_writer() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog AS $writer$"+guard+"$writer$").Error)
	require.NoError(t, controlErr, "control: a guard that reads the registration first admits the revoked writer")
}

func currentSchema(t *testing.T, db *gorm.DB) string {
	t.Helper()
	var schema string
	require.NoError(t, db.Raw("SELECT current_schema()").Scan(&schema).Error)
	return schema
}

// revokeWhileWaiting registers this login, starts a READ COMMITTED insert for
// tenant while a revocation holds the floor table, commits the revocation, and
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
	// The revocation's trigger locks the floor table before the writer reaches it.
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

// SnapshotBeforeInstall opens strict snapshots before the interlock is installed. At
// floor 0 a write from one is admitted as before, and it holds back a raise until it
// ends. A snapshot that is idle meanwhile, or that another session imports later, does
// not hold the raise back. Its write under the raised floor must be refused, although
// it sees neither the floor nor its table. The control reads the floor through the
// writer's snapshot, and lets that write in. fresh returns a database without the
// interlock, and the step that installs it.
func SnapshotBeforeInstall(t *testing.T, fresh func(*testing.T) (db *gorm.DB, install func())) {
	open := func(t *testing.T, db *gorm.DB, level sql.IsolationLevel) *gorm.DB {
		tx := db.Begin(&sql.TxOptions{Isolation: level})
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		require.NoError(t, tx.Exec("SELECT count(*) FROM control_admission_policies").Error)
		return tx
	}
	db, install := fresh(t)
	checkMajor(t, db)
	writer := open(t, db, sql.LevelRepeatableRead)
	idle := []*gorm.DB{open(t, db, sql.LevelRepeatableRead), open(t, db, sql.LevelSerializable)}
	var snapshot string
	require.NoError(t, idle[0].Raw("SELECT pg_export_snapshot()").Scan(&snapshot).Error)
	install()

	result := writer.Exec(legacyUpsert)
	require.NoError(t, result.Error)
	require.EqualValues(t, 1, result.RowsAffected)
	require.True(t, rdb.IsLockNotAvailable(tryRaise(t, db)), "a raise passed an open pre-install writer")
	require.NoError(t, writer.Commit().Error)
	Raise(t, db, func(tx *gorm.DB) error { return tx.Exec(raise).Error })

	imported := db.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	require.NoError(t, imported.Error)
	t.Cleanup(func() { imported.Rollback() })
	require.NoError(t, imported.Exec("SET TRANSACTION SNAPSHOT '"+snapshot+"'").Error)
	for i, tx := range append(idle, imported) {
		var sees bool
		require.NoError(t, tx.Raw("SELECT EXISTS (SELECT FROM pg_class WHERE relname='control_writer_admission')").Scan(&sees).Error)
		require.False(t, sees, "the snapshot is not from before the installation")
		require.Equal(t, "40001", rdb.SQLState(tx.Exec(`INSERT INTO control_admission_policies
 (tenant_id,requested,effective,revision,synced_at) VALUES ('late','INHERIT','SHADOW',1,clock_timestamp())`).Error), "session %d", i)
		require.NoError(t, tx.Rollback().Error)
	}

	db, install = fresh(t)
	old := open(t, db, sql.LevelRepeatableRead)
	install()
	require.NoError(t, db.Exec(`DO $do$ DECLARE body text; BEGIN
  SELECT prosrc INTO STRICT body FROM pg_proc WHERE proname='dc_admit_control_writer' AND pronamespace=current_schema()::regnamespace;
  body := replace(body, 'IF current_setting(', format('IF NOT EXISTS (SELECT FROM %I.control_writer_admission WHERE minimum_protocol > 0) THEN RETURN NULL; END IF; IF current_setting(', current_schema()));
  EXECUTE 'CREATE OR REPLACE FUNCTION dc_admit_control_writer() RETURNS trigger LANGUAGE plpgsql SET search_path=pg_catalog AS ' || quote_literal(body);
END $do$;
CREATE OR REPLACE TRIGGER dc_admit_control_writer BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON control_admission_policies FOR EACH STATEMENT EXECUTE FUNCTION dc_admit_control_writer();
ALTER TABLE control_admission_policies ENABLE ALWAYS TRIGGER dc_admit_control_writer`).Error)
	Raise(t, db, func(tx *gorm.DB) error { return tx.Exec(raise).Error })
	require.Equal(t, "DCA01", rdb.SQLState(db.Exec(legacyUpsert).Error), "control: the planted guard still refuses a current snapshot")
	require.NoError(t, old.Exec(legacyUpsert).Error)
	require.NoError(t, old.Commit().Error, "control: the unregistered writer commits under floor 3")
}

// tryRaise raises the floor in a transaction of its own and rolls it back.
func tryRaise(t *testing.T, db *gorm.DB) error {
	t.Helper()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	return tx.Exec("SET LOCAL lock_timeout='500ms'; " + raise).Error
}

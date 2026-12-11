// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
)

func TestInactivityAlarmTriggerHotPathOnPostgres(t *testing.T) {
	api := newPostgresProjectionApi(t, "alarmguards")
	db := api.RDB.Database
	calls := func(tx *gorm.DB) int64 {
		var n int64
		require.NoError(t, tx.Raw(`SELECT COALESCE((
			SELECT calls FROM pg_stat_xact_user_functions
			WHERE schemaname = 'device-state' AND funcname = 'sync_inactivity_alarm_time'
		), 0)`).Row().Scan(&n))
		return n
	}

	const size = 64
	measure := func(phase string, at time.Time, session uint64, heartbeatCalls, foldedCalls int64) (int64, int64) {
		heartbeats := make([]ProjectionUpdate, size)
		claims := make([]ProjectionUpdate, size)
		for i := range heartbeats {
			token := fmt.Sprintf("d%02d", i)
			heartbeats[i] = ProjectionUpdate{Tenant: "bt", DeviceToken: token, OccurredAt: at}
			claims[i] = claim("bt", token, at.Add(time.Second), presence.ClaimConnected, session)
		}
		run := func(path string, updates []ProjectionUpdate, wantCalls, wantStatements int64) int64 {
			tx := db.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			require.NoError(t, tx.Exec(`SET LOCAL track_functions = 'pl'`).Error)
			prior := calls(tx)
			counter := rdbtest.NewStatementCounter("")
			counted := tx.Session(&gorm.Session{Logger: counter})
			require.NoError(t, api.MergeProjectionBatchTx(counted, updates))
			all, _ := counter.Counts()
			delta := calls(tx) - prior
			require.NoError(t, tx.Commit().Error)
			t.Logf("%s %s: %d statements/%d events = %.6f statements/event, %d bridge calls",
				phase, path, all, len(updates), float64(all)/float64(len(updates)), delta)
			require.Equal(t, wantStatements, all, path)
			require.Equal(t, wantCalls, delta, path)
			return all
		}
		// Each batch reads the tenant erasure fence once. Transaction control and the
		// instrumentation SQL above are outside the application statement count.
		return run("heartbeat", heartbeats, heartbeatCalls, 2), run("folded", claims, foldedCalls, 4)
	}

	// Use the pre-optimization trigger to calibrate the server counter. Seed existing rows
	// outside the measurement window so the heartbeat and folded upserts both conflict.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`DROP TRIGGER sync_inactivity_alarm_time_insert ON "device-state".device_states`).Error; err != nil {
			return err
		}
		return tx.Exec(inactivityAlarmSyncTrigger).Error
	}))
	seed := make([]ProjectionUpdate, size)
	for i := range seed {
		seed[i] = ProjectionUpdate{Tenant: "bt", DeviceToken: fmt.Sprintf("d%02d", i), OccurredAt: sweepT0}
	}
	require.NoError(t, api.MergeProjectionBatch(context.Background(), seed))
	beforeHeartbeat, beforeFolded := measure("before", sweepT0.Add(time.Minute), 1, size, 3*size)

	migration := newInactivityAlarmTriggerGuards()
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))
	afterHeartbeat, afterFolded := measure("after", sweepT0.Add(2*time.Minute), 2, 0, 0)
	require.Equal(t, beforeHeartbeat, afterHeartbeat)
	require.Equal(t, beforeFolded, afterFolded)
}

// seedUnbridgedRows writes rows whose two alarm-time columns differ, as a v1.15 writer left them
// before the mirror existed. The trigger is installed by the chain, so the seed runs with it
// disabled for its own transaction only.
func seedUnbridgedRows(t *testing.T, api *Api, tokens ...string) {
	t.Helper()
	tx := api.RDB.Database.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	if err := tx.Exec(`SET LOCAL session_replication_role = replica`).Error; err != nil {
		t.Fatal(err)
	}
	for _, tok := range tokens {
		if err := tx.Exec(`INSERT INTO "device-state".device_states
			(created_at, updated_at, tenant_id, device_token, inactivity_alarm_time, inactivity_alarm_time_v2)
			VALUES (now(), now(), 'bt', ?, ?, NULL)`, tok, sweepT0).Error; err != nil {
			t.Fatalf("seed %s: %v", tok, err)
		}
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
}

func bridgedAlarmTime(t *testing.T, api *Api, token string) bool {
	t.Helper()
	var ds DeviceState
	if err := api.RDB.DB(core.WithTenant(context.Background(), "bt")).Where("device_token = ?", token).First(&ds).Error; err != nil {
		t.Fatal(err)
	}
	return ds.InactivityAlarmTime.Valid && ds.InactivityAlarmTime.Time.Equal(sweepT0)
}

// A row a writer holds on another connection is skipped, not waited for, and reconciled by a
// later pass once the writer lets go; the migration succeeds. Negative controls: while the row
// stays held through every pass the migration FAILS (a mismatch left behind would be a wrong
// deprecated field) and leaves that row alone, and a single pass, the shape the bridge shipped
// with first, fails on the same lock the retrying migration rides out.
func TestTheAlarmSyncRidesOutARowAWriterHolds(t *testing.T) {
	api := newPostgresProjectionApi(t, "alarmsync")
	seedUnbridgedRows(t, api, "held", "free")
	release := holdRowLock(t, api, "held")
	db := api.RDB.Database

	err := newInactivityAlarmTimeSync(2, 50*time.Millisecond).Migrate(db)
	if err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("with the row held through every pass the migration must fail, got %v", err)
	}
	if !bridgedAlarmTime(t, api, "free") {
		t.Fatal("the control: the free row was not reconciled")
	}
	if bridgedAlarmTime(t, api, "held") {
		t.Fatal("the held row was written while its lock was held")
	}
	if err := newInactivityAlarmTimeSync(1, 0).Migrate(db); err == nil {
		t.Fatal("the control: a single pass succeeded with the row held, so no retry was exercised")
	}

	// The writer lets go partway through the passes: a later pass finishes the row.
	go func() {
		time.Sleep(300 * time.Millisecond)
		release()
	}()
	if err := newInactivityAlarmTimeSync(20, 100*time.Millisecond).Migrate(db); err != nil {
		t.Fatalf("after the writer let go: %v", err)
	}
	if !bridgedAlarmTime(t, api, "held") {
		t.Fatal("the held row was not reconciled after the writer let go")
	}

	// Re-runnable: a second run finds nothing to do.
	if err := NewInactivityAlarmTimeSyncSchema().Migrate(db); err != nil {
		t.Fatalf("second run: %v", err)
	}
}

type alarmSyncBatchStart struct{}

type alarmSyncBatchResult struct {
	err    error
	waited time.Duration
}

type alarmSyncBatchTrace chan alarmSyncBatchResult

func (trace alarmSyncBatchTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(data.SQL, "WITH candidates AS MATERIALIZED") {
		return context.WithValue(ctx, alarmSyncBatchStart{}, time.Now())
	}
	return ctx
}

func (trace alarmSyncBatchTrace) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if start, ok := ctx.Value(alarmSyncBatchStart{}).(time.Time); ok {
		trace <- alarmSyncBatchResult{err: data.Err, waited: time.Since(start)}
	}
}

func TestTheAlarmSyncRetriesAfterAnInStatementLockTimeout(t *testing.T) {
	api := newPostgresProjectionApi(t, "alarmsynctimeout")
	seedUnbridgedRows(t, api, "held")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	db := api.RDB.Database.WithContext(ctx)

	// A test-only FK makes the unmodified batch UPDATE take a real row lock.
	// PostgreSQL's FK check needs KEY SHARE on the reference row, which conflicts
	// with the holder's FOR UPDATE even though the batch uses SKIP LOCKED.
	require.NoError(t, db.Exec(`CREATE TABLE "device-state".alarm_lock_target (alarm_time timestamptz PRIMARY KEY)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO "device-state".alarm_lock_target VALUES (?)`, sweepT0).Error)
	require.NoError(t, db.Exec(`ALTER TABLE "device-state".device_states ADD FOREIGN KEY (inactivity_alarm_time_v2)
		REFERENCES "device-state".alarm_lock_target (alarm_time)`).Error)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	holder, err := sqlDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer holder.Rollback()
	var held time.Time
	require.NoError(t, holder.QueryRowContext(ctx, `SELECT alarm_time FROM "device-state".alarm_lock_target FOR UPDATE`).Scan(&held))
	require.True(t, held.Equal(sweepT0))

	// Trace the batch's server response, including errors surfaced by Row().Scan.
	trace := make(alarmSyncBatchTrace, 4)
	connConfig, err := pgx.ParseConfig(db.Dialector.(*postgres.Dialector).DSN)
	require.NoError(t, err)
	connConfig.Tracer = trace
	migrationPool := stdlib.OpenDB(*connConfig)
	defer migrationPool.Close()
	migrationDB, err := gorm.Open(postgres.New(postgres.Config{Conn: migrationPool}), &gorm.Config{})
	require.NoError(t, err)
	migrationDone := make(chan error, 1)
	go func() {
		migrationDone <- newInactivityAlarmTimeSync(2, 0).Migrate(migrationDB.WithContext(ctx))
		close(migrationDone)
	}()
	defer func() {
		cancel()
		<-migrationDone
	}()

	select {
	case first := <-trace:
		var pgErr *pgconn.PgError
		require.ErrorAs(t, first.err, &pgErr)
		require.Equal(t, "55P03", pgErr.Code)
		require.Contains(t, pgErr.Where, "alarm_lock_target")
		require.GreaterOrEqual(t, first.waited, 4500*time.Millisecond)
		require.Less(t, first.waited, 8*time.Second)
	case <-ctx.Done():
		t.Fatal("the backfill batch returned no PostgreSQL result before the test deadline")
	}

	require.NoError(t, holder.Rollback())
	select {
	case err := <-migrationDone:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("the migration did not finish after the row lock was released")
	}
	require.True(t, bridgedAlarmTime(t, api, "held"))
}

func TestTheAlarmSyncRepairsAtMost1000RowsPerTransaction(t *testing.T) {
	api := newPostgresProjectionApi(t, "alarmsyncbatchsize")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	db := api.RDB.Database.WithContext(ctx)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SET LOCAL session_replication_role = replica`).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO "device-state".device_states
			(created_at, updated_at, tenant_id, device_token, inactivity_alarm_time)
			SELECT now(), now(), 'bt', 'sensor-' || n, ? FROM generate_series(1, 1001) AS seeds(n)`, sweepT0).Error
	}))
	require.NoError(t, db.Exec(`CREATE TABLE "device-state".alarm_repair_log (tenant_id varchar(128) NOT NULL, repair_xid bigint NOT NULL)`).Error)
	require.NoError(t, db.Exec(`CREATE FUNCTION "device-state".record_alarm_repair() RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			INSERT INTO "device-state".alarm_repair_log (tenant_id, repair_xid) VALUES (NEW.tenant_id, txid_current());
			RETURN NEW;
		END;
		$$`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER record_alarm_repair AFTER UPDATE OF inactivity_alarm_time_v2
		ON "device-state".device_states FOR EACH ROW
		WHEN (OLD.inactivity_alarm_time_v2 IS DISTINCT FROM NEW.inactivity_alarm_time_v2)
		EXECUTE FUNCTION "device-state".record_alarm_repair()`).Error)

	require.NoError(t, NewInactivityAlarmTimeSyncSchema().Migrate(db))
	var repairs []int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-state".alarm_repair_log GROUP BY repair_xid ORDER BY count(*) DESC`).Scan(&repairs).Error)
	require.Equal(t, []int64{1000, 1}, repairs, "repairs must commit in two bounded transactions")
	var mismatches int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-state".device_states
		WHERE inactivity_alarm_time IS DISTINCT FROM inactivity_alarm_time_v2`).Scan(&mismatches).Error)
	require.Zero(t, mismatches)
}

func TestTheAlarmSyncLocksInBytewiseOrderUnderICU(t *testing.T) {
	api := newPostgresProjectionApi(t, "alarmsynccollation")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db := api.RDB.Database.WithContext(ctx)
	require.NoError(t, db.Exec(`CREATE COLLATION "device-state".alarm_locale (provider = icu, locale = 'en')`).Error)
	require.NoError(t, db.Exec(`ALTER TABLE "device-state".device_states
		ALTER COLUMN tenant_id TYPE varchar(128) COLLATE "device-state".alarm_locale,
		ALTER COLUMN device_token TYPE text COLLATE "device-state".alarm_locale`).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SET LOCAL session_replication_role = replica`).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO "device-state".device_states
			(id, created_at, updated_at, tenant_id, device_token, inactivity_alarm_time)
			VALUES (1, now(), now(), 'tenant-a', 'sensor-A', ?),
			       (2, now(), now(), 'tenant-B', 'sensor-a', ?),
			       (3, now(), now(), 'tenant-B', 'sensor-B', ?)`, sweepT0, sweepT0, sweepT0).Error
	}))

	// Default ICU ordering reverses the writer's bytewise order for both keys.
	var localeOrder []int64
	require.NoError(t, db.Raw(`SELECT id FROM "device-state".device_states ORDER BY tenant_id, device_token`).Scan(&localeOrder).Error)
	require.Equal(t, []int64{1, 2, 3}, localeOrder)
	var lockOrder []int64
	require.NoError(t, db.Raw(`WITH candidates AS MATERIALIZED (`+inactivityAlarmSyncCandidates+`) `+
		inactivityAlarmSyncLockRows, -1).Scan(&lockOrder).Error)
	require.Equal(t, []int64{3, 2, 1}, lockOrder, "locks must follow v1.15's bytewise tenant and token order")
}

func TestTheAlarmSyncLocksInV115BatchOrder(t *testing.T) {
	const batchOrder = `ORDER BY tenant_id COLLATE "C", device_token COLLATE "C", id`
	for _, tc := range []struct {
		name     string
		lockRows string
		deadlock bool
	}{
		{"writer order", inactivityAlarmSyncLockRows, false},
		{"id order", strings.Replace(inactivityAlarmSyncLockRows, batchOrder, "ORDER BY id", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newPostgresProjectionApi(t, "alarmsyncorder")
			// IDs increase in the reverse of the bytewise order used by v1.15.
			seedUnbridgedRows(t, api, "sensor-a", "sensor-B")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			db, err := api.RDB.Database.DB()
			require.NoError(t, err)
			writer, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer writer.Rollback()
			backfill, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer backfill.Rollback()

			_, err = writer.ExecContext(ctx, `SET LOCAL deadlock_timeout = '30s'`)
			require.NoError(t, err)
			_, err = backfill.ExecContext(ctx, `SET LOCAL deadlock_timeout = '100ms'`)
			require.NoError(t, err)
			var writerPID, backfillPID int
			require.NoError(t, writer.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&writerPID))
			require.NoError(t, backfill.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&backfillPID))

			// Fetch one lock at a time from the backfill's actual candidate query.
			// Force the wait that SKIP LOCKED can still make while following an update
			// chain, so the negative control does not depend on that executor race.
			candidates := strings.Replace(inactivityAlarmSyncCandidates, "?", "-1", 1)
			lockRows := strings.Replace(tc.lockRows, " SKIP LOCKED", "", 1)
			_, err = backfill.ExecContext(ctx, `DECLARE alarm_batch NO SCROLL CURSOR FOR
				WITH candidates AS MATERIALIZED (`+candidates+`) `+lockRows)
			require.NoError(t, err)
			var id int64
			require.NoError(t, backfill.QueryRowContext(ctx, `FETCH NEXT FROM alarm_batch`).Scan(&id))

			writerDone := make(chan error, 1)
			go func() {
				// v1.15's heartbeat shape locks existing rows through one ordered
				// upsert, with no reference to the replacement column.
				_, err := writer.ExecContext(ctx, `INSERT INTO "device-state".device_states
					(created_at, updated_at, tenant_id, device_token)
					VALUES (now(), now(), 'bt', 'sensor-B'), (now(), now(), 'bt', 'sensor-a')
					ON CONFLICT (tenant_id, device_token) DO UPDATE SET updated_at = EXCLUDED.updated_at`)
				if err == nil {
					err = writer.Commit()
				}
				writerDone <- err
			}()
			require.Eventually(t, func() bool {
				var blocked bool
				err := db.QueryRowContext(ctx, `SELECT $1 = ANY(pg_blocking_pids($2))`, backfillPID, writerPID).Scan(&blocked)
				return err == nil && blocked
			}, 5*time.Second, 10*time.Millisecond, "the v1.15 batch must wait on the first backfill lock")

			err = backfill.QueryRowContext(ctx, `FETCH NEXT FROM alarm_batch`).Scan(&id)
			if tc.deadlock {
				var pgErr *pgconn.PgError
				require.ErrorAs(t, err, &pgErr)
				require.Equal(t, "40P01", pgErr.Code)
			} else {
				require.NoError(t, err)
			}
			require.NoError(t, backfill.Rollback())
			require.NoError(t, <-writerDone)

			require.NoError(t, NewInactivityAlarmTimeSyncSchema().Migrate(api.RDB.Database.WithContext(ctx)))
			for _, token := range []string{"sensor-a", "sensor-B"} {
				require.True(t, bridgedAlarmTime(t, api, token), "legacy value must reach %s", token)
			}
		})
	}
}

// A cancelled context ends the wait between passes instead of sleeping it out.
func TestTheAlarmSyncStopsWaitingWhenCancelled(t *testing.T) {
	api := newPostgresProjectionApi(t, "alarmsynccancel")
	seedUnbridgedRows(t, api, "held")
	holdRowLock(t, api, "held")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err := newInactivityAlarmTimeSync(10, time.Minute).Migrate(api.RDB.Database.WithContext(ctx))
	if err == nil {
		t.Fatal("a cancelled migration must fail")
	}
	if waited := time.Since(start); waited > 30*time.Second {
		t.Fatalf("the migration slept through its cancellation (%v)", waited)
	}
}

func TestTheAlarmSyncPassAdvancesPastAFullyLockedPage(t *testing.T) {
	api := newPostgresProjectionApi(t, "alarmsyncpage")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	db := api.RDB.Database.WithContext(ctx)
	const pageSize = 1000
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SET LOCAL session_replication_role = replica`).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO "device-state".device_states
			(created_at, updated_at, tenant_id, device_token, inactivity_alarm_time, inactivity_alarm_time_v2)
			SELECT now(), now(), 'bt', n::text, ?, NULL
			FROM generate_series(1, ?) n ORDER BY n`, sweepT0, pageSize+1).Error
	}))

	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	var locked []int64
	require.NoError(t, writer.Raw(`SELECT id FROM "device-state".device_states
		WHERE tenant_id = 'bt' ORDER BY id LIMIT ? FOR UPDATE`, pageSize).Scan(&locked).Error)
	require.Len(t, locked, pageSize)

	done, err := inactivityAlarmSyncBackfillPass(db)
	require.NoError(t, err)
	require.False(t, done, "the locked page still needs repair")
	// The row no writer holds is the only one the pass can repair; find it by id, not by token.
	var repaired, unrepairedLocked int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-state".device_states
		WHERE tenant_id = 'bt' AND inactivity_alarm_time_v2 IS NOT NULL`).Scan(&repaired).Error)
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-state".device_states
		WHERE id IN ? AND inactivity_alarm_time_v2 IS NOT NULL`, locked).Scan(&unrepairedLocked).Error)
	require.Zero(t, unrepairedLocked, "locked rows are skipped, not waited for")
	require.EqualValues(t, 1, repaired, "the first unlocked row after the locked page must be repaired")
}

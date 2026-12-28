// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// DCCTL_TEST_POSTGRES_URL is a superuser URL for a disposable PostgreSQL
// server, shared with the dcctl login provisioning tests.
func TestFencePostgresOwnershipAndWriterExclusion(t *testing.T) {
	dsn := os.Getenv("DCCTL_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("set DCCTL_TEST_POSTGRES_URL to exercise PostgreSQL ownership and row locks")
	}
	ctx := t.Context()
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	admin, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close(context.Background()) })

	instance := "fence-" + strings.ToLower(rand.Text()[:12])
	owner := LoginRoleName(instance, OwnerRoleKey)
	operator := LoginRoleName(instance, OperatorLoginKey)
	registrarRole := LoginRoleName(instance, RegistrarLoginKey)
	writer := instance + "_writer"
	provisioner := instance + "_provisioner"
	for _, role := range []string{instance, owner, operator, registrarRole, writer, provisioner} {
		ident := pgx.Identifier{role}.Sanitize()
		attributes := " LOGIN NOINHERIT PASSWORD 'fence-test-password'"
		if role == owner {
			attributes = " NOLOGIN NOINHERIT"
		}
		require.NoError(t, execOn(t, admin, "CREATE ROLE "+ident+attributes))
		t.Cleanup(func() {
			_, err := admin.Exec(context.Background(), "DROP ROLE "+ident)
			require.NoError(t, err)
		})
	}
	dbIdent := pgx.Identifier{instance}.Sanitize()
	ownerIdent := pgx.Identifier{owner}.Sanitize()
	provisionerIdent := pgx.Identifier{provisioner}.Sanitize()
	require.NoError(t, execOn(t, admin, "ALTER ROLE "+provisionerIdent+" CREATEROLE"))
	require.NoError(t, execOn(t, admin, "GRANT "+dbIdent+", "+ownerIdent+" TO "+provisionerIdent+
		" WITH ADMIN TRUE, SET FALSE, INHERIT FALSE"))
	require.NoError(t, execOn(t, admin, "CREATE DATABASE "+dbIdent+" OWNER "+dbIdent))
	t.Cleanup(func() {
		_, err := admin.Exec(context.Background(), "DROP DATABASE "+dbIdent+" WITH (FORCE)")
		require.NoError(t, err)
	})
	require.NoError(t, execOn(t, admin, "GRANT CREATE ON DATABASE "+dbIdent+" TO "+ownerIdent))

	open := func(role string) *gorm.DB {
		roleConfig := cfg.Copy()
		roleConfig.Database = instance
		roleConfig.User = role
		roleConfig.Password = "fence-test-password"
		if role == owner {
			roleConfig.User = cfg.User
			roleConfig.Password = cfg.Password
			roleConfig.RuntimeParams["role"] = owner
		}
		pool := stdlib.OpenDB(*roleConfig)
		t.Cleanup(func() { _ = pool.Close() })
		db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
			Logger: logger.Default.LogMode(logger.Silent),
		})
		require.NoError(t, err)
		return db.WithContext(ctx)
	}

	legacy := open(instance)
	pod := process(eventArea, "current-pod")

	provisionerConfig := cfg.Copy()
	provisionerConfig.Database = instance
	provisionerConfig.User = provisioner
	provisionerConfig.Password = "fence-test-password"
	connection, err := pgx.ConnectConfig(ctx, provisionerConfig)
	require.NoError(t, err)
	t.Cleanup(func() { _ = connection.Close(context.Background()) })
	install := func() error {
		return pgx.BeginFunc(ctx, connection, func(tx pgx.Tx) error {
			return Install(ctx, tx, instance)
		})
	}
	// dcctl install and upgrade create nothing here; the first raise installs the fence.
	dormant, err := NewLedger(legacy, instance, time.Minute)
	require.NoError(t, err)
	activated, err := dormant.Activated(ctx)
	require.NoError(t, err)
	require.False(t, activated)
	require.NoError(t, install())
	activated, err = dormant.Activated(ctx)
	require.NoError(t, err)
	require.True(t, activated)
	require.NoError(t, install(), "a later raise reinstalls the routines and keeps their grants")

	ownerDB := open(owner)
	var owned int
	require.NoError(t, ownerDB.Raw(`SELECT count(*) FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'dc_rollout_fence' AND c.relkind = 'r' AND c.relowner = current_user::regrole`).Row().Scan(&owned))
	require.Equal(t, 6, owned)
	require.NoError(t, ownerDB.Exec("CREATE SCHEMA fence_fixtures").Error)
	require.NoError(t, ownerDB.Exec("INSERT INTO dc_rollout_fence.rollout_protocol_floors VALUES (?, ?, 2)",
		instance, eventArea).Error)

	oldLedger, err := NewLedger(legacy, instance, time.Minute)
	require.NoError(t, err)
	reader := oldLedger.NewReader()
	require.NoError(t, reader.Refresh(ctx))
	require.True(t, reader.Allows(map[string]int64{eventArea: 2}))
	for _, db := range []*gorm.DB{legacy, open(instance)} {
		for _, statement := range []string{
			"SELECT * FROM dc_rollout_fence.rollout_protocol_floors",
			"UPDATE dc_rollout_fence.rollout_protocol_floors SET level = 1",
			"UPDATE dc_rollout_fence.rollout_protocol_floors SET level = 999",
			"TRUNCATE dc_rollout_fence.rollout_protocol_floors",
			"DELETE FROM dc_rollout_fence.rollout_protocol_advertisements",
			"SELECT * FROM dc_rollout_fence.read_evidence(current_database(), '[]')",
			"SELECT dc_rollout_fence.evaluate_inventory(current_database(), '{}', '[]', 60000)",
		} {
			require.True(t, postgresCode(db.Exec(statement).Error, "42501"), statement)
		}
	}
	require.True(t, postgresCode(ownerDB.Exec(
		"UPDATE dc_rollout_fence.rollout_protocol_floors SET level = 1").Error, "P0F02"))

	opsDB := open(operator)
	ops, err := NewLedger(opsDB, instance, time.Minute)
	require.NoError(t, err)
	verify := func(context.Context, string) (Identity, error) {
		return Identity{Instance: instance, Process: pod}, nil
	}
	registrarDB := open(registrarRole)
	regLedger, err := NewLedger(registrarDB, instance, time.Minute)
	require.NoError(t, err)
	registrar, err := NewRegistrar(regLedger, verify, verify, Manifest{pod.Area: {pod.ImageDigest: 4}})
	require.NoError(t, err)
	servingRegistrar, err := NewRegistrar(oldLedger, verify, verify, Manifest{pod.Area: {pod.ImageDigest: 4}})
	require.NoError(t, err)
	require.True(t, postgresCode(servingRegistrar.Register(ctx, "proof"), "42501"))
	t.Run("split principals", func(t *testing.T) {
		opsRegistrar, err := NewRegistrar(ops, verify, verify, Manifest{pod.Area: {pod.ImageDigest: 4}})
		require.NoError(t, err)
		require.True(t, postgresCode(opsRegistrar.Register(ctx, "proof"), "42501"))
		require.True(t, postgresCode(regLedger.Raise(ctx, map[string]int64{eventArea: 3}, observed(pod)), "42501"))
		_, err = regLedger.Inspect(ctx, []string{eventArea}, observed(pod))
		require.True(t, postgresCode(err, "42501"))
		require.True(t, postgresCode(opsDB.Exec("UPDATE dc_rollout_fence.rollout_protocol_advertisements SET drain_trusted = true").Error, "42501"))
	})
	require.Error(t, registrar.Heartbeat(ctx, "proof"))
	require.ErrorIs(t, ops.Raise(ctx, map[string]int64{eventArea: 3}, observed(pod)), ErrBlocked)
	require.NoError(t, registrar.Register(ctx, "proof"))
	require.NoError(t, registrar.Heartbeat(ctx, "proof"))
	t.Run("read-only status", func(t *testing.T) {
		unregistered := process(eventArea, "status-only")
		require.NoError(t, opsDB.Transaction(func(tx *gorm.DB) error {
			readOnly, err := NewLedger(tx, instance, time.Minute)
			if err != nil {
				return err
			}
			status, err := readOnly.Status(ctx, map[string]int64{eventArea: 3}, observed(pod, unregistered))
			if err == nil {
				require.Contains(t, status.Blockers, Blocker{eventArea, unregistered.PodUID, unregistered.Incarnation, MissingAdvertisement})
			}
			return err
		}, &sql.TxOptions{ReadOnly: true}))
	})
	t.Run("operator evidence", func(t *testing.T) {
		unregistered := process(eventArea, "inspect-only")
		report, err := ops.Inspect(ctx, []string{eventArea}, observed(pod, unregistered))
		require.NoError(t, err)
		require.Equal(t, report.Floors[eventArea]+1, report.NextLevels[eventArea])
		require.Contains(t, report.Blockers, Blocker{eventArea, unregistered.PodUID, unregistered.Incarnation, MissingAdvertisement})
		require.Len(t, report.Evidence, 1)
		evidence := report.Evidence[0]
		require.Equal(t, pod.PodUID, evidence.PodUID)
		require.Equal(t, pod.Incarnation, evidence.Incarnation)
		require.Equal(t, pod.ImageDigest, evidence.ImageDigest)
		require.EqualValues(t, 4, evidence.Level)
		require.Positive(t, evidence.LastSeenMillis)
		require.False(t, evidence.Drained)
	})
	require.ErrorIs(t, ops.Raise(ctx, map[string]int64{eventArea: 3}, observed()), ErrBlocked)
	require.NoError(t, reader.Refresh(ctx))
	require.False(t, reader.Allows(map[string]int64{eventArea: 3}))
	raiseWithPostgresGuard(t, ops, ownerDB, pod, 3, observed(pod))
	t.Run("already committed skips inventory", func(t *testing.T) {
		var result string
		require.NoError(t, opsDB.Raw("SELECT dc_rollout_fence.evaluate_inventory(current_database(), ?::jsonb, '[]', 60000)::text",
			`{"event-management":1}`).Row().Scan(&result))
		require.JSONEq(t, "[]", result)
		for _, level := range []int64{3, 1} {
			require.NoError(t, ops.Raise(ctx, map[string]int64{eventArea: level}, func(context.Context, string, []string, []Evidence) ([]Process, error) {
				return nil, fmt.Errorf("committed request must not read inventory")
			}))
		}
	})
	t.Run("inventory uses caller context", func(t *testing.T) {
		parent, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		deadline, _ := parent.Deadline()
		inventory := func(observeCtx context.Context, _ string, _ []string, _ []Evidence) ([]Process, error) {
			got, ok := observeCtx.Deadline()
			require.True(t, ok)
			require.Equal(t, deadline, got)
			return []Process{pod}, nil
		}
		require.ErrorIs(t, ops.Raise(parent, map[string]int64{eventArea: 9}, inventory), ErrBlocked)
	})
	t.Run("operator cannot shorten the departure grace period", func(t *testing.T) {
		var result string
		err := opsDB.Raw("SELECT dc_rollout_fence.evaluate_inventory(current_database(), ?::jsonb, '[]', 1)::text",
			`{"event-management":9}`).Row().Scan(&result)
		require.ErrorContains(t, err, "invalid rollout fence inventory or requirements")
	})
	t.Run("operator cannot record arbitrary drain", func(t *testing.T) {
		ghost := process("unauthorized-drain", "never-observed")
		ghost.State = ProcessState(3)
		err := ops.Raise(ctx, map[string]int64{ghost.Area: 2}, observed(ghost))
		require.Error(t, err)
		var exists bool
		require.NoError(t, ownerDB.Raw("SELECT EXISTS (SELECT FROM dc_rollout_fence.rollout_protocol_advertisements WHERE area = ?)", ghost.Area).Row().Scan(&exists))
		require.False(t, exists)
	})
	testPostgresFenceEvidence(t, instance, ops, ownerDB, registrarDB, legacy)
	t.Run("pending operation and guard acknowledgements", func(t *testing.T) {
		testPostgresFenceEpoch(t, instance, ownerDB, registrarDB, legacy, open, writer)
	})

	require.NoError(t, ownerDB.Exec(`INSERT INTO dc_rollout_fence.writer_generations VALUES
		(?, ?::regrole::oid, ?, 2), (?, ?::regrole::oid, ?, 3)`,
		eventArea, instance, instance, eventArea, writer, writer).Error)
	writerIdent := pgx.Identifier{writer}.Sanitize()
	require.NoError(t, ownerDB.Exec("GRANT USAGE ON SCHEMA dc_rollout_fence TO "+writerIdent).Error)
	require.NoError(t, ownerDB.Exec("GRANT EXECUTE ON FUNCTION dc_rollout_fence.check_writer(text) TO "+writerIdent).Error)
	require.NoError(t, ownerDB.Exec("CREATE TABLE dc_rollout_fence.test_protected (id bigint)").Error)
	require.NoError(t, ownerDB.Exec(`CREATE TRIGGER guard_test_protected BEFORE INSERT
		ON dc_rollout_fence.test_protected FOR EACH STATEMENT
		EXECUTE FUNCTION dc_rollout_fence.enforce_writer('event-management')`).Error)
	require.NoError(t, ownerDB.Exec("GRANT INSERT ON dc_rollout_fence.test_protected TO "+dbIdent+", "+writerIdent).Error)

	builder := open(writer)
	t.Run("savepoints", func(t *testing.T) {
		require.ErrorIs(t, builder.Transaction(func(tx *gorm.DB) error {
			return tx.Transaction(func(nested *gorm.DB) error {
				return CheckWriter(ctx, nested, eventArea)
			})
		}), ErrWriterTransaction)
		require.ErrorIs(t, builder.Transaction(func(tx *gorm.DB) error {
			if err := CheckWriter(ctx, tx, eventArea); err != nil {
				return err
			}
			if err := tx.SavePoint("fixture").Error; err != nil {
				return err
			}
			return CheckWriter(ctx, tx, eventArea)
		}), ErrWriterTransaction)
	})
	err = legacy.Transaction(func(tx *gorm.DB) error { return CheckWriter(ctx, tx, eventArea) })
	require.ErrorIs(t, err, ErrWriterBelowFloor)
	require.True(t, postgresCode(legacy.Exec("INSERT INTO dc_rollout_fence.test_protected VALUES (1)").Error, "P0F01"))
	require.NoError(t, builder.Transaction(func(tx *gorm.DB) error {
		if err := CheckWriter(ctx, tx, eventArea); err != nil {
			return err
		}
		return tx.Exec("INSERT INTO dc_rollout_fence.test_protected VALUES (2)").Error
	}))
	require.NoError(t, ownerDB.Exec("DROP TABLE dc_rollout_fence.test_protected").Error)
	require.NoError(t, install())
	require.NoError(t, reader.Refresh(ctx))
	require.True(t, reader.Allows(map[string]int64{eventArea: 3}))

	held := builder.Begin()
	defer held.Rollback()
	require.NoError(t, CheckWriter(ctx, held, eventArea))
	t.Run("overlapping writers", func(t *testing.T) {
		overlap := builder.Begin()
		defer overlap.Rollback()
		require.NoError(t, CheckWriter(ctx, overlap, eventArea))
		bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		err := ops.Raise(bounded, map[string]int64{eventArea: 4}, observed(pod))
		require.ErrorIs(t, err, ErrWritersBusy)
		require.ErrorContains(t, err, "writers busy, retry")
		require.NoError(t, bounded.Err())
	})
	t.Run("independent area", func(t *testing.T) {
		other := process("device-management", "other-area")
		require.NoError(t, registrarDB.Exec("SELECT dc_rollout_fence.advertise(?, ?, ?, ?, ?, ?, ?, true)",
			instance, other.Area, other.PodUID, other.PodName, other.Incarnation, other.ImageDigest, 4).Error)
		raiseWithPostgresGuard(t, ops, ownerDB, other, 4, observed(other))
	})
	require.NoError(t, held.Commit().Error)

	previous := builder.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	defer previous.Rollback()
	require.NoError(t, previous.Exec("SELECT 1").Error)
	raiseWithPostgresGuard(t, ops, ownerDB, pod, 4, observed(pod))
	require.True(t, postgresCode(CheckWriter(ctx, previous, eventArea), "40001"))
	require.ErrorIs(t, builder.Transaction(func(tx *gorm.DB) error {
		return CheckWriter(ctx, tx, eventArea)
	}), ErrWriterBelowFloor)

	t.Run("floor change invalidates a stale writer snapshot", func(t *testing.T) {
		stale := builder.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead})
		defer stale.Rollback()
		require.NoError(t, stale.Exec("SELECT 1").Error)
		require.NoError(t, ownerDB.Exec("UPDATE dc_rollout_fence.rollout_protocol_floors SET level = 5 WHERE area = ?", eventArea).Error)
		require.True(t, postgresCode(CheckWriter(ctx, stale, eventArea), "40001"))
	})

	for _, tc := range []struct{ object, create, grant, drop string }{
		{"view", "CREATE VIEW dc_rollout_fence.extra AS SELECT 1", "GRANT SELECT ON dc_rollout_fence.extra TO %s", "DROP VIEW dc_rollout_fence.extra"},
		{"sequence", "CREATE SEQUENCE dc_rollout_fence.extra", "GRANT USAGE ON SEQUENCE dc_rollout_fence.extra TO %s", "DROP SEQUENCE dc_rollout_fence.extra"},
		{"partitioned table", "CREATE TABLE dc_rollout_fence.extra (a int) PARTITION BY RANGE (a)", "GRANT SELECT ON dc_rollout_fence.extra TO %s", "DROP TABLE dc_rollout_fence.extra"},
		{"routine overload", "CREATE FUNCTION dc_rollout_fence.check_writer(integer) RETURNS integer LANGUAGE sql AS 'SELECT 1'", "GRANT EXECUTE ON FUNCTION dc_rollout_fence.check_writer(integer) TO %s", "DROP FUNCTION dc_rollout_fence.check_writer(integer)"},
	} {
		t.Run(tc.object, func(t *testing.T) {
			require.NoError(t, ownerDB.Exec(tc.create).Error)
			defer func() { require.NoError(t, ownerDB.Exec(tc.drop).Error) }()
			require.NoError(t, ownerDB.Exec(fmt.Sprintf(tc.grant, writerIdent)).Error)
			require.ErrorContains(t, install(), "ownership or grants exceed")
		})
	}
}

func execOn(t *testing.T, conn *pgx.Conn, query string) error {
	t.Helper()
	_, err := conn.Exec(t.Context(), query)
	return err
}

func testPostgresFenceEvidence(t *testing.T, instance string, ops *Ledger, ownerDB, registrarDB, legacy *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	advertise := func(p Process, level int64) {
		t.Helper()
		require.NoError(t, registrarDB.Exec("SELECT dc_rollout_fence.advertise(?, ?, ?, ?, ?, ?, ?, true)",
			instance, p.Area, p.PodUID, p.PodName, p.Incarnation, p.ImageDigest, level).Error)
	}
	// age returns the database time the heartbeat was aged from.
	age := func(p Process, duration time.Duration) int64 {
		t.Helper()
		now, err := databaseMillis(ownerDB)
		require.NoError(t, err)
		require.NoError(t, ownerDB.Exec(
			"UPDATE dc_rollout_fence.rollout_protocol_advertisements SET last_seen = ? WHERE area = ? AND pod_uid = ? AND incarnation = ?",
			now-duration.Milliseconds(), p.Area, p.PodUID, p.Incarnation).Error)
		return now
	}
	assertBlocked := func(t *testing.T, target map[string]int64, p Process, reason Reason, processes ...Process) {
		t.Helper()
		var failure *BlockedError
		require.ErrorAs(t, ops.Raise(ctx, target, observed(processes...)), &failure)
		require.Contains(t, failure.Blockers, Blocker{p.Area, p.PodUID, p.Incarnation, reason})
	}
	t.Run("production inventory acceptance controls", func(t *testing.T) {
		for _, name := range []string{"expired heartbeat", "same Pod restarted", "terminating", "old ReplicaSet", "never advertised"} {
			t.Run(name, func(t *testing.T) {
				current := process("acceptance-"+strings.ReplaceAll(name, " ", "-"), "current")
				p := process(current.Area, "other")
				advertise(current, 2)
				reason := MissingAdvertisement
				switch name {
				case "expired heartbeat":
					advertise(p, 2)
					age(p, 90*time.Second)
					reason = StaleAdvertisement
				case "same Pod restarted":
					advertise(p, 2)
					p.Incarnation = "container-2"
				case "terminating":
					advertise(p, 2)
					p.State = Terminating
					reason = ProcessNotRunning
				case "old ReplicaSet":
					p.ImageDigest = oldDigest
					advertise(p, 1)
					reason = ProtocolTooLow
				}
				target := map[string]int64{current.Area: 2}
				assertBlocked(t, target, p, reason, current, p)
				floors, err := ops.floors(ops.db, []string{current.Area})
				require.NoError(t, err)
				require.Zero(t, floors[current.Area])
				if name == "never advertised" {
					assertBlocked(t, target, p, UnconfirmedDeparture, current)
				}
			})
		}
	})
	t.Run("active migration Job blocks without leaving drain history", func(t *testing.T) {
		current, job := process("migration-job", "current"), process("migration-job", "job")
		job.State = ActiveJob
		advertise(current, 2)
		target := map[string]int64{current.Area: 2}
		assertBlocked(t, target, job, JobStillActive, current, job)
		raiseWithPostgresGuard(t, ops, ownerDB, current, 2, observed(current))
	})
	t.Run("same Pod is raisable after an OOM restart", func(t *testing.T) {
		old := process("oom-restart", "same-pod")
		current := old
		current.Incarnation = "container-2"
		advertise(old, 1)
		target := map[string]int64{old.Area: 2}
		exited := old
		exited.State = ContainerExited
		assertBlocked(t, target, current, MissingAdvertisement, current, exited)
		advertise(current, 2)
		assertBlocked(t, target, exited, UnexpiredDeparture, current, exited)
		age(old, 3*time.Minute)
		assertBlocked(t, target, old, UnconfirmedDeparture, current)
		assertBlocked(t, target, exited, UnconfirmedDeparture, current, exited, old)
		raiseWithPostgresGuard(t, ops, ownerDB, current, 2, observed(current, exited))
		floors, err := ops.floors(ops.db, []string{old.Area})
		require.NoError(t, err)
		require.EqualValues(t, 2, floors[old.Area])
		evidence, err := ops.readEvidence(ops.db, []string{old.Area})
		require.NoError(t, err)
		require.Len(t, evidence, 2)
		for _, row := range evidence {
			require.Equal(t, row.Incarnation == old.Incarnation, row.Drained)
		}
	})
	t.Run("replacement is raisable with a terminal Pod still present", func(t *testing.T) {
		old := process("evicted-pod", "evicted")
		current := process(old.Area, "replacement")
		advertise(old, 1)
		advertise(current, 2)
		old.State = Terminating
		target := map[string]int64{old.Area: 2}
		assertBlocked(t, target, old, ProcessNotRunning, current, old)
		old.State = Departed
		assertBlocked(t, target, old, UnexpiredDeparture, current, old)
		age(old, 3*time.Minute)
		raiseWithPostgresGuard(t, ops, ownerDB, current, 2, observed(current, old))
		floors, err := ops.floors(ops.db, []string{old.Area})
		require.NoError(t, err)
		require.EqualValues(t, 2, floors[old.Area])
	})
	t.Run("status freshness uses the database snapshot before observation", func(t *testing.T) {
		pod := process("slow-observation", "current")
		advertise(pod, 2)
		// The heartbeat is one second short of expiry: fresh at the snapshot, stale once the
		// 1.1s observation ends. An attempt where the database took that second before the
		// snapshot proves nothing, so it is repeated. The observation starts after the
		// snapshot's clock reading, so reaching it in time shows the reading was in time.
		judge := func(read func(Observe) ([]Blocker, error)) []Blocker {
			t.Helper()
			for range 5 {
				var reached int64
				aged := age(pod, 59*time.Second)
				blockers, err := read(func(context.Context, string, []string, []Evidence) ([]Process, error) {
					var err error
					if reached, err = databaseMillis(ownerDB); err != nil {
						return nil, err
					}
					return []Process{pod}, ownerDB.Exec("SELECT pg_sleep(1.1)").Error
				})
				require.NoError(t, err)
				require.NotZero(t, reached, "the inventory was not observed")
				if reached-aged < 900 {
					return blockers
				}
				t.Logf("repeating: the database took %dms to reach the observation", reached-aged)
			}
			require.FailNow(t, "the database was too slow in every attempt to take a snapshot of a fresh heartbeat")
			return nil
		}
		require.Empty(t, judge(func(observe Observe) ([]Blocker, error) {
			status, err := ops.Status(ctx, map[string]int64{pod.Area: 2}, observe)
			return status.Blockers, err
		}))
		for _, blocker := range judge(func(observe Observe) ([]Blocker, error) {
			inspection, err := ops.Inspect(ctx, []string{pod.Area}, observe)
			return inspection.Blockers, err
		}) {
			require.NotEqual(t, pod.Area, blocker.Area)
		}
	})
	t.Run("inspection reports the database clock it judged freshness at", func(t *testing.T) {
		// The replay preflight judges heartbeats at this instant, never at the CLI's wall clock:
		// it must be the database's own reading, taken inside the inspection's snapshot.
		pod := process("inspection-clock", "current")
		advertise(pod, 1)
		before, err := databaseMillis(ownerDB)
		require.NoError(t, err)
		inspection, err := ops.Inspect(ctx, []string{pod.Area}, observed(pod))
		require.NoError(t, err)
		after, err := databaseMillis(ownerDB)
		require.NoError(t, err)
		require.GreaterOrEqual(t, inspection.AsOfMillis, before)
		require.LessOrEqual(t, inspection.AsOfMillis, after)
	})
	t.Run("departed process requires two heartbeat lifetimes", func(t *testing.T) {
		current, old := process("departure", "replacement"), process("departure", "original")
		old.PodName = current.PodName
		advertise(current, 2)
		advertise(old, 1)
		require.NoError(t, ownerDB.Exec("INSERT INTO dc_rollout_fence.writer_generations VALUES (?, ?::regrole::oid, ?, 1)",
			old.Area, instance, instance).Error)
		checkLegacy := func() error {
			return legacy.Transaction(func(tx *gorm.DB) error { return CheckWriter(ctx, tx, old.Area) })
		}
		require.NoError(t, checkLegacy())
		old.State = Departed
		target := map[string]int64{current.Area: 2}
		assertBlocked(t, target, old, UnexpiredDeparture, current, old)
		age(old, 90*time.Second)
		assertBlocked(t, target, old, UnexpiredDeparture, current, old)
		age(old, 3*time.Minute)
		assertBlocked(t, target, old, UnconfirmedDeparture, current)
		wrongName := old
		wrongName.PodName = "unrelated"
		assertBlocked(t, target, wrongName, UnconfirmedDeparture, current, wrongName)
		raiseWithPostgresGuard(t, ops, ownerDB, current, 2, observed(current, old))
		require.ErrorIs(t, checkLegacy(), ErrWriterBelowFloor)
		evidence, err := ops.readEvidence(ops.db, []string{old.Area})
		require.NoError(t, err)
		require.Len(t, evidence, 2)
		for _, row := range evidence {
			require.Equal(t, row.PodUID == old.PodUID, row.Drained)
		}
		require.Error(t, registrarDB.Exec("SELECT dc_rollout_fence.advertise(?, ?, ?, ?, ?, ?, ?, false)",
			instance, old.Area, old.PodUID, old.PodName, old.Incarnation, old.ImageDigest, 1).Error)
	})
}

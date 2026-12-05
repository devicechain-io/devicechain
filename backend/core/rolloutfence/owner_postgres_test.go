// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"crypto/rand"
	"database/sql"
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
	owner := LoginRoleName(instance, OwnerLoginKey)
	operator := LoginRoleName(instance, OperatorLoginKey)
	writer := instance + "_writer"
	provisioner := instance + "_provisioner"
	for _, role := range []string{instance, owner, operator, writer, provisioner} {
		ident := pgx.Identifier{role}.Sanitize()
		require.NoError(t, execOn(t, admin, "CREATE ROLE "+ident+" LOGIN NOINHERIT PASSWORD 'fence-test-password'"))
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
		pool := stdlib.OpenDB(*roleConfig)
		t.Cleanup(func() { _ = pool.Close() })
		db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{
			Logger: logger.Default.LogMode(logger.Silent),
		})
		require.NoError(t, err)
		return db.WithContext(ctx)
	}

	legacy := open(instance)
	require.NoError(t, legacy.Exec(`CREATE SCHEMA "user-management"`).Error)
	require.NoError(t, legacy.Exec(`CREATE TABLE "user-management".rollout_protocol_floors
		(instance text, area text, level bigint, PRIMARY KEY (instance, area))`).Error)
	require.NoError(t, legacy.Exec(`CREATE TABLE "user-management".rollout_protocol_advertisements
		(instance text, area text, pod_uid text, incarnation text, image_digest text,
		level bigint, last_seen bigint, PRIMARY KEY (instance, area, pod_uid, incarnation))`).Error)
	require.NoError(t, legacy.Exec(`INSERT INTO "user-management".rollout_protocol_floors VALUES (?, ?, 2)`,
		instance, eventArea).Error)
	pod := process(eventArea, "current-pod")
	require.NoError(t, legacy.Exec(`INSERT INTO "user-management".rollout_protocol_advertisements
		VALUES (?, ?, ?, ?, ?, 4, ?)`, instance, pod.Area, pod.PodUID, pod.Incarnation, pod.ImageDigest, time.Now().UnixMilli()).Error)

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
	require.NoError(t, install())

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
			"SELECT dc_rollout_fence.evaluate_inventory(current_database(), '{}', '[]', 60000, true)",
		} {
			require.True(t, postgresCode(db.Exec(statement).Error, "42501"), statement)
		}
	}
	ownerDB := open(owner)
	require.True(t, postgresCode(ownerDB.Exec(
		"UPDATE dc_rollout_fence.rollout_protocol_floors SET level = 1").Error, "P0F02"))

	opsDB := open(operator)
	ops, err := NewLedger(opsDB, instance, time.Minute)
	require.NoError(t, err)
	verify := func(context.Context, string) (Identity, error) {
		return Identity{Instance: instance, Process: pod}, nil
	}
	registrar, err := NewRegistrar(ops, verify, verify, Manifest{pod.Area: {pod.ImageDigest: 4}})
	require.NoError(t, err)
	servingRegistrar, err := NewRegistrar(oldLedger, verify, verify, Manifest{pod.Area: {pod.ImageDigest: 4}})
	require.NoError(t, err)
	require.True(t, postgresCode(servingRegistrar.Register(ctx, "proof"), "42501"))
	require.Error(t, registrar.Heartbeat(ctx, "proof"))
	require.ErrorIs(t, ops.Raise(ctx, map[string]int64{eventArea: 3}, observed(pod)), ErrBlocked)
	require.NoError(t, registrar.Register(ctx, "proof"))
	require.NoError(t, registrar.Heartbeat(ctx, "proof"))
	require.ErrorIs(t, ops.Raise(ctx, map[string]int64{eventArea: 3}, observed()), ErrBlocked)
	require.NoError(t, reader.Refresh(ctx))
	require.False(t, reader.Allows(map[string]int64{eventArea: 3}))
	require.NoError(t, ops.Raise(ctx, map[string]int64{eventArea: 3}, observed(pod)))
	require.ErrorIs(t, ops.Raise(ctx, map[string]int64{eventArea: 1}, observed(pod)), ErrLowerFloor)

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
	require.True(t, postgresCode(opsDB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout = '100ms'").Error; err != nil {
			return err
		}
		locked, err := NewLedger(tx, instance, time.Minute)
		if err != nil {
			return err
		}
		return locked.Raise(ctx, map[string]int64{eventArea: 4}, observed(pod))
	}), "55P03"))
	require.NoError(t, held.Commit().Error)

	previous := builder.Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	defer previous.Rollback()
	require.NoError(t, previous.Exec("SELECT 1").Error)
	require.NoError(t, ops.Raise(ctx, map[string]int64{eventArea: 4}, observed(pod)))
	require.True(t, postgresCode(CheckWriter(ctx, previous, eventArea), "40001"))
	require.ErrorIs(t, builder.Transaction(func(tx *gorm.DB) error {
		return CheckWriter(ctx, tx, eventArea)
	}), ErrWriterBelowFloor)
}

func execOn(t *testing.T, conn *pgx.Conn, query string) error {
	t.Helper()
	_, err := conn.Exec(t.Context(), query)
	return err
}

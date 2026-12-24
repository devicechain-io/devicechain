// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package rdb_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"testing"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// TestLoginActsAsSchemaOwner pins the PostgreSQL behaviour a per-area login relies on:
// `ALTER ROLE login SET role = owner` makes every session of the login act as the NOLOGIN
// role that owns the schema, while session_user stays the login. The roles are made by a
// CREATEROLE role that is no superuser, as dcctl's provisioner is.
func TestLoginActsAsSchemaOwner(t *testing.T) {
	ctx := t.Context()
	host, port := fxServer(t)
	raw := make([]byte, 4)
	_, err := rand.Read(raw)
	require.NoError(t, err)
	id := "orl-" + hex.EncodeToString(raw)
	prov, owner, login, plain := id+"_prov", id+"_owner", id+"_login", id+"_plain"
	q := rdb.QuoteIdentifier
	const pw = "fx-owner-login-pw"
	dsn := func(user, pass, db string) string {
		return fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable search_path=area,public", host, port, user, pass, db)
	}
	open := func(user, pass, db string) *pgx.Conn {
		t.Helper()
		c, err := pgx.Connect(ctx, dsn(user, pass, db))
		require.NoError(t, err)
		t.Cleanup(func() { c.Close(context.Background()) })
		return c
	}
	exec := func(c *pgx.Conn, stmts ...string) {
		t.Helper()
		for _, s := range stmts {
			_, err := c.Exec(ctx, s)
			require.NoError(t, err, s)
		}
	}
	super := open("postgres", "postgres", "postgres")
	dbs := []string{id, id + "-shard"}
	t.Cleanup(func() {
		bg := context.Background()
		for _, d := range dbs {
			super.Exec(bg, "DROP DATABASE IF EXISTS "+q(d)+" WITH (FORCE)")
		}
		for _, r := range []string{login, plain, id + "_tenant-purge", owner, prov} {
			super.Exec(bg, "DROP ROLE IF EXISTS "+q(r))
		}
	})
	exec(super, "CREATE ROLE "+q(prov)+" LOGIN CREATEROLE CREATEDB PASSWORD '"+pw+"'")
	p := open(prov, pw, "postgres")
	exec(p,
		"CREATE ROLE "+q(owner)+" NOLOGIN",
		"CREATE ROLE "+q(login)+" LOGIN NOINHERIT PASSWORD '"+pw+"'",
		"CREATE ROLE "+q(plain)+" LOGIN NOINHERIT PASSWORD '"+pw+"'",
		"GRANT "+q(owner)+" TO "+q(login)+" WITH SET TRUE, INHERIT FALSE",
		"ALTER ROLE "+q(login)+" SET role = "+q(owner),
	)
	for _, d := range dbs {
		exec(super, "CREATE DATABASE "+q(d))
		c := open("postgres", "postgres", d)
		exec(c, "REVOKE ALL ON DATABASE "+q(d)+" FROM PUBLIC",
			"GRANT CONNECT ON DATABASE "+q(d)+" TO "+q(login)+","+q(plain),
			"GRANT TEMP ON DATABASE "+q(d)+" TO "+q(owner),
			"CREATE SCHEMA area AUTHORIZATION "+q(owner))
	}
	who := func(c *pgx.Conn) (session, current string) {
		t.Helper()
		require.NoError(t, c.QueryRow(ctx, "SELECT session_user::text, current_user::text").Scan(&session, &current))
		return
	}
	acts := func(c *pgx.Conn, want string, when string) {
		t.Helper()
		session, current := who(c)
		require.Equal(t, login, session, when)
		require.Equal(t, want, current, when)
	}

	c := open(login, pw, id)
	acts(c, owner, "new connection")
	other := open(plain, pw, id)
	_, current := who(other)
	require.Equal(t, plain, current, "control: a login without the setting acts as itself")
	_, err = other.Exec(ctx, "CREATE TABLE area.no (id int)")
	require.Equal(t, "42501", rdb.SQLState(err))

	exec(c, `CREATE TABLE area.t (id bigserial PRIMARY KEY, who text DEFAULT session_user)`,
		`CREATE FUNCTION area.stamp() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS
		 $$BEGIN NEW.who := session_user || '/' || current_user; RETURN NEW; END$$`,
		`CREATE TRIGGER stamp BEFORE INSERT ON area.t FOR EACH ROW EXECUTE FUNCTION area.stamp()`)
	var tableOwner, stamped string
	require.NoError(t, c.QueryRow(ctx, "SELECT pg_get_userbyid(relowner) FROM pg_class WHERE oid = 'area.t'::regclass").Scan(&tableOwner))
	require.Equal(t, owner, tableOwner, "created objects belong to the owner role")

	n, err := c.CopyFrom(ctx, pgx.Identifier{"area", "t"}, []string{"id"}, pgx.CopyFromRows([][]any{{int64(100)}}))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NoError(t, c.QueryRow(ctx, "SELECT who FROM area.t WHERE id = 100").Scan(&stamped))
	require.Equal(t, login+"/"+owner, stamped, "a trigger under COPY sees the login")

	exec(c, "SELECT pg_advisory_lock(42)")
	var got bool
	require.NoError(t, other.QueryRow(ctx, "SELECT pg_try_advisory_lock(42)").Scan(&got))
	require.False(t, got)
	exec(c, "SELECT pg_advisory_unlock(42)")

	exec(c, "BEGIN", "CREATE TEMP TABLE stage (id int) ON COMMIT DROP", "INSERT INTO stage VALUES (1)", "COMMIT")

	exec(c, "BEGIN", "SET LOCAL role = none")
	acts(c, login, "SET LOCAL role = none")
	exec(c, "ROLLBACK")
	acts(c, owner, "after the transaction")
	for _, reset := range []string{"RESET ROLE", "RESET ALL", "RESET SESSION AUTHORIZATION", "DISCARD ALL"} {
		fresh := open(login, pw, id)
		exec(fresh, reset)
		_, current := who(fresh)
		t.Logf("after %s: acts as the owner = %t", reset, current == owner)
	}

	// pgx's pools: neither resets a session with SQL between uses.
	pool, err := pgxpool.New(ctx, dsn(login, pw, id)+" pool_max_conns=1")
	require.NoError(t, err)
	defer pool.Close()
	cfg, err := pgx.ParseConfig(dsn(login, pw, id))
	require.NoError(t, err)
	std := stdlib.OpenDB(*cfg)
	defer std.Close()
	std.SetMaxOpenConns(1)
	for range 3 {
		var s, u string
		require.NoError(t, pool.QueryRow(ctx, "SELECT session_user::text, current_user::text").Scan(&s, &u))
		require.Equal(t, []string{login, owner}, []string{s, u})
		tx, err := std.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		require.NoError(t, err)
		require.NoError(t, tx.QueryRow("SELECT session_user::text, current_user::text").Scan(&s, &u))
		require.Equal(t, []string{login, owner}, []string{s, u})
		require.NoError(t, tx.Rollback())
	}

	// The service's own manager, which migrates at startup.
	f := &grantFixture{t: t, host: host, port: port, instance: id}
	exec(open("postgres", "postgres", id), "GRANT CREATE ON DATABASE "+q(id)+" TO "+q(owner))
	m := f.manager(login, pw, rdb.ModeOwner, 2, nil)
	require.NoError(t, m.ExecuteInitialize(ctx))
	require.NoError(t, m.Database.Raw(`SELECT pg_get_userbyid(relowner) FROM pg_class WHERE oid = '"fx-area".fx_widgets'::regclass`).Scan(&tableOwner).Error)
	require.Equal(t, owner, tableOwner)
	sqldb, err := m.Database.DB()
	require.NoError(t, err)
	require.NoError(t, sqldb.Close())

	// The owner gives the tenant purge its rows, and no rights on the writer floors. A
	// login that does not exist yet does not stop the service.
	purge := id + "_tenant-purge"
	migrate := func() {
		t.Helper()
		m := f.manager(login, pw, rdb.ModeOwner, 1, nil)
		m.Microservice.FunctionalArea = "device-management"
		m.Migrations = append(m.Migrations, &gormigrate.Migration{ID: "20270101000000", Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`CREATE TABLE "device-management".things (id bigserial, tenant_id text);
				CREATE TABLE "device-management".control_writer_admission (id int);
				CREATE TABLE "device-management".control_writer_generations (id int)`).Error
		}})
		require.NoError(t, m.ExecuteInitialize(ctx))
		pool, err := m.Database.DB()
		require.NoError(t, err)
		require.NoError(t, pool.Close())
	}
	migrate()
	exec(p, "CREATE ROLE "+q(purge)+" LOGIN NOINHERIT PASSWORD '"+pw+"'")
	exec(open("postgres", "postgres", id), "GRANT CONNECT ON DATABASE "+q(id)+" TO "+q(purge))
	eraser := open(purge, pw, id)
	try := func(want, stmt string) {
		t.Helper()
		_, err := eraser.Exec(ctx, stmt)
		require.Equal(t, want, rdb.SQLState(err), "%s: %v", stmt, err)
	}
	try("42501", `DELETE FROM "device-management".things`)
	migrate()
	try("", `INSERT INTO "device-management".things(tenant_id) VALUES ('a'); UPDATE "device-management".things SET tenant_id = 'b'; DELETE FROM "device-management".things`)
	for _, floor := range []string{"control_writer_admission", "control_writer_generations"} {
		for _, stmt := range []string{"SELECT FROM %s", "INSERT INTO %s VALUES (1)", "UPDATE %s SET id = 1", "DELETE FROM %s"} {
			try("42501", fmt.Sprintf(stmt, `"device-management".`+floor))
		}
	}
	try("42501", `CREATE TABLE "device-management".mine (id int)`)
	try("42501", `TRUNCATE "device-management".things`)

	// The setting is on the role, not on one database, so shard databases have it too.
	acts(open(login, pw, dbs[1]), owner, "shard database")

	// PostgreSQL shows a session's age only to a role with the privileges of its login. A lock
	// installer that acts as the owner must still see its own login's sessions, and must say that it
	// cannot tell the age of another login's.
	exec(c, "GRANT USAGE ON SCHEMA area TO "+q(plain), "GRANT INSERT ON area.t TO "+q(plain))
	gormed, err := gorm.Open(postgres.New(postgres.Config{Conn: std}), &gorm.Config{})
	require.NoError(t, err)
	exec(c, "BEGIN", "INSERT INTO area.t(id) VALUES (7)")
	h, err := rdb.ReadBusyTableForTest(gormed, "area.t")
	require.NoError(t, err)
	require.Equal(t, []bool{true, true, false}, h, "busy, stuck, unknown: a session of the same login")
	exec(c, "ROLLBACK")
	exec(other, "BEGIN", "INSERT INTO area.t(id) VALUES (7)")
	h, err = rdb.ReadBusyTableForTest(gormed, "area.t")
	require.NoError(t, err)
	require.Equal(t, []bool{true, false, true}, h, "busy, stuck, unknown: a session of another login")
	exec(other, "ROLLBACK")

	// Without the membership the setting cannot apply: the session has no rights at all.
	exec(p, "REVOKE "+q(owner)+" FROM "+q(login))
	bare, err := pgx.Connect(ctx, dsn(login, pw, id))
	if err != nil {
		t.Logf("a login whose membership is gone is refused: %s", rdb.SQLState(err))
		return
	}
	defer bare.Close(ctx)
	acts(bare, login, "membership revoked")
	_, err = bare.Exec(ctx, "SELECT * FROM area.t")
	require.Equal(t, "42501", rdb.SQLState(err))
}

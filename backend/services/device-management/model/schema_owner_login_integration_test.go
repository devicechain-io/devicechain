// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The real chain and a certificate revocation upload, which stages its entries in a temporary table,
// run as a login that acts as the schema's NOLOGIN owner and has only what dcctl grants: CONNECT for
// the login, TEMPORARY for the owner. The chain gives the tenant deletion login its rows, which is
// enough for a whole sweep above the raised writer floor, which it may only read.
func TestSchemaOwnerLoginRunsTheChainAndImportsACrl(t *testing.T) {
	ctx := t.Context()
	id := fmt.Sprintf("dcown%d", time.Now().UnixNano())
	mgr := postgresRdbManagerUnstarted(t, id, schema.Migrations)
	conf := mgr.InstanceConfig.Configuration
	open := func(user, password string) *gorm.DB {
		t.Helper()
		db, err := gorm.Open(postgres.Open(fmt.Sprintf("host=%v port=%v user=%s password='%s' dbname=%s sslmode=disable",
			conf["hostname"], conf["port"], user, password, id)), &gorm.Config{})
		require.NoError(t, err)
		pool, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = pool.Close() })
		return db
	}
	const pw = "owner-login-pw"
	mgr.AfterMigrations = schema.ControlWriterFloor.AfterMigrations(id)
	owner, serve, purge := id+"_dm-migrate", id+"_dm-serve", id+"_tenant-purge"
	q := rdb.QuoteIdentifier
	super := open(fmt.Sprint(conf["username"]), fmt.Sprint(conf["password"]))
	t.Cleanup(func() {
		db := super.WithContext(context.Background())
		for _, role := range []string{purge, serve, owner} {
			db.Exec("DROP OWNED BY " + q(role) + " CASCADE")
			db.Exec("DROP ROLE " + q(role))
		}
	})
	for _, stmt := range []string{
		"CREATE ROLE " + q(owner) + " NOLOGIN",
		"CREATE ROLE " + q(serve) + " LOGIN NOINHERIT PASSWORD '" + pw + "'",
		"CREATE ROLE " + q(purge) + " LOGIN NOINHERIT PASSWORD '" + pw + "'",
		"GRANT " + q(owner) + " TO " + q(serve) + " WITH SET TRUE, INHERIT FALSE",
		"ALTER ROLE " + q(serve) + " SET role = " + q(owner),
		"REVOKE ALL ON DATABASE " + q(id) + " FROM PUBLIC",
		"GRANT CONNECT ON DATABASE " + q(id) + " TO " + q(serve) + ", " + q(purge),
		"GRANT TEMPORARY ON DATABASE " + q(id) + " TO " + q(owner),
		`CREATE SCHEMA "device-management" AUTHORIZATION ` + q(owner),
	} {
		require.NoError(t, super.Exec(stmt).Error, stmt)
	}
	conf["username"], conf["password"] = serve, pw
	require.NoError(t, mgr.ExecuteInitialize(ctx))
	var session, current string
	require.NoError(t, mgr.Database.Raw("SELECT session_user, current_user").Row().Scan(&session, &current))
	require.Equal(t, []string{serve, owner}, []string{session, current})
	var foreign int
	require.NoError(t, super.Raw(`SELECT count(*) FROM pg_class WHERE relnamespace = '"device-management"'::regnamespace AND relowner <> ?::regrole`, q(owner)).Scan(&foreign).Error)
	require.Zero(t, foreign, "objects of the chain that another role owns")

	f := pgCertFixtureOn(t, pgFixtureOn(t, mgr))
	const n = 2_000
	serials := make([]*big.Int, n)
	for i := range serials {
		serials[i] = big.NewInt(int64(1_000_000 + i))
	}
	res, err := f.putVia(f.api, f.ca.crl(t, crlSpec{number: big.NewInt(1), revoked: revokedSerials(serials...)}))
	require.NoError(t, err)
	require.Equal(t, n, res.NewlyRevoked)
	require.NoError(t, super.Exec("REVOKE TEMPORARY ON DATABASE "+q(id)+" FROM "+q(owner)).Error)
	_, err = f.putVia(f.api, f.ca.crl(t, crlSpec{number: big.NewInt(2), revoked: revokedSerials(serials...)}))
	require.Equal(t, "42501", rdb.SQLState(err), "control: the import needs the grant: %v", err)

	eraser := open(purge, pw)
	raised := controljournal.ReadinessEvidence{}
	require.NoError(t, raised.ProveComponents(super, "device-management"))
	require.True(t, raised.WriterFloorRaised, "the deletion must run above the floor")
	plan, err := tenantpurge.Classify(ctx, eraser)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	now := time.Now().UTC().Add(-time.Second).Truncate(time.Microsecond)
	_, err = tenantpurge.PlantFence(ctx, eraser, plan, f.tenant, now, now, nil)
	require.NoError(t, err)
	swept, err := tenantpurge.Sweep(ctx, eraser, plan, f.tenant, now, nil)
	require.NoError(t, err)
	require.Greater(t, swept.Rows, int64(n))
	left, err := tenantpurge.Residue(ctx, eraser, plan, f.tenant, now)
	require.NoError(t, err)
	require.Zero(t, left.Rows)
	for _, floor := range []string{"control_writer_admission", "control_writer_generations"} {
		require.NoError(t, eraser.Exec(`SELECT FROM "device-management".`+floor).Error, floor)
		require.Equal(t, "42501", rdb.SQLState(eraser.Exec(`DELETE FROM "device-management".`+floor).Error), floor)
	}
	require.NoError(t, schema.CheckControlWriterAdmission(super), "the grants break the check that later migrations and a raise repeat")
	require.Equal(t, "42501", rdb.SQLState(eraser.Exec(`CREATE TABLE "device-management".mine (id int)`).Error))
}

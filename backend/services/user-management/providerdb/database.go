// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package providerdb defines the database contract shared by the offline
// provider migration and the dedicated UM process.
package providerdb

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

const Area = "user-management"

func Marker(issuer string) string { return "devicechain-provider-identity:v1:" + issuer }

// The account directory, OAuth client and revocations are operator-owned.
// Enrolment may finish a pending account, never create one or issue grants.
func Grants() []rdb.Grant {
	const s, i, u, d = rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate, rdb.PrivDelete
	out := []rdb.Grant{
		{Table: "audit_events", Privs: []rdb.Priv{s, i}, Sequences: true},
		{Table: "iam_identities", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"enabled", "password_hash", "session_epoch", "password_from_invitation", "updated_at"}}},
		{Table: "provider_enrollments", Privs: []rdb.Priv{s, d}},
		{Table: "iam_mfa_factors", Privs: []rdb.Priv{s, i, u, d}, Sequences: true},
		{Table: "iam_mfa_source_failures", Privs: []rdb.Priv{s, i, u, d}},
		{Table: "iam_mfa_recovery_codes", Privs: []rdb.Priv{s, i, d}, Columns: map[rdb.Priv][]string{u: {"used_at"}}, Sequences: true},
		{Table: "secrets", Privs: []rdb.Priv{s, i, d}, Sequences: true},
		{Table: "signing_keys", Privs: []rdb.Priv{s, i, u, d}, Sequences: true},
	}
	for _, table := range []string{rdb.MigrationTableName(Area), rdb.FenceTable, "iam_oauth_clients", "iam_tenants", "iam_memberships", "iam_roles", "iam_invitations", "iam_idp_connections", "iam_identity_links", "iam_service_accounts", "iam_identity_system_roles", "iam_membership_tenant_roles", "provider_actions", "provider_realms"} {
		out = append(out, rdb.Grant{Table: table, Privs: []rdb.Priv{s}})
	}
	return out
}

// Serving never takes the owner path. Check the specific role as well as
// core's effective privilege checks, even with an otherwise identical ACL.
func Serving(ms *core.Microservice, cfg config.DatastoreConfiguration) (*rdb.RdbManager, error) {
	if ms.FunctionalArea != Area || ms.InstanceId == "" || cfg.Configuration["username"] != rdb.AreaRoleName(ms.InstanceId, Area) {
		return nil, errors.New("wrong provider identity runtime login")
	}
	db := rdb.NewRdbManager(ms, core.NewNoOpLifecycleCallbacks(), Migrations, cfg, config.MicroserviceDatastoreConfiguration{})
	db.Mode = rdb.ModeVerifyOnly
	db.RuntimeGrants = Grants()
	return db, nil
}

// Migrate rechecks the marker on the owner coordinates before running DDL.
func Migrate(ctx context.Context, ms *core.Microservice, issuer string) error {
	return MigrateFenced(ctx, ms, issuer, nil)
}

func MigrateFenced(ctx context.Context, ms *core.Microservice, issuer string, check func(context.Context) error) error {
	if err := CheckMigrationTarget(ctx, ms, issuer); err != nil {
		return err
	}
	db := MigrationManager(ms)
	db.BeforeMigrationCommit = check
	return db.RunMigrate(ctx)
}

// CheckMigrationTarget verifies the database marker as the migration owner.
func CheckMigrationTarget(ctx context.Context, ms *core.Microservice, issuer string) error {
	cfg := ms.InstanceConfiguration.Persistence.Rdb
	pool := config.MicroserviceDatastoreConfiguration{}
	guest := rdb.NewGuest(ms, "provider-migrate", cfg, pool)
	if err := guest.Initialize(ctx); err != nil {
		return err
	}
	defer guest.Close()
	if err := guest.Connect(ctx); err != nil {
		return err
	}
	var marker string
	if ms.FunctionalArea != Area || issuer == "" || guest.DB(ctx).Raw(`SELECT pg_catalog.shobj_description(oid,'pg_database') FROM pg_catalog.pg_database WHERE datname=current_database() AND datdba=(SELECT oid FROM pg_catalog.pg_roles WHERE rolname=current_user)`).Row().Scan(&marker) != nil || marker != Marker(issuer) {
		return errors.New("unmarked provider identity database or wrong owner")
	}
	return nil
}

// MigrationManager supplies the same chain and grants to offline installers.
func MigrationManager(ms *core.Microservice) *rdb.RdbManager {
	db := rdb.NewRdbManager(ms, core.NewNoOpLifecycleCallbacks(), Migrations, ms.InstanceConfiguration.Persistence.Rdb, config.MicroserviceDatastoreConfiguration{})
	db.RuntimeGrants = Grants()
	return db
}

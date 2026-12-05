// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// OwnerLoginKey and OperatorLoginKey are the keys for the two dcctl-managed
// instance logins. Only provisioning uses the owner. The operator authenticates
// the registrar and inventory observer and can call their routines.
const (
	OwnerLoginKey    = "fence-own"
	OperatorLoginKey = "fence-ops"
)

// LoginRoleName keeps the per-instance suffix namespace separate from
// PostgreSQL's reserved pg_ prefix, including for the instance named pg.
func LoginRoleName(instance, key string) string {
	if instance == "pg" {
		return "_pg_" + key
	}
	return instance + "_" + key
}

const (
	floorTable         = "rollout_protocol_floors"
	advertisementTable = "rollout_protocol_advertisements"
)

// Install provisions the private fence schema on the instance database. It runs
// in a provisioner transaction under dcctl's instance operation lease. The
// provisioner administers the instance, owner and operator logins.
func Install(ctx context.Context, tx pgx.Tx, instance string) error {
	var database string
	if err := tx.QueryRow(ctx, "SELECT current_database()").Scan(&database); err != nil {
		return err
	}
	if instance != database {
		return fmt.Errorf("rollout fence: instance %q does not match database %q", instance, database)
	}
	owner := LoginRoleName(instance, OwnerLoginKey)
	operator := LoginRoleName(instance, OperatorLoginKey)
	ownerIdent := pgx.Identifier{owner}.Sanitize()
	servingIdent := pgx.Identifier{instance}.Sanitize()

	// Only the provisioner may switch to the owner. The owner inherits the
	// old table owner's privileges just within this transaction for the move.
	if err := execFenceSQL(ctx, tx, []string{
		"SET LOCAL search_path = pg_catalog, pg_temp",
		"GRANT " + ownerIdent + " TO CURRENT_USER WITH SET TRUE, INHERIT FALSE",
		"GRANT " + servingIdent + " TO " + ownerIdent + " WITH SET FALSE, INHERIT TRUE",
		"SET LOCAL ROLE " + ownerIdent,
		"CREATE SCHEMA IF NOT EXISTS dc_rollout_fence",
	}); err != nil {
		return err
	}
	var schemaOwned bool
	if err := tx.QueryRow(ctx, `SELECT nspowner = current_user::regrole FROM pg_namespace
		WHERE nspname = 'dc_rollout_fence'`).Scan(&schemaOwned); err != nil {
		return err
	}
	if !schemaOwned {
		return fmt.Errorf("rollout fence: private schema is not owned by %q", owner)
	}
	for _, table := range []string{floorTable, advertisementTable} {
		if err := moveFenceTable(ctx, tx, table, ownerIdent); err != nil {
			return err
		}
	}
	if err := execFenceSQL(ctx, tx, fenceSchemaV1); err != nil {
		return err
	}
	if err := execFenceSQL(ctx, tx, fenceGrants(instance, operator)); err != nil {
		return err
	}
	if err := execFenceSQL(ctx, tx, []string{
		"RESET ROLE",
		"REVOKE " + servingIdent + " FROM " + ownerIdent,
		"SET LOCAL ROLE " + ownerIdent,
	}); err != nil {
		return err
	}

	var grantsOK bool
	if err := tx.QueryRow(ctx, verifyFenceGrantsSQL, owner, instance, operator).Scan(&grantsOK); err != nil {
		return fmt.Errorf("rollout fence: verifying ownership and grants: %w", err)
	}
	if !grantsOK {
		return fmt.Errorf("rollout fence: ownership or grants exceed the fence privilege contract")
	}
	return execFenceSQL(ctx, tx, []string{
		"RESET ROLE",
		"GRANT " + ownerIdent + " TO CURRENT_USER WITH SET FALSE, INHERIT FALSE",
	})
}

func moveFenceTable(ctx context.Context, tx pgx.Tx, table, ownerIdent string) error {
	oldTable := pgx.Identifier{"user-management", table}.Sanitize()
	newTable := pgx.Identifier{"dc_rollout_fence", table}.Sanitize()
	var oldExists, newExists bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL, to_regclass($2) IS NOT NULL",
		oldTable, newTable).Scan(&oldExists, &newExists); err != nil {
		return err
	}
	if !oldExists {
		return nil
	}
	if newExists {
		// A fresh release can create the slice 1 tables after provisioning
		// the private schema. The appended migration removes the empty copies.
		var empty bool
		if err := tx.QueryRow(ctx, "SELECT NOT EXISTS (SELECT FROM "+oldTable+")").Scan(&empty); err != nil {
			return err
		}
		if !empty {
			return fmt.Errorf("rollout fence: both schemas contain %s; refusing to discard legacy data", table)
		}
		return nil
	}
	return execFenceSQL(ctx, tx, []string{
		"ALTER TABLE " + oldTable + " SET SCHEMA dc_rollout_fence",
		"ALTER TABLE " + newTable + " OWNER TO " + ownerIdent,
	})
}

func execFenceSQL(ctx context.Context, tx pgx.Tx, statements []string) error {
	for _, statement := range statements {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return fmt.Errorf("rollout fence: installing private schema: %w", err)
		}
	}
	return nil
}

// This SQL snapshot is used when there is no slice 1 table to move. The added
// trust bit makes carried-forward advertisements require a verified startup.
var fenceSchemaV1 = []string{
	`CREATE TABLE IF NOT EXISTS dc_rollout_fence.rollout_protocol_floors (
		instance text NOT NULL,
		area text NOT NULL,
		level bigint NOT NULL CHECK (level > 0),
		PRIMARY KEY (instance, area)
	)`,
	`CREATE TABLE IF NOT EXISTS dc_rollout_fence.rollout_protocol_advertisements (
		instance text NOT NULL,
		area text NOT NULL,
		pod_uid text NOT NULL,
		incarnation text NOT NULL,
		image_digest text NOT NULL,
		level bigint NOT NULL CHECK (level > 0),
		last_seen bigint NOT NULL CHECK (last_seen > 0),
		PRIMARY KEY (instance, area, pod_uid, incarnation)
	)`,
	`ALTER TABLE dc_rollout_fence.rollout_protocol_advertisements
		ADD COLUMN IF NOT EXISTS trusted boolean NOT NULL DEFAULT false,
		ADD COLUMN IF NOT EXISTS drain_trusted boolean NOT NULL DEFAULT false`,
	`CREATE TABLE IF NOT EXISTS dc_rollout_fence.fence_state (
		singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
		instance text NOT NULL,
		revision bigint NOT NULL DEFAULT 0
	)`,
	`INSERT INTO dc_rollout_fence.fence_state (instance)
		VALUES (current_database()) ON CONFLICT (singleton) DO NOTHING`,
	`CREATE TABLE IF NOT EXISTS dc_rollout_fence.writer_generations (
		area text NOT NULL CHECK (area <> ''),
		principal oid NOT NULL,
		role_name name NOT NULL,
		protocol bigint NOT NULL CHECK (protocol > 0),
		PRIMARY KEY (area, principal)
	)`,
	"ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC",
	readFloorsSQL,
	checkWriterSQL,
	enforceWriterSQL,
	advertiseSQL,
	evaluateInventorySQL,
	preserveFloorSQL,
	`CREATE OR REPLACE TRIGGER preserve_floor BEFORE UPDATE OR DELETE
		ON dc_rollout_fence.rollout_protocol_floors
		FOR EACH ROW EXECUTE FUNCTION dc_rollout_fence.preserve_floor()`,
	`CREATE OR REPLACE TRIGGER preserve_floors_before_truncate BEFORE TRUNCATE
		ON dc_rollout_fence.rollout_protocol_floors
		FOR EACH STATEMENT EXECUTE FUNCTION dc_rollout_fence.preserve_floor()`,
}

func fenceGrants(servingRole, operatorRole string) []string {
	serving := pgx.Identifier{servingRole}.Sanitize()
	operator := pgx.Identifier{operatorRole}.Sanitize()
	unprivileged := "PUBLIC, " + serving + ", " + operator
	return []string{
		"REVOKE ALL ON SCHEMA dc_rollout_fence FROM " + unprivileged,
		"REVOKE ALL ON ALL TABLES IN SCHEMA dc_rollout_fence FROM " + unprivileged,
		"REVOKE ALL ON ALL FUNCTIONS IN SCHEMA dc_rollout_fence FROM " + unprivileged,
		"GRANT USAGE ON SCHEMA dc_rollout_fence TO " + serving,
		"GRANT USAGE ON SCHEMA dc_rollout_fence TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_floors(text) TO " + serving,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.check_writer(text) TO " + serving,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_floors(text) TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.advertise(text,text,text,text,text,bigint,boolean) TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.evaluate_inventory(text,jsonb,jsonb,bigint,boolean) TO " + operator,
	}
}

// Check the ACLs themselves as well as membership. That catches column grants,
// PUBLIC and inherited grants, even when the checked login has NOINHERIT.
const verifyFenceGrantsSQL = `
WITH roles AS (
	SELECT o.oid AS owner, s.oid AS serving, a.oid AS operator
	FROM pg_roles AS o, pg_roles AS s, pg_roles AS a
	WHERE o.rolname = $1 AND s.rolname = $2 AND a.rolname = $3
), ns AS (
	SELECT * FROM pg_namespace WHERE nspname = 'dc_rollout_fence'
)
SELECT NOT pg_has_role(roles.serving, roles.owner, 'MEMBER')
	AND NOT pg_has_role(roles.serving, roles.operator, 'MEMBER')
	AND NOT pg_has_role(roles.operator, roles.owner, 'MEMBER')
	AND EXISTS (SELECT FROM dc_rollout_fence.fence_state WHERE singleton AND instance = current_database())
	AND NOT EXISTS (
		SELECT FROM aclexplode(coalesce(ns.nspacl, acldefault('n', ns.nspowner))) AS acl
		WHERE acl.grantee <> roles.owner
			AND (acl.privilege_type <> 'USAGE' OR acl.is_grantable OR acl.grantee = 0)
	)
	AND NOT EXISTS (
		SELECT FROM pg_class AS c
		WHERE c.relnamespace = ns.oid AND c.relkind = 'r'
			AND (c.relowner <> roles.owner
				OR EXISTS (SELECT FROM aclexplode(c.relacl) AS acl WHERE acl.grantee <> roles.owner)
				OR EXISTS (SELECT FROM pg_attribute AS a, LATERAL aclexplode(a.attacl) AS acl
					WHERE a.attrelid = c.oid AND acl.grantee <> roles.owner))
	)
	AND NOT EXISTS (
		SELECT FROM pg_proc AS p
		WHERE p.pronamespace = ns.oid AND (p.proowner <> roles.owner OR EXISTS (
			SELECT FROM aclexplode(coalesce(p.proacl, acldefault('f', p.proowner))) AS acl
			WHERE acl.grantee <> roles.owner AND (acl.is_grantable OR NOT (
				(acl.grantee = roles.serving AND p.proname IN ('read_floors', 'check_writer'))
				OR (acl.grantee = roles.operator AND p.proname IN ('read_floors', 'advertise', 'evaluate_inventory'))
				OR (p.proname = 'check_writer' AND acl.grantee IN (
					SELECT principal FROM dc_rollout_fence.writer_generations
				))
			))
		))
	)
FROM roles, ns`

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// OwnerRoleKey identifies the NOLOGIN role that owns the private schema.
// OperatorLoginKey and RegistrarLoginKey identify the two fence logins.
const (
	OwnerRoleKey      = "fence-own"
	OperatorLoginKey  = "fence-ops"
	RegistrarLoginKey = "fence-reg"
)

// LoginRoleName keeps the per-instance suffix namespace separate from
// PostgreSQL's reserved pg_ prefix, including for the instance named pg.
func LoginRoleName(instance, key string) string {
	if instance == "pg" {
		return "_pg_" + key
	}
	return instance + "_" + key
}

// InstallLedger provisions the private fence schema, its tables and the
// owner-only trigger functions that protect them, and nothing a verify-only
// area would refuse: it creates no SECURITY DEFINER routine. dcctl install and
// upgrade run it, so a pod of an older release that refuses every unapproved
// definer routine starts beside it unchanged. It runs in a provisioner
// transaction under dcctl's instance operation lease.
func InstallLedger(ctx context.Context, tx pgx.Tx, instance string) error {
	return install(ctx, tx, instance, false)
}

// Install provisions the ledger and the owner-held SECURITY DEFINER routines
// the fence works through. dcctl runs it at the first raise, once no pod of a
// verify-only area that predates the routines' approval remains. The
// provisioner administers the instance login, owner role and both fence logins.
func Install(ctx context.Context, tx pgx.Tx, instance string) error {
	return install(ctx, tx, instance, true)
}

func install(ctx context.Context, tx pgx.Tx, instance string, routines bool) error {
	var database string
	if err := tx.QueryRow(ctx, "SELECT current_database()").Scan(&database); err != nil {
		return err
	}
	if instance != database {
		return fmt.Errorf("rollout fence: instance %q does not match database %q", instance, database)
	}
	owner := LoginRoleName(instance, OwnerRoleKey)
	operator := LoginRoleName(instance, OperatorLoginKey)
	registrar := LoginRoleName(instance, RegistrarLoginKey)
	ownerIdent := pgx.Identifier{owner}.Sanitize()

	// The provisioner switches to the NOLOGIN owner for the schema creation.
	if err := execFenceSQL(ctx, tx, []string{
		"SET LOCAL search_path = pg_catalog, pg_temp",
		"GRANT " + ownerIdent + " TO CURRENT_USER WITH SET TRUE, INHERIT FALSE",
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
	if err := execFenceSQL(ctx, tx, fenceLedgerSchema); err != nil {
		return err
	}
	if err := execFenceSQL(ctx, tx, fenceSchemaGrants(instance, operator, registrar)); err != nil {
		return err
	}
	if routines {
		if err := execFenceSQL(ctx, tx, fenceRoutines); err != nil {
			return err
		}
		if err := execFenceSQL(ctx, tx, fenceRoutineGrants(instance, operator, registrar)); err != nil {
			return err
		}
	}
	var grantsOK bool
	if err := tx.QueryRow(ctx, verifyFenceGrantsSQL, owner, instance, operator, registrar).Scan(&grantsOK); err != nil {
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

func execFenceSQL(ctx context.Context, tx pgx.Tx, statements []string) error {
	for _, statement := range statements {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return fmt.Errorf("rollout fence: installing private schema: %w", err)
		}
	}
	return nil
}

// fenceLedgerSchema creates every fence table as the private schema owner,
// with the SECURITY INVOKER trigger functions that keep floors monotonic.
// None of it is a SECURITY DEFINER routine.
var fenceLedgerSchema = []string{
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
		trusted boolean NOT NULL DEFAULT false,
		drain_trusted boolean NOT NULL DEFAULT false,
		PRIMARY KEY (instance, area, pod_uid, incarnation)
	)`,
	`CREATE TABLE IF NOT EXISTS dc_rollout_fence.fence_state (
		area text PRIMARY KEY CHECK (area <> ''),
		revision bigint NOT NULL DEFAULT 0
	)`,
	`CREATE TABLE IF NOT EXISTS dc_rollout_fence.writer_generations (
		area text NOT NULL CHECK (area <> ''),
		principal oid NOT NULL,
		role_name name NOT NULL,
		protocol bigint NOT NULL CHECK (protocol > 0),
		PRIMARY KEY (area, principal)
	)`,
	"ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC",
	seedWriterAreaSQL,
	`CREATE OR REPLACE TRIGGER seed_writer_area AFTER INSERT OR UPDATE OF area
		ON dc_rollout_fence.writer_generations
		FOR EACH ROW EXECUTE FUNCTION dc_rollout_fence.seed_writer_area()`,
	// The schema predates Pod names. Keep existing observations and backfill
	// names when an exact live process is seen again.
	"ALTER TABLE dc_rollout_fence.rollout_protocol_advertisements ADD COLUMN IF NOT EXISTS pod_name text NOT NULL DEFAULT ''",
	preserveFloorSQL,
	`CREATE OR REPLACE TRIGGER preserve_floor BEFORE UPDATE OR DELETE
		ON dc_rollout_fence.rollout_protocol_floors
		FOR EACH ROW EXECUTE FUNCTION dc_rollout_fence.preserve_floor()`,
	`CREATE OR REPLACE TRIGGER revise_floor_after_insert AFTER INSERT
		ON dc_rollout_fence.rollout_protocol_floors
		FOR EACH ROW EXECUTE FUNCTION dc_rollout_fence.preserve_floor()`,
	`CREATE OR REPLACE TRIGGER preserve_floors_before_truncate BEFORE TRUNCATE
		ON dc_rollout_fence.rollout_protocol_floors
		FOR EACH STATEMENT EXECUTE FUNCTION dc_rollout_fence.preserve_floor()`,
	`CREATE TABLE IF NOT EXISTS dc_rollout_fence.raise_operations (
		epoch bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		targets jsonb NOT NULL,
		state text NOT NULL CHECK (state IN ('pending', 'committed', 'aborted'))
	)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS one_pending_raise
		ON dc_rollout_fence.raise_operations (state) WHERE state = 'pending'`,
	`CREATE TABLE IF NOT EXISTS dc_rollout_fence.write_guards (
		area text NOT NULL CHECK (area <> ''),
		name text NOT NULL CHECK (name <> ''),
		protected_table regclass NOT NULL UNIQUE,
		ack_epoch bigint REFERENCES dc_rollout_fence.raise_operations (epoch),
		PRIMARY KEY (area, name)
	)`,
}

// fenceRoutines are the owner-held SECURITY DEFINER routines (and the one
// invoker function that names a definer trigger function). Each definer routine
// is approved by exact signature and owner in core/rdb's verify-only check.
var fenceRoutines = []string{
	readFloorsSQL,
	checkWriterSQL,
	enforceWriterSQL,
	"DROP FUNCTION IF EXISTS dc_rollout_fence.advertise(text,text,text,text,text,bigint,boolean)",
	advertiseSQL,
	"DROP FUNCTION IF EXISTS dc_rollout_fence.read_evidence(text,jsonb)",
	readEvidenceSQL,
	inventoryBlockersSQL,
	legacyInventoryBlockersSQL,
	recordInventorySQL,
	readFloorStateSQL,
	guardInstalledSQL,
	registerGuardSQL,
	acknowledgeGuardSQL,
	guardGapsSQL,
	prepareRaiseSQL,
	commitRaiseSQL,
	abortRaiseSQL,
	legacyEvaluateInventorySQL,
}

// fenceSchemaGrants leaves routine ACLs alone: a later upgrade's ledger
// install must keep the grants an earlier raise gave. The verification after
// it still refuses any routine ACL beyond the contract.
func fenceSchemaGrants(servingRole, operatorRole, registrarRole string) []string {
	serving := pgx.Identifier{servingRole}.Sanitize()
	operator := pgx.Identifier{operatorRole}.Sanitize()
	registrar := pgx.Identifier{registrarRole}.Sanitize()
	unprivileged := "PUBLIC, " + serving + ", " + operator + ", " + registrar
	return []string{
		"REVOKE ALL ON SCHEMA dc_rollout_fence FROM " + unprivileged,
		"REVOKE ALL ON ALL TABLES IN SCHEMA dc_rollout_fence FROM " + unprivileged,
		"GRANT USAGE ON SCHEMA dc_rollout_fence TO " + serving,
		"GRANT USAGE ON SCHEMA dc_rollout_fence TO " + operator,
		"GRANT USAGE ON SCHEMA dc_rollout_fence TO " + registrar,
	}
}

func fenceRoutineGrants(servingRole, operatorRole, registrarRole string) []string {
	serving := pgx.Identifier{servingRole}.Sanitize()
	operator := pgx.Identifier{operatorRole}.Sanitize()
	registrar := pgx.Identifier{registrarRole}.Sanitize()
	unprivileged := "PUBLIC, " + serving + ", " + operator + ", " + registrar
	return []string{
		"REVOKE ALL ON ALL FUNCTIONS IN SCHEMA dc_rollout_fence FROM " + unprivileged,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_floors(text) TO " + serving,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_floor_state(text) TO " + serving,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.check_writer(text) TO " + serving,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_floors(text) TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_floor_state(text) TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.advertise(text,text,text,text,text,text,bigint,boolean) TO " + registrar,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.read_evidence(text,jsonb) TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.inventory_blockers(text,jsonb,jsonb,bigint) TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.inventory_blockers_at(text,jsonb,jsonb,bigint,bigint) TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.evaluate_inventory(text,jsonb,jsonb,bigint) TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.prepare_raise(text,jsonb,jsonb,bigint) TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.commit_raise(text,bigint,jsonb,bigint) TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.abort_raise(bigint) TO " + operator,
		"GRANT EXECUTE ON FUNCTION dc_rollout_fence.guard_gaps(bigint) TO " + operator,
	}
}

// Check the ACLs themselves as well as membership. That catches column grants,
// PUBLIC and inherited grants, even when the checked login has NOINHERIT.
const verifyFenceGrantsSQL = `
WITH roles AS (
	SELECT o.oid AS owner, o.rolcanlogin AS owner_can_login, s.oid AS serving, a.oid AS operator, r.oid AS registrar
	FROM pg_roles AS o, pg_roles AS s, pg_roles AS a, pg_roles AS r
	WHERE o.rolname = $1 AND s.rolname = $2 AND a.rolname = $3 AND r.rolname = $4
), ns AS (
	SELECT * FROM pg_namespace WHERE nspname = 'dc_rollout_fence'
)
SELECT NOT roles.owner_can_login
	AND NOT pg_has_role(roles.serving, roles.owner, 'MEMBER')
	AND NOT pg_has_role(roles.serving, roles.operator, 'MEMBER')
	AND NOT pg_has_role(roles.operator, roles.owner, 'MEMBER')
	AND NOT pg_has_role(roles.serving, roles.registrar, 'MEMBER')
	AND NOT pg_has_role(roles.operator, roles.registrar, 'MEMBER')
	AND NOT pg_has_role(roles.registrar, roles.owner, 'MEMBER')
	AND NOT pg_has_role(roles.registrar, roles.operator, 'MEMBER')
	AND NOT pg_has_role(roles.registrar, roles.serving, 'MEMBER')
	AND NOT pg_has_role(roles.operator, roles.serving, 'MEMBER')
	AND NOT EXISTS (
		SELECT FROM aclexplode(coalesce(ns.nspacl, acldefault('n', ns.nspowner))) AS acl
		WHERE acl.grantee <> roles.owner
			AND (acl.privilege_type <> 'USAGE' OR acl.is_grantable OR acl.grantee = 0)
	)
	AND NOT EXISTS (
		SELECT FROM pg_class AS c
		WHERE c.relnamespace = ns.oid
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
				(acl.grantee = roles.serving AND p.oid IN (
					to_regprocedure('dc_rollout_fence.read_floors(text)'),
					to_regprocedure('dc_rollout_fence.read_floor_state(text)'),
					to_regprocedure('dc_rollout_fence.check_writer(text)')
				))
				OR (acl.grantee = roles.operator AND p.oid IN (
					to_regprocedure('dc_rollout_fence.read_floors(text)'),
					to_regprocedure('dc_rollout_fence.read_floor_state(text)'),
					to_regprocedure('dc_rollout_fence.read_evidence(text,jsonb)'),
					to_regprocedure('dc_rollout_fence.inventory_blockers(text,jsonb,jsonb,bigint)'),
					to_regprocedure('dc_rollout_fence.inventory_blockers_at(text,jsonb,jsonb,bigint,bigint)'),
					to_regprocedure('dc_rollout_fence.evaluate_inventory(text,jsonb,jsonb,bigint)'),
					to_regprocedure('dc_rollout_fence.prepare_raise(text,jsonb,jsonb,bigint)'),
					to_regprocedure('dc_rollout_fence.commit_raise(text,bigint,jsonb,bigint)'),
					to_regprocedure('dc_rollout_fence.abort_raise(bigint)'),
					to_regprocedure('dc_rollout_fence.guard_gaps(bigint)')
				))
				OR (acl.grantee = roles.registrar AND
					p.oid = to_regprocedure('dc_rollout_fence.advertise(text,text,text,text,text,text,bigint,boolean)'))
				OR (p.oid = to_regprocedure('dc_rollout_fence.check_writer(text)')
					AND acl.grantee NOT IN (roles.operator, roles.registrar) AND acl.grantee IN (
					SELECT principal FROM dc_rollout_fence.writer_generations
				))
			))
		))
	)
FROM roles, ns`

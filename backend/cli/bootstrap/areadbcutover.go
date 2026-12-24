// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"k8s.io/client-go/kubernetes"
)

// cutoverWriterLogin is for the stopped v2 pause. The caller holds the
// upgrade claim and login-admission lock, has reserved limit connections,
// and supplies the provisioner session on the verified instance primary.
func cutoverWriterLogin(ctx context.Context, db *gorm.DB, typed kubernetes.Interface, st *State,
	area string, limit int, grants []rdb.Grant, probe func(context.Context, string, string) error,
) error {
	return cutoverWriterDatabase(ctx, db, st.Instance, area, limit, grants,
		lockFence(st, "cutting over the database login of "+area), func(ctx context.Context, key string) error {
			return publishWriterServingSecret(ctx, typed, st, area, key, probe)
		})
}

func cutoverWriterDatabase(ctx context.Context, db *gorm.DB, instance, area string, limit int,
	grants []rdb.Grant, confirm func(context.Context) error, publish func(context.Context, string) error,
) error {
	var prefix string
	switch area {
	case deviceWriterArea:
		prefix = "dm"
	case "command-delivery":
		prefix = "cd"
	default:
		return fmt.Errorf("v2 writer cutover does not support area %q", area)
	}
	for _, grant := range grants {
		switch grant.Table {
		case rdb.MigrationTableName(area), "control_writer_admission", "control_writer_generations":
			if !slices.Equal(grant.Privs, []rdb.Priv{rdb.PrivSelect}) || grant.Sequences || len(grant.Columns) != 0 {
				return fmt.Errorf("serving grant for %s.%s must be read-only", area, grant.Table)
			}
		}
	}
	serveKey := prefix + "-serve"
	if err := validateAreaRoleName(instance, serveKey); err != nil {
		return err
	}
	if limit <= 0 {
		return fmt.Errorf("v2 writer cutover requires a reserved connection limit for %s", area)
	}
	serve, migrate := areaRoleName(instance, serveKey), areaRoleName(instance, prefix+"-migrate")
	old, schema, next, owner := rdb.QuoteIdentifier(instance), rdb.QuoteIdentifier(area),
		rdb.QuoteIdentifier(serve), rdb.QuoteIdentifier(migrate)
	transaction := func(effect func(*gorm.DB) error) error {
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`SET LOCAL search_path = pg_catalog; SET LOCAL lock_timeout = '5s'`).Error; err != nil {
				return err
			}
			if err := effect(tx); err != nil {
				return err
			}
			return confirm(ctx)
		})
	}
	var schemaOwner string
	if err := transaction(func(tx *gorm.DB) error {
		if err := tx.Raw(writerCutoverPreflight, serve, migrate, instance, area, rdbProvisionerUsername).Scan(&schemaOwner).Error; err != nil {
			return err
		}
		if schemaOwner == "" {
			return fmt.Errorf("expected a dcctl-owned database, supported %s schema and staged writer roles", area)
		}
		if _, err := writerOwnershipChanges(tx, instance, area); err != nil {
			return err
		}
		if err := tx.Exec("GRANT " + owner + " TO CURRENT_USER WITH SET TRUE, INHERIT FALSE").Error; err != nil {
			return err
		}
		if err := tx.Exec("SET LOCAL ROLE " + rdb.QuoteIdentifier(schemaOwner)).Error; err != nil {
			return err
		}
		if err := rdb.ApplyRuntimeGrants(ctx, tx, area, serve, grants); err != nil {
			return err
		}
		return writerCutoverSQL(tx,
			"RESET ROLE",
			"REVOKE SET OPTION FOR "+owner+" FROM CURRENT_USER",
			"SET LOCAL ROLE "+old,
			"GRANT CONNECT ON DATABASE "+old+" TO "+next,
			"RESET ROLE",
			fmt.Sprintf("ALTER ROLE %s LOGIN CONNECTION LIMIT %d", next, limit))
	}); err != nil {
		return fmt.Errorf("preparing the serving login of %s: %w", area, err)
	}

	if err := publish(ctx, serveKey); err != nil {
		return err
	}
	if err := transaction(func(tx *gorm.DB) error {
		var currentOwner string
		if err := tx.Raw(writerCutoverPreflight, serve, migrate, instance, area, rdbProvisionerUsername).Scan(&currentOwner).Error; err != nil {
			return err
		}
		if currentOwner != schemaOwner {
			return fmt.Errorf("ownership or grants of %s changed during serving credential publication", area)
		}
		if err := writerCutoverSQL(tx,
			"GRANT "+owner+" TO CURRENT_USER WITH SET TRUE, INHERIT FALSE",
			"GRANT "+owner+" TO "+old+" WITH SET TRUE, INHERIT FALSE",
			"SET LOCAL ROLE "+old,
			"GRANT CREATE ON DATABASE "+old+" TO "+owner,
		); err != nil {
			return err
		}
		if schemaOwner == instance {
			if err := tx.Exec("GRANT CREATE ON SCHEMA " + schema + " TO " + owner).Error; err != nil {
				return err
			}
		}
		objects, err := writerOwnershipChanges(tx, instance, area)
		if err != nil {
			return err
		}
		for _, obj := range objects {
			if err := tx.Exec("ALTER " + obj.Kind + " " + obj.Name + " OWNER TO " + owner).Error; err != nil {
				return err
			}
		}
		if err := writerCutoverSQL(tx,
			"SET LOCAL ROLE "+owner,
			"REVOKE ALL ON SCHEMA "+schema+" FROM "+old+", PUBLIC",
			"REVOKE ALL ON ALL TABLES IN SCHEMA "+schema+" FROM "+old+", PUBLIC",
			"REVOKE ALL ON ALL SEQUENCES IN SCHEMA "+schema+" FROM "+old+", PUBLIC",
			"REVOKE ALL ON ALL ROUTINES IN SCHEMA "+schema+" FROM "+old+", PUBLIC",
			"SET LOCAL ROLE "+old,
			"REVOKE CREATE ON DATABASE "+old+" FROM "+owner,
			"RESET ROLE",
			"REVOKE "+owner+" FROM "+old,
			"REVOKE SET OPTION FOR "+owner+" FROM CURRENT_USER"); err != nil {
			return err
		}
		var hasAccess bool
		if err := tx.Raw(`SELECT has_schema_privilege(?, ?, 'USAGE,CREATE')`, instance, area).Scan(&hasAccess).Error; err != nil {
			return err
		}
		if hasAccess {
			return fmt.Errorf("the previous login still has access to schema %s through an unsupported grant", area)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("retiring the previous writer of %s: %w", area, err)
	}
	return nil
}

type writerOwnedObject struct{ Kind, Name string }

func writerOwnershipChanges(tx *gorm.DB, instance, area string) ([]writerOwnedObject, error) {
	var objects []writerOwnedObject
	if err := tx.Raw(writerCutoverObjects, area, instance).Scan(&objects).Error; err != nil {
		return nil, err
	}
	for _, obj := range objects {
		if obj.Kind == "" {
			return nil, fmt.Errorf("unsupported object or owner in %s: %s", area, obj.Name)
		}
	}
	return objects, nil
}

func writerCutoverSQL(tx *gorm.DB, statements ...string) error {
	for _, stmt := range statements {
		if err := tx.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

const writerCutoverPreflight = `
SELECT pg_get_userbyid(n.nspowner)
FROM pg_namespace n
JOIN pg_database d ON d.datname = current_database()
JOIN pg_roles legacy ON legacy.oid = d.datdba
JOIN pg_roles serving ON serving.rolname = ?
JOIN pg_roles migration ON migration.rolname = ?
WHERE legacy.rolname = ? AND n.nspname = ?
  AND n.nspowner IN (legacy.oid, migration.oid)
  AND current_user = ?
  AND NOT migration.rolcanlogin
  AND NOT (legacy.rolsuper OR legacy.rolcreatedb OR legacy.rolcreaterole
    OR legacy.rolreplication OR legacy.rolbypassrls)
  AND NOT EXISTS (SELECT FROM pg_auth_members WHERE member = legacy.oid)
  AND NOT EXISTS (
    SELECT FROM pg_roles r WHERE r.oid IN (serving.oid, migration.oid)
      AND (r.rolsuper OR r.rolbypassrls OR r.rolreplication OR r.rolcreatedb OR r.rolcreaterole
        OR has_database_privilege(r.oid, d.oid, 'CREATE,TEMP')
        OR EXISTS (SELECT FROM pg_auth_members m WHERE m.member = r.oid)
        OR NOT EXISTS (SELECT FROM pg_auth_members m WHERE m.roleid = r.oid
          AND m.member = current_user::regrole AND m.admin_option AND NOT m.set_option)))
  AND NOT EXISTS (
    SELECT FROM pg_constraint k JOIN pg_class child ON child.oid = k.conrelid
      JOIN pg_class parent ON parent.oid = k.confrelid
     WHERE k.contype = 'f' AND child.relnamespace = n.oid AND parent.relnamespace <> n.oid)
  AND NOT EXISTS (
    SELECT FROM pg_namespace other
     WHERE has_schema_privilege(serving.oid, other.oid, 'CREATE')
        OR (other.oid <> n.oid AND other.nspname !~ '^pg_' AND other.nspname <> 'information_schema'
            AND has_schema_privilege(serving.oid, other.oid, 'USAGE')
            AND (EXISTS (SELECT FROM pg_class c WHERE c.relnamespace = other.oid
              AND c.relkind IN ('r','p','v','m','f')
              AND (has_any_column_privilege(serving.oid, c.oid, 'INSERT,UPDATE,REFERENCES')
                   OR has_table_privilege(serving.oid, c.oid, 'DELETE,TRUNCATE,TRIGGER')
                   -- An extension's own catalog tables are readable by PUBLIC (TimescaleDB's
                   -- are); reading them is not access to a tenant's rows. Anything the
                   -- extension did not create, such as a hypertable chunk, counts for any read.
                   OR (has_any_column_privilege(serving.oid, c.oid, 'SELECT') AND NOT EXISTS (
                     SELECT FROM pg_depend x WHERE x.classid = 'pg_class'::regclass
                       AND x.objid = c.oid AND x.deptype = 'e'))))
              OR EXISTS (SELECT FROM pg_proc p WHERE p.pronamespace = other.oid
                AND p.prosecdef AND has_function_privilege(serving.oid, p.oid, 'EXECUTE')))))
`

// The stock schemas contain tables (which take their indexes, row types and
// owned sequences with them), standalone sequences and functions. Change the
// schema last so its old owner can still operate on its objects.
const writerCutoverObjects = `
WITH target AS (SELECT oid, nspname, nspowner FROM pg_namespace WHERE nspname = ?),
legacy AS (SELECT oid FROM pg_roles WHERE rolname = ?),
objects AS (
  SELECT c.relowner AS owner, CASE c.relkind WHEN 'r' THEN 'TABLE' WHEN 'S' THEN 'SEQUENCE' ELSE '' END AS kind,
         format('%I.%I', n.nspname, c.relname) AS name, CASE c.relkind WHEN 'S' THEN 2 ELSE 1 END AS ord
  FROM pg_class c JOIN target n ON c.relnamespace = n.oid WHERE c.relkind <> 'i'
    AND NOT (c.relkind = 'S' AND EXISTS (SELECT FROM pg_depend
      WHERE classid = 'pg_class'::regclass AND objid = c.oid AND deptype IN ('a','i')))
  UNION ALL
  SELECT p.proowner, CASE WHEN p.prokind = 'f' AND NOT p.prosecdef THEN 'FUNCTION' ELSE '' END,
         format('%I.%I(%s)', n.nspname, p.proname, pg_get_function_identity_arguments(p.oid)), 3
  FROM pg_proc p JOIN target n ON p.pronamespace = n.oid
  UNION ALL
  SELECT t.typowner, '', format('%I.%I', n.nspname, t.typname), 3
  FROM pg_type t JOIN target n ON t.typnamespace = n.oid WHERE t.typrelid = 0
    AND NOT EXISTS (SELECT FROM pg_type base WHERE base.typarray = t.oid)
  UNION ALL
  SELECT nspowner, 'SCHEMA', format('%I', nspname), 4 FROM target
)
SELECT CASE WHEN owner = (SELECT nspowner FROM target) THEN kind ELSE '' END AS kind, name
FROM objects WHERE owner = (SELECT oid FROM legacy) OR owner <> (SELECT nspowner FROM target) OR kind = ''
ORDER BY ord, name
`

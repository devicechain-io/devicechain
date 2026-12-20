// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package controljournal checks isolation before the v2 device guard can run.
//
// Pattern: check the isolation defaults of device attribute writers before upgrading
// Use: CheckWriterIsolation
// Replaces: checking only the migrator or only logins with explicit settings
// Example: backend/services/device-management/schema/migration_control_guard_v20.go requireReadCommittedDefault
// Not for: checking transactions already open in a connection pool
// Tags: PostgreSQL, isolation, role membership, upgrade
package controljournal

import (
	"database/sql"
	"errors"
	"fmt"
)

// SET ROLE changes privileges, not the isolation inherited at login. Rank
// settings for the login itself, including ALTER ROLE ALL and the database.
// A login counts when it can connect and it, or a role it can SET ROLE to, is
// able to write. The privilege functions include what each role inherits, and
// MEMBER would also hold for a grant that allows neither.
// pg_settings.reset_val includes login overrides too. When they mask the
// server, require the override to be removed before certifying another login.
//
// A server-wide value is answered with a database setting, never ALTER SYSTEM:
// CloudNativePG refuses that statement, and an ordinary login cannot read which
// file the value came from. The database setting overrides every source.
const writerIsolationSQL = `
WITH writers AS (
 SELECT r.oid, r.rolname
 FROM pg_catalog.pg_roles r
 WHERE r.rolcanlogin AND has_database_privilege(r.oid, current_database(), 'CONNECT') AND EXISTS (
   SELECT FROM pg_catalog.pg_roles member
   WHERE pg_has_role(r.oid, member.oid, 'SET')
     AND has_schema_privilege(member.oid, 'device-management', 'USAGE')
     AND (has_table_privilege(member.oid, '"device-management".entity_attributes', 'INSERT,UPDATE,DELETE')
       OR has_any_column_privilege(member.oid, '"device-management".entity_attributes', 'INSERT,UPDATE')))
), settings AS (
 SELECT s.setrole, s.setdatabase, lower(split_part(item,'=',2)) AS level,
   CASE WHEN s.setrole = 0 THEN
     CASE WHEN s.setdatabase = 0 THEN 'ALTER ROLE ALL'
          ELSE format('ALTER DATABASE %I', current_database()) END
   ELSE format('ALTER ROLE %I', pg_get_userbyid(s.setrole)) ||
     CASE WHEN s.setdatabase = 0 THEN '' ELSE format(' IN DATABASE %I',current_database()) END
   END || ' RESET default_transaction_isolation;' AS remedy
 FROM pg_catalog.pg_db_role_setting s CROSS JOIN LATERAL unnest(s.setconfig) item
 WHERE s.setdatabase IN (0,(SELECT oid FROM pg_catalog.pg_database WHERE datname=current_database()))
   AND lower(split_part(item,'=',1))='default_transaction_isolation'
), server AS (
 SELECT CASE WHEN source IN ('default','configuration file','environment variable','command line','override')
             THEN setting END AS level,
   format('ALTER DATABASE %I SET default_transaction_isolation TO ''read committed'';',current_database()) AS remedy
 FROM pg_catalog.pg_settings WHERE name='default_transaction_isolation'
), effective AS (
 SELECT w.rolname AS login, coalesce(p.level,server.level) AS level,
   coalesce(p.remedy,server.remedy) AS remedy
 FROM writers w CROSS JOIN server
 LEFT JOIN LATERAL (
   SELECT settings.level, settings.remedy FROM settings
   WHERE setrole IN (0,w.oid)
   ORDER BY setrole DESC, setdatabase DESC LIMIT 1
 ) p ON true
)
SELECT login, level, remedy FROM (
 SELECT login, level, remedy, 1 AS priority FROM effective WHERE level <> 'read committed'
 UNION ALL
 SELECT session_user, current_setting('default_transaction_isolation'), 'RESET default_transaction_isolation;', 2
 WHERE current_setting('default_transaction_isolation') <> 'read committed'
 UNION ALL
 SELECT login, 'unknown', coalesce((SELECT remedy FROM effective WHERE login=session_user),
   'RESET default_transaction_isolation;'), 3 FROM effective WHERE level IS NULL
) refused ORDER BY priority, login <> session_user, login LIMIT 1`

// CheckWriterIsolation runs the same read-only preflight on dcctl's fresh
// instance connection and inside the migration's existing transaction.
func CheckWriterIsolation(queryRow func(string) *sql.Row) error {
	var login, level, remedy string
	err := queryRow(writerIsolationSQL).Scan(&login, &level, &remedy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking device attribute writer isolation: %w", err)
	}
	if level == "unknown" {
		return fmt.Errorf("cannot verify default_transaction_isolation for login %q: the migrator session masks the server default. Remove the override with %s Reconnect and retry", login, remedy)
	}
	return fmt.Errorf("PostgreSQL setting default_transaction_isolation is %q for login %q, and device attribute writes need \"read committed\". Run %s Reconnect and retry dcctl upgrade", level, login, remedy)
}

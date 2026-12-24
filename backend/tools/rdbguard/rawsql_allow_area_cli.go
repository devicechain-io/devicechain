// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

var rawAllowCli = rawAreaAllowList{
	sql: []siteEntry{
		{
			Path: "backend/cli/bootstrap/provider_database.go", Func: "providerConnection.migrate", Count: 1,
			Why: "COMMENT ON DATABASE consumes the DBA's pending marker for an empty provider database. " +
				"The database name uses QuoteIdentifier and the public marker is literal-escaped. No tenant row is read or written.",
		},
		{
			Path: "backend/cli/bootstrap/disablearea_role.go", Func: "takeBackDropGrants", Count: 1,
			Why: "dcctl disable-area's take-back: REVOKE <area login> FROM <instance login>, two identifiers " +
				"quoted by pgx.Identifier.Sanitize and built only from the validated <instance>_<area> name. A " +
				"role-membership statement: it touches no table and no tenant row",
		},
		{
			Path: "backend/cli/bootstrap/disablearea_role.go", Func: "revokeAreaLoginPrivileges", Count: 1,
			Why: "dcctl disable-area's explicit revokes: REVOKE ALL PRIVILEGES ON <kind> <identity> FROM <area login>, " +
				"one per ACL row read from pg_shdepend via pg_identify_object, an unmapped kind refused by name. A " +
				"privilege statement on a catalog object: it reads and writes no tenant row",
		},
		{
			Path: "backend/cli/bootstrap/areadbcutover.go", Func: "cutoverWriterDatabase", Count: 4,
			Why: "dcctl's writer-database cutover: GRANT <owner role> TO CURRENT_USER, SET LOCAL ROLE <schema owner>, " +
				"GRANT CREATE ON SCHEMA and ALTER <kind> <name> OWNER TO <owner role>. Every identifier is built from the " +
				"validated <instance>_<area> role names, rdb.QuoteIdentifier, or a name the catalog query formats with %I. " +
				"Role, schema and ownership statements on catalog objects: they read and write no tenant row",
		},
		{
			Path: "backend/cli/bootstrap/areadbcutover.go", Func: "writerCutoverSQL", Count: 1,
			Why: "runs the fixed list of GRANT, REVOKE, SET LOCAL ROLE and RESET ROLE statements cutoverWriterDatabase " +
				"builds from the same validated role and schema identifiers, one at a time. Privilege statements on " +
				"catalog objects: they read and write no tenant row",
		},
	},
}

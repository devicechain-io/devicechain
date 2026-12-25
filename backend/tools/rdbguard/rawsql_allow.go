// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

import (
	"fmt"
	"strings"
)

// rawSQLAllowList is the complete set of functions permitted to run raw SQL that names a
// tenant-scoped table or whose SQL is not statically readable. Every entry is one
// statement somebody read and judged; see siteEntry for the anchor and the counting rule.
// Add entries in the corresponding rawsql_allow_area_*.go fragment.
//
// 🔴 AN ENTRY STEPS AROUND THE TENANT PREDICATE. Raw and Exec statements are invisible to
// the tenant-scope callback, so the reason beside each entry is the ONLY thing standing
// between the statement and every tenant's rows. Categories, as they stand:
//
//   - erasure: tenantpurge sweeps and fences span tenants on purpose and bind their own
//     tenant predicate, under a system context.
//   - ddl-catalog: DDL, grants, catalog and Timescale policy statements. They touch no
//     tenant row at all; the SQL is "dynamic" only because the identifier is formatted in.
//   - control-plane: user-management statements over instance-scoped rows (including a join
//     table that is tenant-bearing only through its parent).
//   - not-sql: an Exec that is not a database call (the GraphQL executor).
//   - tenant-write: the column-array insert, the one raw statement that WRITES tenant
//     rows. Its text is built from the model's schema, and its tenant is bound from the
//     context after the checks a gorm Create runs; see core/rdb/insert_columns.go.
//   - metering: the usage rollup, which aggregates every tenant's events into per-tenant rows
//     under a system context, grouping and keying by tenant_id at every step.
//   - candidates: the automation reconciler's one cross-tenant READ, which returns hints only.
//   - qualification: read-only, tenant-bound projections of the disposable handoff rig's owner databases.
//
// rawJoinAllowList is the complete set of functions permitted to join a tenant-scoped
// table without a tenant-column equality in the ON clause.
//
// 🔴 EVERY ENTRY BELOW IS SAFE BY PROVENANCE OF THE FOREIGN KEY, NOT BY THE QUERY: the
// joined row is reached through a key that a tenant-scoped write set. That holds as long
// as every writer of the key stays tenant-scoped — the property the guard cannot see, and
// the reason the preferred resolution is to add the equality to the ON clause and delete
// the entry.
var rawSQLAllowList, rawJoinAllowList = joinRawAreaAllowLists()

type rawAreaAllowList struct {
	sql, joins []siteEntry
}

var rawAllowAreas = []struct {
	prefix string
	list   rawAreaAllowList
}{
	{"backend/services/ai-inference/", rawAllowAiInference},
	{"backend/services/automation/", rawAllowAutomation},
	{"backend/cli/", rawAllowCli},
	{"backend/services/command-delivery/", rawAllowCommandDelivery},
	{"backend/core/", rawAllowCore},
	{"backend/services/device-management/", rawAllowDeviceManagement},
	{"backend/services/device-state/", rawAllowDeviceState},
	{"backend/services/event-management/", rawAllowEventManagement},
	{"backend/services/event-processing/", rawAllowEventProcessing},
	{"backend/services/update-management/", rawAllowUpdateManagement},
	{"backend/services/user-management/", rawAllowUserManagement},
}

func joinRawAreaAllowLists() (sql, joins []siteEntry) {
	prefixes := make(map[string]bool)
	sqlKeys := make(map[string]bool)
	joinKeys := make(map[string]bool)
	for _, area := range rawAllowAreas {
		if prefixes[area.prefix] || len(area.list.sql)+len(area.list.joins) == 0 {
			panic(fmt.Sprintf("duplicate or empty raw allow-list for %q", area.prefix))
		}
		prefixes[area.prefix] = true
		for _, entry := range area.list.sql {
			checkRawAreaEntry(area.prefix, entry, sqlKeys)
		}
		for _, entry := range area.list.joins {
			checkRawAreaEntry(area.prefix, entry, joinKeys)
		}
		sql = append(sql, area.list.sql...)
		joins = append(joins, area.list.joins...)
	}
	return sql, joins
}

func checkRawAreaEntry(prefix string, entry siteEntry, seen map[string]bool) {
	if !strings.HasPrefix(entry.Path, prefix) || seen[entry.key()] {
		panic(fmt.Sprintf("misplaced or duplicate raw allow-list entry %q in %q", entry.key(), prefix))
	}
	seen[entry.key()] = true
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"

	"github.com/devicechain-io/dc-microservice/rdb/migrationreg"

	aiinference "github.com/devicechain-io/dc-ai-inference/schema"
	automation "github.com/devicechain-io/dc-automation/schema"
	commanddelivery "github.com/devicechain-io/dc-command-delivery/model"
	dashboardmanagement "github.com/devicechain-io/dc-dashboard-management/model"
	devicemanagement "github.com/devicechain-io/dc-device-management/schema"
	devicestate "github.com/devicechain-io/dc-device-state/model"
	eventmanagement "github.com/devicechain-io/dc-event-management/model"
	eventprocessing "github.com/devicechain-io/dc-event-processing/model"
	fleet "github.com/devicechain-io/dc-fleet/schema"
	notificationmanagement "github.com/devicechain-io/dc-notification-management/schema"
	outboundconnectors "github.com/devicechain-io/dc-outbound-connectors/schema"
	updatemanagement "github.com/devicechain-io/dc-update-management/schema"
	usermanagement "github.com/devicechain-io/dc-user-management/schema"
)

// area is one migratable functional area: its Postgres schema name (which is the
// functional-area name verbatim, dashes and all) and its ordered gormigrate chain.
type area struct {
	name       string
	migrations []*gormigrate.Migration

	// chain is the area's migration chain, of which migrations is the assembly: its frozen
	// legacy prefix is what hack/check-migration-chains.py compares against when the commit it
	// is checking predates registration.
	chain *migrationreg.Chain

	// extraSchemas names any OTHER Postgres schema this area's chain creates, so the
	// golden covers it too.
	//
	// 🔴 IT EXISTS BECAUSE THE DUMP IS SCOPED TO `--schema <area name>`, WHICH MAKES A
	// SCHEMA CREATED UNDER ANOTHER NAME INVISIBLE TO THE ONLY GATE THAT EXERCISES
	// MIGRATIONS AT ALL. That is not hypothetical: event-management's chain builds an
	// `analytics` schema whose view bodies ARE the tenant boundary for every direct
	// Postgres/BI connection. Without this field a later migration could rewrite one of
	// those bodies — dropping the tenant predicate, say — and `verify` would report
	// every area green, because it would never have looked.
	extraSchemas []string

	// dbSuffix is appended to the database name this area is migrated into. Empty for every tenant
	// area, which share one database the way an instance's areas do. A non-tenant instance type
	// (fleet) is migrated into a database of its own, because the tenant-purge classification
	// reads EVERY table in EVERY non-system schema of the database it is given and a fleet table,
	// which has no tenant column by design, would be reported as an unclassified tenant table.
	dbSuffix string
}

// database is the database this area is migrated into, given the run's base database.
func (a area) database(base string) string { return base + a.dbSuffix }

// schemas is every Postgres schema this area's golden covers, area schema first.
func (a area) schemas() []string {
	return append([]string{a.name}, a.extraSchemas...)
}

// areas is every service that owns a migration chain, in a stable order. This is the
// ONE place that imports each service's migration package; the harness runs each
// chain through the real core/rdb path and snapshots its schema. When a service's
// chain is squashed to a single baseline (the GA migration-flatten), nothing here
// changes — the same entry now points at the baseline, and `verify` proves it
// reproduces the golden the incremental chain produced.
var areas = []area{
	{name: "ai-inference", migrations: aiinference.Migrations, chain: aiinference.MigrationChain},
	{name: "automation", migrations: automation.Migrations, chain: automation.MigrationChain},
	{name: "command-delivery", migrations: commanddelivery.Migrations, chain: commanddelivery.MigrationChain},
	{name: "dashboard-management", migrations: dashboardmanagement.Migrations, chain: dashboardmanagement.MigrationChain},
	{name: "device-management", migrations: devicemanagement.Migrations, chain: devicemanagement.MigrationChain},
	{name: "device-state", migrations: devicestate.Migrations, chain: devicestate.MigrationChain},
	// `analytics` is the read-only SQL/BI surface event-management's chain builds
	// (backend/services/event-management/model/analytics.go). It is a schema of its own
	// precisely so a reader granted USAGE on it still has no route to the area schema —
	// which means the golden has to follow it there, or the tenant boundary for every
	// direct Postgres connection would be the one thing this gate never dumps.
	{name: "event-management", migrations: eventmanagement.Migrations, chain: eventmanagement.MigrationChain, extraSchemas: []string{"analytics"}},
	{name: "event-processing", migrations: eventprocessing.Migrations, chain: eventprocessing.MigrationChain},
	{name: "notification-management", migrations: notificationmanagement.Migrations, chain: notificationmanagement.MigrationChain},
	{name: "outbound-connectors", migrations: outboundconnectors.Migrations, chain: outboundconnectors.MigrationChain},
	{name: "update-management", migrations: updatemanagement.Migrations, chain: updatemanagement.MigrationChain},
	{name: "user-management", migrations: usermanagement.Migrations, chain: usermanagement.MigrationChain},
}

// fleetAreas are the migration chains of NON-TENANT instance types. They are deliberately a
// separate list from areas: `verify`, `snapshot` and `replay` visit both, and so does the
// previous-release column check (from v1.10.0, the first release to ship fleet), but everything
// that is about tenant data (the state-writer check, the tenant-purge coverage and drill)
// iterates areas only. A fleet table is not tenant-scoped, and adding it to
// areas would make each of those fail until someone decided where it belongs, which is the point
// of keeping it out. runtime asserts no fleet schema holds a tenant_id column.
var fleetAreas = []area{
	{name: "fleet", migrations: fleet.Migrations, chain: fleet.MigrationChain, dbSuffix: "_fleet"},
}

// allAreas is every area the schema gates (verify, snapshot, replay) visit: the tenant areas,
// then the non-tenant ones.
func allAreas() []area {
	return append(append([]area(nil), areas...), fleetAreas...)
}

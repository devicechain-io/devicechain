// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"

	"github.com/devicechain-io/dc-microservice/rdb/migrationreg"
)

// MigrationChain is this area's migration chain. Its legacy prefix, listed below, is the chain
// exactly as it stood when migrations began to register themselves, and it is FROZEN: never
// reorder, remove or append to it (testdata/frozen-migration-ids.txt pins it byte-for-byte, and
// an existing database's pending work depends on that order). A NEW migration lives in its own
// file and registers itself there, with an ID that sorts after every ID below:
//
//	var _ = MigrationChain.Register(NewFooSchema())
//
// The registered migrations run after the prefix, in ID order (core/rdb/migrationreg).
//
// This area was collapsed to a single baseline pre-GA (see NewBaselineSchema): the
// seven-migration chain that preceded it existed only to walk developer databases forward, and
// until v1.0.0 there is no released version to upgrade from — an existing instance is recreated,
// not migrated. The IDs of those removed migrations stay recorded in any database that ran them,
// which gormigrate tolerates because the RdbManager runs with ValidateUnknownMigrations off
// (backend/core/rdb). Don't enable that validation without first reconciling those orphaned rows.
//
// CHANGING THE SCHEMA: register a migration (above). Never edit the baseline — it builds from its own
// frozen snapshot types precisely so it does not track the live models (see baseline_snapshot.go
// and .agent-os/product/data-modeling.md). Anything appended must be individually re-runnable:
// some of this area's DDL is non-transactional (Timescale refuses create_hypertable and the
// policy calls inside a transaction block), so a half-applied migration is never rolled back
// and replays from the top on the next boot. Index and key changes on a hypertable DO run in a
// transaction, and the three migrations that make them (NewIndexTrimSchema,
// NewTimeLeadingKeysSchema, NewTenantDeviceIndexSchema) depend on that; their doc comments say how.
//
// 🔴 THE BASELINE WAS RE-CUT ONCE AFTER THE SQUASH, and this is the record of it: the base event
// gained event_id and its primary key moved from the natural key to (tenant_id, event_id,
// occurred_time). It was folded into the baseline rather than appended, deliberately and as a
// pre-GA decision, because an APPENDED version could not be made safe: compression is enabled on
// these hypertables by the data-lifecycle reconciler, and Timescale forbids altering a primary key
// on a hypertable with compressed chunks — so the migration would have had to decompress every
// chunk, alter, and recompress. The content digest also cannot be recomputed in SQL (the canonical
// payload is not reconstructible there), so existing rows had no correct backfill.
//
// The cost, accepted knowingly: an instance created before this change is RECREATED
// (dcctl destroy + bootstrap), not upgraded. That includes v0.9.x. Do not read this as licence to
// re-cut the baseline again — it was justified by a defect that made stored data wrong, on a
// schema no released instance can carry forward, and the next schema change appends.
//
// 🔴 IT HAS SINCE BEEN RE-CUT A SECOND TIME, ON A DIFFERENT AND NARROWER BASIS, and this record
// says so rather than leaving the count wrong. That one (PR #874) made the baseline survive its
// own replay — the collation skip, the derived index names, and create-if-absent for the
// aggregate — and changed RE-RUNNABILITY ONLY: verify and replay proved the schema
// byte-identical on both Postgres majors, so no golden moved and no instance was recreated. The
// paragraph above is about a re-cut that CHANGES what a fresh install builds, and that one still
// costs a recreate and still needs a defect of that size to justify it. See CLAUDE.md.
//
// Measured since, on TimescaleDB 2.28.3: altering the primary key of a hypertable with
// compressed chunks is NOT refused. NewTimeLeadingKeysSchema rebuilds events_pkey that way,
// and its integration test runs it over compressed chunks. The digest that could not be
// recomputed in SQL was the binding reason for the first re-cut; the record above is left as
// it was written.
var MigrationChain = migrationreg.NewChain("event-management",
	NewBaselineSchema(),
	// The first migration appended after the baseline, and therefore the worked
	// example for the next one — read its doc comment before adding another.
	NewLocationFixFieldsSchema(),
	// The read-only SQL/BI surface. It must run AFTER the location-fix columns:
	// its views name those three columns in their frozen projections, so on a
	// fresh install the table has to carry them by the time the views are built.
	NewAnalyticsSurfaceSchema(),
	// Drops the twelve event-store indexes no query needs (see its doc comment).
	// DROP-only on purpose: an index BUILD over live chunks would hold a SHARE lock
	// against ingest for the whole build and could outlast the startup probe.
	NewIndexTrimSchema(),
	// Rebuilds the five identity keys to lead with time, and drops the four tenant-time
	// indexes that makes redundant (see its doc comment). It BUILDS, unlike the trim, so
	// it gates on how much uncompressed history a build must cover and refuses, changing
	// nothing, past what fits the startup window.
	NewTimeLeadingKeysSchema(),
	// Leads the per-device event index with the tenant and drops the tenant-less one it
	// replaces (see its doc comment). It BUILDS, gated like the key rebuild, but every
	// refusal hands the operator the build to run by hand: the schema is correct without it.
	NewTenantDeviceIndexSchema(),
	// Scopes the alternate-id idempotency key to the device (see its doc comment). Builds a
	// unique index under the key rebuild's gates and drops the tenant-wide one it replaces.
	NewDeviceAltIdKeySchema(),
	// The calculated-metric backfill job table (see its doc comment). A plain table, no
	// hypertable work, so it takes no part in the key rebuilds' gates.
	NewCalculatedBackfillSchema(),
	// The failed-events index (see its doc comment): a hypertable, so it IS governed by
	// the data-lifecycle reconciler (LifecycleHypertables) and, unlike the others, on a
	// window of its own.
	NewFailedEventRecordsSchema(),
	// The per-tenant daily usage record (see its doc comment): a small plain table that
	// outlives event retention, written by the usage rollup and read on the admin plane.
	NewTenantUsageDailySchema(),
	// The usage rollup moves to ingest time: a BRIN index on events.processed_time and the
	// rollup's persisted watermark (see its doc comment).
	NewTenantUsageIngestSchema(),
	NewEntityDeletionWatermarksSchema(),
	// When a live device last held each token, so a read by a deleted token is bounded only
	// once the token has been created again (device_incarnation.go).
	NewDeviceTokenHoldersSchema(),
	NewHolderCheckBackoffSchema(),
	// The one-hour continuous aggregate over measurement_rollups (see its doc comment): DDL only,
	// read only by bucketed reads whose interval is a whole number of hours. It sits BEFORE the
	// text-value migration because that one was appended after it; the two touch unrelated objects, and
	// IDs only have to be unique.
	NewRollup1hSchema(),
	// Where a STRING reading keeps its value (see its doc comment): nullable, no default.
	NewMeasurementTextValueSchema(),
	// Generation metadata lets rolling pods preserve a newer analytics surface.
	NewAnalyticsGenerationSchema(),
)

// Migrations is the chain gormigrate runs: MigrationChain's frozen prefix, then every registered
// migration in ID order. It is assembled in init, which Go runs after every package-level
// variable — every registration included — is initialized; an assembly fault panics there, so a
// process with a bad chain never starts.
var Migrations []*gormigrate.Migration

func init() { Migrations = MigrationChain.MustAssemble() }

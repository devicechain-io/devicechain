// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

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
// This area was collapsed to a single baseline pre-GA (see NewBaselineSchema): the three-
// migration chain that preceded it existed only to walk developer databases forward, and until
// v1.0.0 there is no released version to upgrade from — an existing instance is recreated, not
// migrated ONTO THE BASELINE — which is not the same claim as "an existing instance is never
// migrated", and reading it as the second one is how device-management's geometry archive shipped
// without the backfill an upgraded instance needed (#838). Everything APPENDED below the baseline
// runs on live databases: v0.11.0 and v0.12.0 were each reached with `helm upgrade`. The IDs of
// those removed migrations stay recorded in any database that ran them, which gormigrate
// tolerates because the RdbManager runs with ValidateUnknownMigrations off (backend/core/rdb).
// Don't enable that validation without first reconciling those orphaned rows.
//
// CHANGING THE SCHEMA: register a migration (above). Do NOT rely on the baseline's AutoMigrate
// to converge a model change, and never edit the baseline — it builds from its own frozen
// snapshot type precisely so it does not track the live model (see baseline_snapshot.go
// and .agent-os/product/data-modeling.md). A new migration declares its own snapshot of
// just what it touches, and must be individually re-runnable, since migrations run with
// UseTransaction:false and replay from the top after a failure.
var MigrationChain = migrationreg.NewChain("command-delivery",
	NewBaselineSchema(),
	NewTenantStatusIndexSchema(),
	NewDispatchableStatusIndexSchema(),
	NewCommandBatchSchema(),
	NewCommandBatchCancelSchema(),
	NewCommandDispatchNonceSchema(),
	NewDrainableIndexSchema(),
	NewStrandedSentIndexSchema(),
	NewQueuedDeviceIndexSchema(),
	NewCommandDispatchFailuresSchema(),
	NewDeviceGatesSchema(),
	NewCommandOutcomeSchema(),
	NewDispatchAfterSchema(),
	NewCommandScopeAnchorsSchema(),
	NewDeviceTimeIndexSchema(),
	NewCommandDeliveryEvidenceSchema(),
	NewCampaignsSchema(),
	NewDeviceGateDeletedSchema(),
	NewDeviceIncarnationSchema(),
	NewCommandCauseSchema(),
	NewAgentCommandProposalsSchema(),
	NewAgentProposalDecidedIndexSchema(),
	NewCommandOriginClassSchema(),
	NewCommandControlEvidenceSchema(),
)

// Migrations is the chain gormigrate runs: MigrationChain's frozen prefix, then every registered
// migration in ID order. It is assembled in init, which Go runs after every package-level
// variable — every registration included — is initialized; an assembly fault panics there, so a
// process with a bad chain never starts.
var Migrations []*gormigrate.Migration

func init() {
	Migrations = MigrationChain.MustAssemble()
	// Coverage temporarily replaces the body that v1.16 probes compare
	// verbatim. Run the restoring DDL in the same transaction, before
	// gormigrate can record coverage. Keep both IDs and the standalone
	// writer replay for databases that already recorded coverage.
	coverageID := NewDispatchCoverageSchema().ID
	writer := NewDispatchWriterSchema()
	for i, migration := range Migrations {
		if migration.ID == coverageID {
			coverage := *migration
			coverage.Migrate = func(db *gorm.DB) error {
				return db.Transaction(func(tx *gorm.DB) error {
					if err := migration.Migrate(tx); err != nil {
						return err
					}
					return writer.Migrate(tx)
				})
			}
			Migrations[i] = &coverage
			break
		}
	}
}

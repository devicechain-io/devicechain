// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/secrets"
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
// The chain is the ordered outbound-connectors schema history (ADR-060). The shared
// secrets table (ADR-059) holds each outbound credential's envelope-encrypted value —
// resolved server-internal at dispatch and never returned across the API; its migration
// is owned by core/secrets so every consuming service seals with the same instance KEK.
// Slice C4 adds the versioned Connector entity's own tables (draft + published versions).
// The area's own tables were collapsed to a single baseline pre-GA (see NewBaselineSchema);
// the IDs of the two migrations it replaces stay recorded in any database that ran them,
// which gormigrate tolerates because the RdbManager runs with ValidateUnknownMigrations off.
//
// The secret-store entry stays SEPARATE on purpose: that table is core's schema, shared by
// every service that seals with the instance KEK, so it is not this area's to fold in.
//
// CHANGING THE SCHEMA: register a migration (above). Never edit the baseline — it builds from its
// own frozen snapshot types precisely so it does not track the live models.
var MigrationChain = migrationreg.NewChain("outbound-connectors",
	secrets.NewSecretStoreSchema(),
	NewBaselineSchema(),
	NewLpwanPendingAcksSchema(),
	NewLpwanPendingAcksDeviceRefSchema(),
)

// Migrations is the chain gormigrate runs: MigrationChain's frozen prefix, then every registered
// migration in ID order. It is assembled in init, which Go runs after every package-level
// variable — every registration included — is initialized; an assembly fault panics there, so a
// process with a bad chain never starts.
var Migrations []*gormigrate.Migration

func init() { Migrations = MigrationChain.MustAssemble() }

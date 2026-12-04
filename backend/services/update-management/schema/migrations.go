// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package schema owns the update-management migration chain.
package schema

import (
	"github.com/devicechain-io/dc-microservice/secrets"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"

	"github.com/devicechain-io/dc-microservice/rdb/migrationreg"
)

// SecretsID is the secret-store migration's frozen ID. The store holds each tenant's download
// capability key, sealed under the instance root key.
const SecretsID = "20261011000200"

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
// CHANGING THE SCHEMA: register a migration (above) that declares its own snapshot structs of
// just what it touches. Never edit the baseline, and never point a migration at a live
// model — a migration is a snapshot of a point in time, and one that tracks the live
// models is silently rewritten for fresh installs while every existing database keeps
// what it already applied. Anything appended must be individually re-runnable, since
// migrations run with UseTransaction:false (core/rdb) and replay from the top after a
// failure.
var MigrationChain = migrationreg.NewChain("update-management",
	NewBaselineSchema(),
	NewArtifactsSchema(),
	NewUploadLeaseSchema(),
	NewAssignmentsSchema(),
	secrets.NewSecretStoreSchemaAt(SecretsID),
	NewSignersSchema(),
	NewAssignmentSignatureSchema(),
	NewAssignmentScopeAnchorsSchema(),
	NewRolloutsSchema(),
	NewAssignmentIncarnationSchema(),
	NewRolloutTargetIncarnationSchema(),
	NewRolloutSafetySchema(),
	NewInstalledComponentsSchema(),
	NewAttemptUpdatedObservedAtSchema(),
)

// Migrations is the chain gormigrate runs: MigrationChain's frozen prefix, then every registered
// migration in ID order. It is assembled in init, which Go runs after every package-level
// variable — every registration included — is initialized; an assembly fault panics there, so a
// process with a bad chain never starts.
var Migrations []*gormigrate.Migration

func init() { Migrations = MigrationChain.MustAssemble() }

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package schema owns the fleet manager's migration chain. Fleet is a different instance type
// from the tenant areas. Its Provider Preview inventory and grants are scoped to provider projects.
package schema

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
// CHANGING THE SCHEMA: register a migration (above) that declares its own snapshot structs of just
// what it touches. Never edit an existing migration, and never point a migration at a live
// model: a migration is a snapshot of a point in time, and one that tracks the live models is
// silently rewritten for fresh installs while every existing database keeps what it already
// applied. Anything appended must be individually re-runnable, since migrations run with
// UseTransaction:false (core/rdb) and replay from the top after a failure. A CHECK constraint
// carries a version in its name; widening one is a new migration that adds the next version NOT
// VALID, validates it, then drops the old one, each step behind its own catalog probe.
var MigrationChain = migrationreg.NewChain("fleet",
	NewWriterExclusionSchema(),
)

// Migrations is the chain gormigrate runs: MigrationChain's frozen prefix, then every registered
// migration in ID order. It is assembled in init, which Go runs after every package-level
// variable — every registration included — is initialized; an assembly fault panics there, so a
// process with a bad chain never starts.
var Migrations []*gormigrate.Migration

func init() { Migrations = MigrationChain.MustAssemble() }

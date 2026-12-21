// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The catalog checks behind dcctl's provider upgrade ledger, on a real Fleet
// database migrated by its owner and read as the runtime login, the way the
// upgrade reads it. dcctl treats a database as exactly a release when the
// exact chain check passes and the runtime grants match that release's
// stamped manifest with no extras. The upgrade's ledger decision (target,
// qualified source, or refusal) is built on these answers.
func TestFleetPGUpgradeLedgerCatalogChecks(t *testing.T) {
	f := newInstallFixture(t)
	f.prepare(t)
	ctx := t.Context()

	u, err := url.Parse(f.fleet.DSN)
	require.NoError(t, err)
	u.User = url.UserPassword(rdb.AreaRoleName(f.Fleet.Database, "fleet"), f.Fleet.RuntimePassword)
	runtime, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqlDB, err := runtime.DB()
	require.NoError(t, err)
	t.Cleanup(func() { sqlDB.Close() })
	var login string
	require.NoError(t, runtime.Raw("SELECT current_user").Row().Scan(&login))
	require.Equal(t, rdb.AreaRoleName(f.Fleet.Database, "fleet"), login)

	target := schema.Migrations
	require.Greater(t, len(target), 1)
	exact := func(chain []*gormigrate.Migration) error {
		return rdb.VerifyMigrationChain(ctx, runtime, "fleet", chain, true)
	}
	grantsMatch := func(manifest []rdb.Grant) bool {
		report, err := rdb.VerifyRuntimePrivileges(ctx, runtime, "fleet", manifest)
		return err == nil && report.StampMatched && len(report.Extras) == 0
	}

	// Exactly the target release.
	require.NoError(t, exact(target))
	require.True(t, grantsMatch(RuntimeGrants()))
	require.True(t, ExactRelease(ctx, runtime, "fleet", target, RuntimeGrants()))

	// A shorter chain is not this database: a target-only ID is recorded. The
	// serving pods' rolling check tolerates later additive IDs; the ledger
	// decision must not.
	older := target[:len(target)-1]
	require.ErrorIs(t, exact(older), rdb.ErrChainNotApplied)
	require.NoError(t, rdb.VerifyMigrationChain(ctx, runtime, "fleet", older, false))
	require.False(t, ExactRelease(ctx, runtime, "fleet", older, RuntimeGrants()), "the source must not match a database at the target")

	// A chain naming an ID the database never applied is refused both ways.
	future := append(slices.Clone(target), &gormigrate.Migration{ID: "zz-not-applied"})
	require.ErrorIs(t, exact(future), rdb.ErrChainNotApplied)
	require.ErrorIs(t, rdb.VerifyMigrationChain(ctx, runtime, "fleet", future, false), rdb.ErrChainNotApplied)

	// A different grant manifest does not match the stamped one.
	fewer := slices.Clone(RuntimeGrants())
	require.Greater(t, len(fewer), 1)
	require.False(t, grantsMatch(fewer[:len(fewer)-1]))
	require.False(t, ExactRelease(ctx, runtime, "fleet", target, fewer[:len(fewer)-1]))
	// The same privileges stamped by another manifest's job are not this
	// release. Only the stamp tells them apart.
	var stamp string
	require.NoError(t, f.fleet.Gorm.Raw("SELECT obj_description('fleet'::regnamespace, 'pg_namespace')").Row().Scan(&stamp))
	digest := rdb.ManifestDigest(RuntimeGrants())
	require.Contains(t, stamp, digest)
	restamp := func(comment string) {
		require.NotContains(t, comment, "'")
		require.NoError(t, f.fleet.Gorm.Exec("COMMENT ON SCHEMA fleet IS '"+comment+"'").Error)
	}
	restamp(strings.Replace(stamp, digest, rdb.ManifestDigest(fewer[:len(fewer)-1]), 1))
	report, err := rdb.VerifyRuntimePrivileges(ctx, runtime, "fleet", RuntimeGrants())
	require.NoError(t, err)
	require.Empty(t, report.Extras)
	require.False(t, report.StampMatched)
	require.False(t, ExactRelease(ctx, runtime, "fleet", target, RuntimeGrants()))
	restamp(stamp)
	require.True(t, ExactRelease(ctx, runtime, "fleet", target, RuntimeGrants()))

	// A ledger recording an ID this release does not know is a later or a
	// foreign release. The additive check passes it; the exact one must not.
	table := rdb.QuoteIdentifier("fleet") + "." + rdb.QuoteIdentifier(rdb.MigrationTableName("fleet"))
	require.NoError(t, f.fleet.Gorm.Exec("INSERT INTO "+table+" (id) VALUES ('zz-unknown')").Error)
	require.NoError(t, rdb.VerifyMigrationChain(ctx, runtime, "fleet", target, false))
	require.False(t, ExactRelease(ctx, runtime, "fleet", target, RuntimeGrants()))
	require.NoError(t, f.fleet.Gorm.Exec("DELETE FROM "+table+" WHERE id = 'zz-unknown'").Error)
	require.True(t, ExactRelease(ctx, runtime, "fleet", target, RuntimeGrants()))

	// A hole in the recorded ledger is never exactly a release.
	middle := target[len(target)/2].ID
	require.NoError(t, f.fleet.Gorm.Exec("DELETE FROM "+table+" WHERE id = ?", middle).Error)
	require.ErrorIs(t, exact(target), rdb.ErrChainNotApplied)
	require.ErrorIs(t, exact(older), rdb.ErrChainNotApplied, "a ledger with a hole must not pass for the source either")
	require.False(t, ExactRelease(ctx, runtime, "fleet", target, RuntimeGrants()))
}

// An upgrade proves adoption isolation against the qualified source's grant
// manifest, the one dcctl supplies, not this build's. A database granted
// this build's manifest passes against that manifest and fails against
// another one.
func TestFleetPGUpgradeAdoptionUsesTheSuppliedManifest(t *testing.T) {
	f := newInstallFixture(t)
	f.prepare(t)
	ctx := t.Context()
	// An upgrade starts from an install whose adoption was activated.
	require.Empty(t, f.ActivateAdoption(ctx, "a", installKey, alwaysOffline).Problems)
	const differ = "fleet runtime privileges differ from this release"
	require.Empty(t, f.VerifyUpgradeAdoption(ctx, "a", installKey, RuntimeGrants()).Problems)
	source := slices.Clone(RuntimeGrants())
	require.Greater(t, len(source), 1)
	r := f.VerifyUpgradeAdoption(ctx, "a", installKey, source[:len(source)-1])
	require.Contains(t, r.Problems, differ)
	require.NotEqual(t, "adoption verified", r.State)
	// The source check leaves no session behind to block the next proof.
	require.Empty(t, f.VerifyAdoption(ctx, "a", installKey).Problems)
}

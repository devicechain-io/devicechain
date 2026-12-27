// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"context"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/schema"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
)

func TestFleetPGProviderFinalizeRace(t *testing.T) {
	db := pgtest.OpenArea(t, "fleet").Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	ctx := t.Context()
	g := GrantOperator{DB: db, Project: "first", Issuer: "https://login.example.org", Operator: "operator", Binding: "plan"}
	require.NoError(t, g.Prepare(ctx, make([]byte, 32), false))
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range cap(errs) {
		wg.Go(func() { errs <- g.Finalize(ctx, "admin@example.org", "inc1.initial") })
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.NoError(t, g.Change(ctx, "one", "revoke", g.Issuer, "admin@example.org", "inc1.initial", PermissionRead))
	require.NoError(t, g.Finalize(ctx, "admin@example.org", "inc1.initial"))
	var n int64
	require.NoError(t, db.Table("provider_project_grants").Count(&n).Error)
	require.EqualValues(t, 3, n, "the first administrator's four permissions but the revoked one")
	require.NoError(t, db.Table("provider_bootstraps").Count(&n).Error)
	require.EqualValues(t, 1, n)
}

func TestFleetPGGrantFences(t *testing.T) {
	db := pgtest.OpenArea(t, "fleet").Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	ctx := t.Context()
	refuse := func(context.Context) error { return context.Canceled }
	g := GrantOperator{DB: db, Project: "first", Operator: "operator", Binding: "plan", Issuer: "https://login.example.org", BeforePrepareCommit: refuse}
	key := make([]byte, 32)
	require.ErrorIs(t, g.Prepare(ctx, key, false), context.Canceled)
	var n int64
	for _, table := range []string{"provider_projects", "provider_adoption_keys"} {
		require.NoError(t, db.Table(table).Count(&n).Error)
		require.Zero(t, n)
	}
	g.BeforePrepareCommit = nil
	require.NoError(t, g.Prepare(ctx, key, false))
	g.BeforeCommit = refuse
	restore := func() error { return g.Restore(ctx, "restore", "fresh", key) }
	require.ErrorIs(t, restore(), context.Canceled)
	require.NoError(t, db.Model(&providerGrantAction{}).Where("request = ?", "restore").Count(&n).Error)
	require.Zero(t, n)
	// A rolled-back restore is no evidence for publication.
	require.ErrorIs(t, g.Restored(ctx, "restore", "fresh"), errGrant)
	g.BeforeCommit = nil
	require.NoError(t, restore())
	require.NoError(t, db.Model(&providerGrantAction{}).Where("request = ?", "restore").Count(&n).Error)
	require.EqualValues(t, 1, n)
	require.NoError(t, g.Restored(ctx, "restore", "fresh"))
	require.ErrorIs(t, g.Restored(ctx, "restore", "other"), errGrant)
}

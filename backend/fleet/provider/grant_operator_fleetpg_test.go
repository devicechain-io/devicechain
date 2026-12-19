// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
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
	require.EqualValues(t, 2, n)
	require.NoError(t, db.Table("provider_bootstraps").Count(&n).Error)
	require.EqualValues(t, 1, n)
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Complete another caller's delete and create between the reference check
// and the first caller's write. Both callers use the same tenant and token.
func TestClaimsV20DMDeleteResolvedTypePostgres(t *testing.T) {
	const token = "reused"
	for _, tc := range []struct {
		name   string
		remove func(*Api, context.Context, string) (bool, error)
		create func(*Api, context.Context) (any, error)
	}{
		{"area", (*Api).DeleteAreaType, func(api *Api, ctx context.Context) (any, error) {
			return api.CreateAreaType(ctx, &AreaTypeCreateRequest{Token: token})
		}},
		{"customer", (*Api).DeleteCustomerType, func(api *Api, ctx context.Context) (any, error) {
			return api.CreateCustomerType(ctx, &CustomerTypeCreateRequest{Token: token})
		}},
		{"relationship", (*Api).DeleteEntityRelationshipType, func(api *Api, ctx context.Context) (any, error) {
			return api.CreateEntityRelationshipType(ctx, &EntityRelationshipTypeCreateRequest{Token: token})
		}},
		{"window", (*Api).DeleteMaintenanceWindow, func(api *Api, ctx context.Context) (any, error) {
			return api.CreateMaintenanceWindow(ctx, &MaintenanceWindowCreateRequest{Token: token, Timezone: "UTC", Slots: sundayNightSlots})
		}},
		{"asset", (*Api).DeleteAssetType, func(api *Api, ctx context.Context) (any, error) {
			return api.CreateAssetType(ctx, &AssetTypeCreateRequest{Token: token})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPgFixture(t)
			_, err := tc.create(f.api, f.ctx)
			require.NoError(t, err)
			var replacement any
			ctx := afterDeleteRead(t, f, "count(", func() {
				ok, err := tc.remove(f.api, f.ctx, token)
				require.NoError(t, err)
				require.True(t, ok)
				replacement, err = tc.create(f.api, f.ctx)
				require.NoError(t, err)
			})
			deleted, err := tc.remove(f.api, ctx, token)
			require.NotNil(t, replacement)
			require.NoError(t, err)
			require.NoError(t, f.mgr.DB(f.ctx).First(replacement).Error, "deleted the replacement")
			require.False(t, deleted)
		})
	}
}

// A synchronous pause lets the other caller commit on its own connection.
// Only the outer delete carries this marker.
func afterDeleteRead(t *testing.T, f *pgFixture, query string, run func()) context.Context {
	t.Helper()
	queries := f.mgr.Database.Callback().Query()
	const hook = "test:interleave-delete"
	fired := false
	require.NoError(t, queries.After("gorm:query").Register(hook, func(tx *gorm.DB) {
		if !fired && tx.Statement.Context.Value(deleteRaceRole{}) == "first" && strings.Contains(tx.Statement.SQL.String(), query) {
			fired = true
			run()
		}
	}))
	t.Cleanup(func() {
		_ = queries.Remove(hook)
		require.True(t, fired, "delete never reached %q", query)
	})
	return context.WithValue(f.ctx, deleteRaceRole{}, "first")
}

// Check the actual parent DELETE, even when locks would hide a token-only
// predicate. Match the standalone primary key, never tenant_id or a child FK.
func guardCleanupDelete(t *testing.T, api *Api, table string) {
	t.Helper()
	deletes := api.RDB.Database.Callback().Delete()
	const hook = "test:guard-cleanup-delete"
	seen := false
	require.NoError(t, deletes.After("gorm:delete").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table != table {
			return
		}
		seen = true
		_, where, ok := strings.Cut(tx.Statement.SQL.String(), " WHERE ")
		require.True(t, ok)
		for _, column := range []string{"id", "tenant_id", "token"} {
			require.Regexp(t, `\b`+column+`"?\s*=\s*\$[0-9]+`, where, "unbound %s delete", table)
		}
	}))
	t.Cleanup(func() {
		_ = deletes.Remove(hook)
		require.True(t, seen, "no delete observed on %s", table)
	})
}

func TestClaimsV20DMDeleteResolvedAssetPostgres(t *testing.T) {
	f := newPgFixture(t)
	db := f.mgr.DB(f.ctx)
	_, err := f.api.CreateAssetType(f.ctx, &AssetTypeCreateRequest{Token: "kind"})
	require.NoError(t, err)
	create := func() *Asset {
		row, err := f.api.CreateAsset(f.ctx, &AssetCreateRequest{Token: "target", AssetTypeToken: "kind"})
		require.NoError(t, err)
		return row
	}
	// A historical row can share a live token under the partial unique
	// index. The winning hard delete must leave it alone too.
	history := create()
	require.NoError(t, db.Delete(history).Error)
	original := create()
	var replacement *Asset
	ctx := afterDeleteRead(t, f, `"assets"`, func() {
		ok, err := f.api.DeleteAsset(f.ctx, original.Token)
		require.NoError(t, err)
		require.True(t, ok)
		replacement = create()
		require.NoError(t, db.Create(&EntityAttribute{EntityType: "asset", EntityId: replacement.ID,
			Scope: "SHARED", AttrKey: "kind", ValueType: "STRING", LastUpdated: time.Now()}).Error)
	})
	deleted, err := f.api.DeleteAsset(ctx, original.Token)
	require.NoError(t, err)
	require.False(t, deleted)
	require.NotNil(t, replacement)
	require.NoError(t, db.First(replacement).Error)
	require.NoError(t, db.Unscoped().First(history).Error, "removed historical asset")
	require.EqualValues(t, 1, f.count(&EntityAttribute{}))
	var facts []PendingEntityDeletion
	require.NoError(t, db.Find(&facts).Error)
	require.Len(t, facts, 1)
	require.Equal(t, original.ID, facts[0].EntityId)
}

// Model a stored token change after resolution. The ID still exists, so
// the version cleanup runs. A zero-row final delete must roll it back.
func TestClaimsV20DMDeleteAssetTypeRollbackPostgres(t *testing.T) {
	f := newPgFixture(t)
	old := seedTypeWithSchema(t, f.api, f.ctx, "target", "[]", true)
	guardCleanupDelete(t, f.api, "asset_types")
	ctx := afterDeleteRead(t, f, "count(", func() {
		require.NoError(t, f.mgr.DB(f.ctx).Model(old).UpdateColumn("token", "moved").Error)
		seedTypeWithSchema(t, f.api, f.ctx, "target", "[]", true)
	})
	deleted, err := f.api.DeleteAssetType(ctx, old.Token)
	require.NoError(t, err)
	require.False(t, deleted)
	for _, token := range []string{"moved", "target"} {
		versions, err := f.api.AssetTypeVersions(f.ctx, token, nil)
		require.NoError(t, err)
		require.Len(t, versions, 1, token)
	}
}

// A system caller gets no implicit tenant predicate from the callback.
func TestClaimsV20DMDeleteTenantPinPostgres(t *testing.T) {
	f := newPgFixture(t)
	at, err := f.api.CreateAreaType(f.ctx, &AreaTypeCreateRequest{Token: "target"})
	require.NoError(t, err)
	db := f.mgr.DB(core.WithSystemContext(context.Background()))
	err = hardDeleteResolved(db, &AreaType{}, at.ID, f.tenant+"-other", at.Token)
	require.ErrorIs(t, err, errEntityGoneBeforeDelete)
	require.NoError(t, f.mgr.DB(f.ctx).First(at).Error)
}

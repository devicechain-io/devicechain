// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Admin operations bypass automatic tenant scoping. Insert Globex first so a
// lookup by provider or function alone finds the wrong tenant's row.
func TestAdminGrantAndAssignmentMutationsRemainTenantScoped(t *testing.T) {
	api := newTestApi(t)
	ctx := adminCtx()
	for _, token := range []string{"shared", "alpha", "beta"} {
		mustProvider(t, api, token)
	}
	require.NoError(t, api.GrantProviderToTenant(ctx, "globex", "shared"))
	require.NoError(t, api.GrantProviderToTenant(ctx, "globex", "beta"))
	require.NoError(t, api.SetFunctionModel(ctx, "globex", FunctionRuleDrafting, "shared"))
	require.NoError(t, api.GrantProviderToTenant(ctx, "acme", "shared"))
	require.NoError(t, api.GrantProviderToTenant(ctx, "acme", "alpha"))
	require.NoError(t, api.SetFunctionModel(ctx, "acme", FunctionRuleDrafting, "alpha"))

	checkGrants := func(tenant string, want ...string) {
		t.Helper()
		grants, err := api.ListTenantGrants(ctx, tenant)
		require.NoError(t, err)
		require.Len(t, grants, len(want))
		for i, grant := range grants {
			assert.Equal(t, tenant, grant.TenantToken)
			assert.Equal(t, want[i], grant.Provider.Token)
		}
	}
	checkChoice := func(tenant, want string) {
		t.Helper()
		choices, err := api.ListFunctionAssignments(ctx, tenant)
		require.NoError(t, err)
		require.Len(t, choices, 1)
		assert.Equal(t, FunctionRuleDrafting, choices[0].Function)
		assert.Equal(t, want, choices[0].Provider.Token)
	}
	checkGrants("acme", "alpha", "shared")
	checkGrants("globex", "beta", "shared")
	checkChoice("acme", "alpha")
	require.NoError(t, api.SetFunctionModel(ctx, "acme", FunctionRuleDrafting, "shared"))
	checkChoice("acme", "shared")
	checkChoice("globex", "shared")

	for _, want := range []bool{true, false} {
		removed, err := api.RevokeProviderFromTenant(ctx, "acme", "shared")
		require.NoError(t, err)
		assert.Equal(t, want, removed)
	}
	checkGrants("acme", "alpha")
	checkChoice("acme", "shared")
	assert.Nil(t, resolveFor(t, api, "acme", "bronze"), "Globex's grant cannot satisfy Acme's choice")
	for _, want := range []bool{true, false} {
		removed, err := api.ClearFunctionModel(ctx, "acme", FunctionRuleDrafting)
		require.NoError(t, err)
		assert.Equal(t, want, removed)
	}
	choices, err := api.ListFunctionAssignments(ctx, "acme")
	require.NoError(t, err)
	assert.Empty(t, choices)
	checkGrants("globex", "beta", "shared")
	checkChoice("globex", "shared")
	chosen := resolveFor(t, api, "globex", "bronze")
	require.NotNil(t, chosen)
	assert.Equal(t, "shared", chosen.Token)
}

func TestConcurrentGrantAndRevokeAreIdempotent(t *testing.T) {
	checkConcurrentGrantAndRevoke(t, func(t *testing.T) *Api {
		// WAL lets a second connection commit while the first holds a read snapshot.
		db := sqlitetest.OpenDSN(t, filepath.Join(t.TempDir(), "grant.db")+"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)", nil)
		return newTestApiOn(t, db)
	})
}

func checkConcurrentGrantAndRevoke(t *testing.T, newAPI func(*testing.T) *Api) {
	t.Helper()
	for _, tc := range []struct {
		scope  string
		table  string
		grant  func(*Api, context.Context, string, string) error
		revoke func(*Api, context.Context, string, string) (bool, error)
	}{
		{"tenant", AIProviderTenantGrant{}.TableName(), (*Api).GrantProviderToTenant, (*Api).RevokeProviderFromTenant},
		{"tier", AIProviderTierGrant{}.TableName(), (*Api).GrantProviderToTier, (*Api).RevokeProviderFromTier},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			api := newAPI(t)
			db := api.RDB.Database
			require.NoError(t, db.AutoMigrate(&rdb.AuditEvent{}))
			require.NoError(t, rdb.RegisterAuditJournal(db))
			mustProvider(t, api, "sonnet")
			ctx := adminCtx()
			checkCount := func(want int64) {
				t.Helper()
				var count int64
				require.NoError(t, api.sys(ctx).Table(tc.table).Count(&count).Error)
				require.Equal(t, want, count)
			}

			// Let the second request commit after any lookup but immediately
			// before the first request writes. Both use the real API and journal.
			require.NoError(t, api.sys(ctx).Connection(func(conn *gorm.DB) error {
				other := NewApi(&rdb.RdbManager{Database: conn}, api.Secrets)
				granted, revoked := false, false
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:grant_first", func(tx *gorm.DB) {
					if granted || tx.Statement.Table != tc.table {
						return
					}
					granted = true
					require.NoError(t, tc.grant(other, ctx, "gold", "sonnet"))
				}))
				assert.NoError(t, tc.grant(api, ctx, "gold", "sonnet"))
				require.True(t, granted)
				checkCount(1)

				require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("test:revoke_first", func(tx *gorm.DB) {
					if revoked || tx.Statement.Table != tc.table {
						return
					}
					revoked = true
					removed, err := tc.revoke(other, ctx, "gold", "sonnet")
					require.NoError(t, err)
					require.True(t, removed)
				}))
				removed, err := tc.revoke(api, ctx, "gold", "sonnet")
				require.NoError(t, err)
				require.True(t, revoked)
				assert.False(t, removed, "the other request already removed this grant")
				checkCount(0)
				return nil
			}))

			var events []rdb.AuditEvent
			require.NoError(t, api.sys(ctx).Where("table_name = ?", tc.table).Order("id").Find(&events).Error)
			require.Len(t, events, 2)
			assert.Equal(t, "create", events[0].Operation)
			assert.Equal(t, "delete", events[1].Operation)
			assert.NotEmpty(t, events[0].EntityPK)
			assert.Equal(t, events[0].EntityPK, events[1].EntityPK)
		})
	}
}

func TestConcurrentClearFunctionModelReportsOneRemoval(t *testing.T) {
	db := sqlitetest.OpenDSN(t, filepath.Join(t.TempDir(), "clear.db")+"?_pragma=journal_mode(WAL)", nil)
	checkConcurrentClearFunctionModel(t, newTestApiOn(t, db))
}

func checkConcurrentClearFunctionModel(t *testing.T, api *Api) {
	t.Helper()
	db := api.RDB.Database
	require.NoError(t, db.AutoMigrate(&rdb.AuditEvent{}))
	require.NoError(t, rdb.RegisterAuditJournal(db))
	ctx := adminCtx()
	mustProvider(t, api, "sonnet")
	require.NoError(t, api.SetFunctionModel(ctx, "acme", FunctionRuleDrafting, "sonnet"))
	require.NoError(t, api.sys(ctx).Connection(func(conn *gorm.DB) error {
		other := NewApi(&rdb.RdbManager{Database: conn}, api.Secrets)
		fired := false
		require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("test:clear_first", func(tx *gorm.DB) {
			if fired || tx.Statement.Table != (AIFunctionAssignment{}).TableName() {
				return
			}
			fired = true
			removed, err := other.ClearFunctionModel(ctx, "acme", FunctionRuleDrafting)
			require.NoError(t, err)
			require.True(t, removed)
		}))
		removed, err := api.ClearFunctionModel(ctx, "acme", FunctionRuleDrafting)
		require.NoError(t, err)
		require.True(t, fired)
		require.False(t, removed)
		return nil
	}))
	events := assignmentAudit(t, db)
	require.Len(t, events, 2)
	require.Equal(t, "create", events[0].Operation)
	require.Equal(t, "delete", events[1].Operation)
	require.Equal(t, events[0].EntityPK, events[1].EntityPK)
}

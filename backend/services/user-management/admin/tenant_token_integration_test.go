// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package admin

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/internal/concurrencytest"
	"github.com/devicechain-io/dc-user-management/purge"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// This is the v1.18 insert shape, with no transaction isolation override.
const legacyTenantInsert = "INSERT INTO iam_tenants(token, name, enabled, tier_id) VALUES (?, 'Acme', true, ?) RETURNING id"

func TestPostgresTenantTokenExactLiveRetry(t *testing.T) {
	for _, history := range []string{"predecessor", "case-alias"} {
		t.Run(history, func(t *testing.T) {
			e := newPostgresPlaneEnv(t)
			db := e.db.WithContext(core.WithSystemContext(t.Context()))
			legacyTenantReuse(t, db)
			tier := mustTenant(t, e.s, "acme").TierID
			if history == "predecessor" {
				cutAcme(t, e.s)
				completePurgeOf(t, e.s, "acme", 0)
				require.NoError(t, db.Exec(legacyTenantInsert, "acme", tier).Error)
			} else {
				require.NoError(t, db.Exec(legacyTenantInsert, "ACME", tier).Error)
			}
			require.NoError(t, schema.NewTenantTokenMigration().Migrate(db))
			_, err := e.s.CreateTenant(t.Context(), TenantInput{Token: new("acme"), TierToken: "it-silver"})
			require.True(t, conflict.Is(err), "exact live retry returned %v", err)
			require.True(t, rdb.IsUniqueViolation(db.Exec(legacyTenantInsert, "acme", tier).Error))
		})
	}
}

func TestPostgresTenantTokenLegacyStrictIsolation(t *testing.T) {
	for _, isolation := range []string{"repeatable read", "serializable"} {
		t.Run(isolation, func(t *testing.T) {
			e := newPostgresPlaneEnv(t)
			db := e.db.WithContext(core.WithSystemContext(t.Context())).Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
			tier := mustTenant(t, e.s, "acme").TierID
			cutAcme(t, e.s)
			completePurgeOf(t, e.s, "acme", 0)
			require.NoError(t, db.Connection(func(conn *gorm.DB) error {
				require.NoError(t, conn.Exec("SET default_transaction_isolation = '"+isolation+"'").Error)
				defer func() { require.NoError(t, conn.Exec("RESET default_transaction_isolation").Error) }()
				require.NoError(t, conn.Transaction(func(tx *gorm.DB) error {
					var actual string
					require.NoError(t, tx.Raw("SHOW transaction_isolation").Scan(&actual).Error)
					require.Equal(t, isolation, actual)
					return tx.Exec(legacyTenantInsert, "fresh", tier).Error
				}))
				for _, token := range []string{"ACME", "FRESH"} {
					err := conn.Transaction(func(tx *gorm.DB) error {
						return tx.Exec(legacyTenantInsert, token, tier).Error
					})
					require.Error(t, err, "strict isolation must still enforce retirement and case uniqueness")
				}
				return nil
			}))
		})
	}
}

func TestPostgresTenantTokenRetirement(t *testing.T) {
	e := newPostgresPlaneEnv(t)
	ctx := t.Context()
	db := e.db.WithContext(core.WithSystemContext(ctx))
	tier := mustTenant(t, e.s, "acme").TierID
	legacyTenantReuse(t, db)
	cutAcme(t, e.s)
	completePurgeOf(t, e.s, "acme", 0)
	_, err := e.s.DeleteTenant(ctx, "globex")
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, schema.NewTenantTokenMigration().Migrate(db))
	}
	check := func(token string) {
		t.Helper()
		_, err := e.s.CreateTenant(ctx, TenantInput{Token: new(token), TierToken: "it-silver"})
		require.ErrorIs(t, err, ErrTenantTokenReserved)
		require.False(t, conflict.Is(err))
		require.Equal(t, "TENANT_DELETED", err.(interface{ Extensions() map[string]any }).Extensions()["code"])
		err = db.Exec(legacyTenantInsert, token, tier).Error
		require.Equal(t, "PT001", rdb.SQLState(err))
		require.ErrorContains(t, err, "used by a deleted tenant")
		require.Empty(t, integrity.All(err), "v1.18 redacts integrity errors and tolerates conflicts")
	}
	check("globex")
	completePurgeOf(t, e.s, "globex", 0)
	check("globex")
	check("acme")
	check("AcME")
	require.Error(t, db.Exec("DELETE FROM iam_tenant_purges WHERE token = 'acme'").Error)
	require.NoError(t, db.Exec("INSERT INTO purged_tenants VALUES ('partial', now(), now(), now())").Error)
	check("partial")
	require.NoError(t, db.Exec(legacyTenantInsert, "fresh", tier).Error)
	require.Error(t, db.Exec("UPDATE iam_tenants SET token = 'acme' WHERE token = 'fresh'").Error)
	require.Error(t, db.Exec("DELETE FROM iam_tenants WHERE token = 'fresh'").Error)
}

func TestPostgresTenantTokenRace(t *testing.T) {
	for _, other := range []string{"race", "RACE"} {
		t.Run(other, func(t *testing.T) {
			e := newPostgresPlaneEnv(t)
			release := concurrencytest.Park(t, e.db, false, func(tx *gorm.DB) bool {
				return tx.Statement.Table == "iam_tenant_tiers"
			})
			results := make(chan error, 2)
			for _, token := range []string{"race", other} {
				go func() {
					_, err := e.s.CreateTenant(concurrencytest.Context(t.Context(), false), TenantInput{Token: new(token), TierToken: "it-silver"})
					results <- err
				}()
			}
			release(2)
			a, b := <-results, <-results
			if a != nil {
				a, b = b, a
			}
			require.NoError(t, a)
			require.Error(t, b)
			require.Equal(t, other == "race", conflict.Is(b), "only an exact active duplicate is idempotent")
			if other != "race" {
				var coded interface{ Extensions() map[string]any }
				require.ErrorAs(t, b, &coded)
				require.Equal(t, "TENANT_TOKEN_CASE_MISMATCH", coded.Extensions()["code"])
				require.ErrorContains(t, b, "different capitalization")
				require.NotContains(t, b.Error(), "SQLSTATE")
			}
		})
	}
}

type pausedDelete struct {
	blob.Store
	resume func()
}

func (p pausedDelete) DeleteTenant(ctx context.Context, token string) (int64, error) {
	p.resume() // the old request has already reached the store
	return p.Store.DeleteTenant(ctx, token)
}

func TestPostgresPausedFilesystemPurge(t *testing.T) {
	for _, mode := range []string{"unprotected", "protected"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			e := newPostgresPlaneEnv(t)
			require.NoError(t, schema.NewTenantTokenMigration().Migrate(e.db))
			if mode == "unprotected" {
				legacyTenantReuse(t, e.db)
			}
			fs, err := blob.NewFilesystemStore(blob.Config{Directory: t.TempDir()}, "inst")
			require.NoError(t, err)
			rec := cutAcme(t, e.s)
			var marker blob.Ref
			stale := purge.NewObject(pausedDelete{fs, func() {
				_, err := purge.NewObject(fs, e.s.iam).Erase(ctx, "acme", rec.Epoch)
				require.NoError(t, err)
				completePurgeOf(t, e.s, "acme", 0)
				input := TenantInput{Token: new("acme"), Name: "Acme", TierToken: "it-silver"}
				_, err = e.s.CreateTenant(ctx, input)
				if mode == "protected" {
					require.ErrorIs(t, err, ErrTenantTokenReserved)
					input.Token = new("acme-2")
					_, err = e.s.CreateTenant(ctx, input)
				}
				require.NoError(t, err)
				marker, err = fs.Put(ctx, blob.Key{Tenant: *input.Token, Purpose: "artifacts", ID: "marker"}, strings.NewReader("new"), blob.PutOptions{})
				require.NoError(t, err)
				_, err = fs.Stat(ctx, marker)
				require.NoError(t, err)
			}}, e.s.iam)
			_, err = stale.Erase(ctx, "acme", rec.Epoch)
			require.NoError(t, err)
			_, err = fs.Stat(ctx, marker)
			if mode == "protected" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, blob.ErrNotFound)
			}
			final, err := e.s.iam.PurgeRecordFor(ctx, "acme", rec.Epoch)
			require.NoError(t, err)
			require.NotNil(t, final.CompletedAt)
		})
	}
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package controljournal

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Only a capture that reads an activation pins READ COMMITTED. Every other
// capture, such as a shadow floor upsert, keeps the database default exactly
// as before, here a stricter REPEATABLE READ.
func TestCaptureIsolationIsPinnedOnlyForActivationReaders(t *testing.T) {
	db, schema := journalPostgres(t)
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("SET search_path TO "+schema).Error)
		defer func() { require.NoError(t, conn.Exec("RESET search_path").Error) }()
		require.NoError(t, conn.AutoMigrate(&rdb.PurgedTenant{}))
		require.NoError(t, conn.Exec("SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL REPEATABLE READ").Error)
		defer func() {
			require.NoError(t, conn.Exec("SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL READ COMMITTED").Error)
		}()
		j := &Journal{db: &rdb.RdbManager{Database: conn}}
		ctx := core.WithTenant(t.Context(), "acme")
		placement := rdb.EvidencePlacement{}
		for _, tc := range []struct {
			name    string
			capture func(run func(*gorm.DB, func(time.Time, rdb.TenantIncarnation) bool) error) error
			want    string
		}{
			{"ordinary capture keeps the default", func(run func(*gorm.DB, func(time.Time, rdb.TenantIncarnation) bool) error) error {
				return j.WithCapture(ctx, "acme", placement, run)
			}, "repeatable read"},
			{"activation capture reads committed", func(run func(*gorm.DB, func(time.Time, rdb.TenantIncarnation) bool) error) error {
				return j.WithActivationCapture(ctx, "acme", placement, run)
			}, "read committed"},
		} {
			var got string
			require.NoError(t, tc.capture(func(tx *gorm.DB, _ func(time.Time, rdb.TenantIncarnation) bool) error {
				return tx.Raw("SELECT current_setting('transaction_isolation')").Scan(&got).Error
			}), tc.name)
			require.Equal(t, tc.want, got, tc.name)
		}
		return nil
	}))
}

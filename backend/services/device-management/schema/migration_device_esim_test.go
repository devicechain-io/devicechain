// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestESIMMigrationSnapshot(t *testing.T) {
	migration := NewDeviceESIMSchema()
	ids := make([]string, 0, len(Migrations))
	for _, m := range Migrations {
		ids = append(ids, m.ID)
	}
	require.Contains(t, ids, migration.ID)
	require.Greater(t, migration.ID, "20270406000001")
	db, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, db.AutoMigrate(&deviceESIMSnapshot{}))
		require.True(t, db.Migrator().HasTable("device_esim"))
		for _, name := range []string{"uix_device_esim_eid", "uix_device_esim_iccid"} {
			require.True(t, db.Migrator().HasIndex(&deviceESIMSnapshot{}, name))
		}
	}
}

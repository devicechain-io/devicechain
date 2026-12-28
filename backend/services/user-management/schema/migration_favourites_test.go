// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestFavouriteCascade(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil, "_pragma=foreign_keys(1)")
	require.NoError(t, db.AutoMigrate(&favouriteMember{}))
	m := NewFavouritesMigration()
	require.NoError(t, m.Migrate(db))
	require.NoError(t, db.Create(&favouriteMember{ID: 1}).Error)
	row := favourite{TenantId: "acme", MembershipID: 1, Kind: "PAGE", PageKey: "home"}
	require.NoError(t, db.Create(&row).Error)
	require.NoError(t, m.Migrate(db))
	var n int64
	require.NoError(t, db.Model(&favourite{}).Count(&n).Error)
	require.Equal(t, int64(1), n)
	require.NoError(t, db.Delete(&favouriteMember{}, 1).Error)
	require.NoError(t, db.Model(&favourite{}).Count(&n).Error)
	require.Zero(t, n)
}

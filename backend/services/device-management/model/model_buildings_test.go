// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestBuildingModelsMatchStorage(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, schema.NewBuildingsSchema().Migrate(db))
	require.NoError(t, schema.NewRoomIndexSchema().Migrate(db))
	live := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, live.AutoMigrate(&Building{}, &BuildingVersion{}, &BuildingSpace{}, &Placement{}, &BuildingPicture{}))
	for _, table := range []string{"buildings", "building_versions", "building_spaces", "placements", "building_pictures"} {
		want := tableShape(t, db, table)
		require.NotEmpty(t, want)
		require.Equal(t, want, tableShape(t, live, table), table)
	}

	require.NoError(t, rdb.RegisterTenantScoping(db))
	for _, tenant := range []string{"a", "b"} {
		scoped := db.WithContext(core.WithTenant(context.Background(), tenant))
		b := &Building{Token: "office", Name: "Office", FrameId: 1, Draft: []byte(`{"opaque":true}`)}
		require.NoError(t, scoped.Create(b).Error)
		require.Equal(t, tenant, b.TenantId)
		var found []Building
		require.NoError(t, scoped.Find(&found).Error)
		require.Len(t, found, 1)
		require.Equal(t, b.ID, found[0].ID)
		require.JSONEq(t, string(b.Draft), string(found[0].Draft))
	}
	require.ErrorIs(t, db.Find(&[]Placement{}).Error, core.ErrNoTenant)
}

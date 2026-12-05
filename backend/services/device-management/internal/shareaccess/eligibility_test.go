// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package shareaccess

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestShareEligibilityChecksCurrentExactOwnership(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&model.Customer{}, &model.Device{}, &model.EntityRelationshipType{}, &model.EntityRelationship{}))
	reader := Reader{RDB: &rdb.RdbManager{Database: db}}
	ctx := core.WithTenant(context.Background(), "acme")
	db = reader.RDB.DB(ctx)
	customer := model.Customer{}
	customer.Token = "works"
	require.NoError(t, db.Create(&customer).Error)
	device := model.Device{}
	device.Token = "pump"
	require.NoError(t, db.Create(&device).Error)
	edge := func(token string, tracked bool) *model.EntityRelationship {
		kind := model.EntityRelationshipType{Tracked: tracked}
		kind.Token = token
		require.NoError(t, db.Create(&kind).Error)
		row := &model.EntityRelationship{SourceType: "device", SourceId: device.ID, TargetType: "customer",
			TargetId: customer.ID, TargetToken: customer.Token, RelationshipTypeId: kind.ID}
		row.Token = token
		require.NoError(t, db.Create(row).Error)
		return row
	}
	input := sharelink.Eligibility{Customer: sharelink.Identity{Token: "works", ID: int64(customer.ID)},
		Devices: []sharelink.Identity{{ID: int64(device.ID), Token: "pump"}}}
	verify := func(c context.Context, expected bool) {
		t.Helper()
		ok, err := reader.Eligible(c, input)
		require.NoError(t, err)
		require.Equal(t, expected, ok)
	}

	edge("nearby", false)
	verify(ctx, false)
	owner := edge("owner", true)
	verify(ctx, true)
	verify(core.WithTenant(context.Background(), "other"), false)
	input.Devices[0].Token = "reused"
	verify(ctx, false)
	input.Devices[0].Token = "pump"
	input.Devices[0].ID++
	verify(ctx, false)
	input.Devices[0].ID--
	require.NoError(t, db.Delete(owner).Error)
	verify(ctx, false)
}

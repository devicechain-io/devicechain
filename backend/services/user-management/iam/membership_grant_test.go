// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam_test

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestVerifyMembershipGrantRequiresTenantAndCurrentActiveGeneration(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&iam.Identity{}, &iam.Tenant{}, &iam.Membership{}))
	require.NoError(t, schema.NewMembershipGrantMigration().Migrate(db))
	ctx := context.Background()
	store := iam.NewStore(&rdb.RdbManager{Database: db})
	identity := iam.Identity{Email: "admin@example.com", Enabled: true}
	require.NoError(t, db.Create(&identity).Error)
	for _, tenant := range []string{"acme", "globex"} {
		require.NoError(t, db.Create(&iam.Tenant{Token: tenant, Enabled: true, PurgeState: iam.PurgeActive}).Error)
	}
	mem := iam.Membership{TenantId: "acme", IdentityID: identity.ID, Enabled: true}
	require.NoError(t, db.Create(&mem).Error)
	oldGrant := auth.MembershipGrant{ID: mem.ID, Generation: 1}
	check := func(tenant string, grant auth.MembershipGrant, active bool) {
		t.Helper()
		ok, err := store.VerifyMembershipGrant(ctx, tenant, grant)
		require.NoError(t, err)
		require.Equal(t, active, ok)
	}
	check("acme", oldGrant, true)
	check("globex", oldGrant, false)
	require.NoError(t, db.Model(&mem).Update("enabled", false).Error)
	check("acme", oldGrant, false)
	check("acme", auth.MembershipGrant{ID: mem.ID, Generation: 2}, false)
	// This legacy write omits the generation, as a pod from the prior release would.
	require.NoError(t, db.Exec("UPDATE iam_memberships SET enabled = TRUE WHERE id = ?", mem.ID).Error)
	check("acme", oldGrant, false)
	newGrant := auth.MembershipGrant{ID: mem.ID, Generation: 3}
	check("acme", newGrant, true)
	require.NoError(t, db.Model(&iam.Tenant{}).Where("token = ?", "acme").Update("enabled", false).Error)
	check("acme", newGrant, false)
	check("acme", auth.MembershipGrant{ID: mem.ID, Generation: 4}, false)
}

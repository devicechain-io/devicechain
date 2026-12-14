// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestControlBudgetMigrationReplay(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	migrate := NewControlBudgetSchema().Migrate
	require.NoError(t, migrate(db))
	row := controljournal.BudgetScope{TenantId: "a", Scope: "site", Leases: "{}"}
	require.NoError(t, db.Create(&row).Error)
	require.NoError(t, migrate(db))
	require.Error(t, db.Create(&row).Error)
	row.TenantId = "b"
	require.NoError(t, db.Create(&row).Error)
	var n int64
	require.NoError(t, db.Model(&controljournal.BudgetScope{}).Count(&n).Error)
	require.EqualValues(t, 2, n)
}

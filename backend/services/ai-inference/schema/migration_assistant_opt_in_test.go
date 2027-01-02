// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAssistantOptInMigrationKeepsAChoiceOnReplay(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, NewAssistantOptInMigration().Migrate(db))
	require.NoError(t, db.Create(&assistantOptInSnapshot{TenantId: "acme", Enabled: true, ChangedAt: time.Now(), ChangedBy: "ada"}).Error)
	require.NoError(t, NewAssistantOptInMigration().Migrate(db))
	var row assistantOptInSnapshot
	require.NoError(t, db.Take(&row, "tenant_id = ?", "acme").Error)
	require.True(t, row.Enabled)
}

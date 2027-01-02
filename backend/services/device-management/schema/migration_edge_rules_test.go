// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestEdgeRulesMigrationKeepsOldWriter(t *testing.T) {
	db := sqlitetest.OpenMemory(t, &gorm.Config{Logger: logger.Discard, PrepareStmt: true})
	checkOldHeartbeat(t, db)
}

func checkOldHeartbeat(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&edgeAgentSnapshot{}))
	a := edgeAgentSnapshot{TenantId: "site", DeviceId: 1}
	require.NoError(t, db.Create(&a).Error)
	write := func() {
		require.NoError(t, db.Model(&a).Update("version", "old").Error)
		var read edgeAgentSnapshot
		require.NoError(t, db.Take(&read).Error)
		require.Equal(t, "old", read.Version)
	}
	write()
	m := NewEdgeRulesSchema()
	require.Equal(t, "20270710000101", m.ID)
	for range 2 {
		require.NoError(t, m.Migrate(db))
		require.True(t, db.Migrator().HasColumn(&edgeRuleSnapshot{}, "semantics"))
		write()
	}
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// A pool that answers Ping and even has browser storage is insufficient.
func TestProviderUpgradeRefusesUnverifiedPool(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, pool.Ping())
	require.NoError(t, db.Exec("CREATE TABLE provider_browser_states (id TEXT)").Error)
	require.EqualError(t, verifyConsoleDatabase(db), "fleet provider migration chain or runtime privileges unverified")
}

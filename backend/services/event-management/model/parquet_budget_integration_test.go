// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Keep the second grant uncommitted on a different connection. The third
// tenant cannot see that row yet, so only the transaction lock can stop it.
func TestIntegrationParquetSlotRace(t *testing.T) {
	db := systemDB(newPostgresManager(t, freshInstance(t, "itslot")))
	firstClaim(t, seedClaim(t, db, "a", 1))
	b := seedClaim(t, db, "b", 1)
	c := seedClaim(t, db, "c", 1)
	tx := b.DB.Begin()
	defer tx.Rollback()
	firstClaim(t, ParquetClaims{DB: tx})
	other, err := c.Claim("two")
	require.NoError(t, err)
	require.Nil(t, other)
	require.NoError(t, tx.Rollback().Error)
	firstClaim(t, c)
}

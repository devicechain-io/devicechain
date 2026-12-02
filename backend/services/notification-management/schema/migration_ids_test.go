// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// TestMigrationIDsAreAcceptedByGormigrate runs the same ID check the service runs before
// gormigrate.New. A duplicate ID makes gormigrate refuse the whole chain at startup, and
// this package's DDL tests call each migration directly, so without this nothing short
// of a real Postgres would see it.
func TestMigrationIDsAreAcceptedByGormigrate(t *testing.T) {
	require.NoError(t, rdb.CheckMigrationIDs(Migrations))
}

// This area's chain runs in strictly increasing ID order, so its slice order and its ID order
// agree. It used to be asserted by pinning the newest migration (20261118000100) as the LAST
// entry, which every later migration had to edit; the frozen prefix and the ID-sorted tail keep
// it true for anything registered after them.
func TestMigrationIDsIncreaseAlongTheChain(t *testing.T) {
	for i := 1; i < len(Migrations); i++ {
		require.Less(t, Migrations[i-1].ID, Migrations[i].ID, "migrations[%d] %s", i, Migrations[i].ID)
	}
	require.True(t, slices.ContainsFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20261118000100" }))
}

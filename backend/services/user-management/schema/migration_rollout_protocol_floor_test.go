// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
)

func TestRolloutProtocolMigrationReplaysAfterPartialApply(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	migration := NewRolloutProtocolFloorMigration()
	require.True(t, slices.ContainsFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID }))
	require.NoError(t, db.AutoMigrate(&rolloutProtocolFloorSnapshot{}))
	require.NoError(t, db.Create(&rolloutProtocolFloorSnapshot{Instance: "dc", Area: "event-management", Level: 2}).Error)
	require.NoError(t, migration.Migrate(db))

	require.NoError(t, db.Create(&rolloutProtocolAdvertisementSnapshot{
		Instance: "dc", Area: "event-management", PodUID: "pod", Incarnation: "container",
		ImageDigest: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Level:       2,
		LastSeen:    time.Now().UnixMilli(),
	}).Error)
	require.NoError(t, migration.Migrate(db))

	ledger, err := rolloutfence.NewLedger(db, "dc", time.Minute)
	require.NoError(t, err)
	reader := ledger.NewReader()
	require.NoError(t, reader.Refresh(t.Context()))
	require.True(t, reader.Allows(map[string]int64{"event-management": 2}))

	var count int64
	require.NoError(t, db.Model(&rolloutProtocolAdvertisementSnapshot{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

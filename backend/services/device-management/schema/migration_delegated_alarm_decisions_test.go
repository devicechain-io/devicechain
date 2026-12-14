// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestDelegatedAlarmDecisionMigrationReplay(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	migration := NewDelegatedAlarmDecisionsSchema()
	require.True(t, slices.ContainsFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID }))
	require.Greater(t, migration.ID, "20270217000000")
	require.NoError(t, migration.Migrate(db))
	row := delegatedAlarmDecision{
		TenantId: "first", ProposalToken: "proposal", Decision: "APPROVED",
		Actor: "reviewer", Digest: "digest", DecidedAt: time.Now().UTC(), EffectRef: "ack",
	}
	require.NoError(t, db.Create(&row).Error)
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))
	var got delegatedAlarmDecision
	require.NoError(t, db.Take(&got).Error)
	require.Equal(t, row, got)

	other := row
	other.Actor, other.Decision, other.EffectRef = "another", "REJECTED", ""
	require.Error(t, db.Create(&other).Error)
	other.TenantId = "second"
	require.NoError(t, db.Create(&other).Error)
	other.ProposalToken = "another"
	require.NoError(t, db.Create(&other).Error)

	stmt := &gorm.Statement{DB: db}
	require.NoError(t, stmt.Parse(&row))
	field := stmt.Schema.LookUpField("tenant_id")
	require.NotNil(t, field)
	require.True(t, field.NotNull)
	require.Equal(t, "varchar(128)", (&postgres.Dialector{}).DataTypeOf(field))
}

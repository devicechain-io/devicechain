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

func TestDelegatedAlarmMigrationReplays(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	migration := NewDelegatedAlarmProposalsSchema()
	require.True(t, slices.ContainsFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID }))
	require.Greater(t, migration.ID, "20270215000000")
	require.NoError(t, migration.Migrate(db))

	now := time.Now().UTC()
	row := delegatedAlarmProposal{
		CreatedAt: now, ExpiresAt: now.Add(time.Hour), TenantId: "first", Token: "same-token",
		Membership: "same-member", Customer: "customer", RequestId: "same-request",
		Principal: "proposer@example.com", SessionId: "session", Digest: "digest", Terms: []byte(`{}`),
	}
	require.NoError(t, db.Create(&row).Error)
	// Simulate an interruption before all indexes landed, then replay twice.
	require.NoError(t, db.Migrator().DropIndex(&row, "uix_delegated_alarm_proposal_request"))
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))
	require.True(t, db.Migrator().HasIndex(&row, "idx_delegated_alarm_proposal_list"))

	duplicate := row
	duplicate.ID, duplicate.Token, duplicate.Customer = 0, "new-token", "other-customer"
	require.Error(t, db.Create(&duplicate).Error)
	duplicate = row
	duplicate.ID, duplicate.RequestId = 0, "new-request"
	require.Error(t, db.Create(&duplicate).Error)
	duplicate = row
	duplicate.ID, duplicate.TenantId = 0, "second"
	require.NoError(t, db.Create(&duplicate).Error)
	var got delegatedAlarmProposal
	require.NoError(t, db.First(&got, row.ID).Error)
	require.Equal(t, row.Digest, got.Digest)
}

func TestDelegatedAlarmMigrationHasDirectPurgeColumn(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	stmt := &gorm.Statement{DB: db}
	require.NoError(t, stmt.Parse(&delegatedAlarmProposal{}))
	field := stmt.Schema.LookUpField("tenant_id")
	require.NotNil(t, field)
	require.True(t, field.NotNull)
	require.Equal(t, "varchar(128)", (&postgres.Dialector{}).DataTypeOf(field))
}

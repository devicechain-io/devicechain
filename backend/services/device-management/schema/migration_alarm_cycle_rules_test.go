// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestAlarmCycleRuleCascade(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil, "_pragma=foreign_keys(1)")
	require.NoError(t, db.Exec(`CREATE TABLE alarm_cycles (
		tenant_id varchar(128), cycle_id uuid, PRIMARY KEY (tenant_id, cycle_id))`).Error)
	require.NoError(t, db.Exec(`INSERT INTO alarm_cycles VALUES ('a','same'), ('b','same'), ('a','other')`).Error)

	index := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == "20270715000201" })
	require.Positive(t, index)
	require.Equal(t, "20270715000202", Migrations[index+1].ID)
	require.NoError(t, Migrations[index].Migrate(db))
	const appendRule = `INSERT INTO alarm_cycle_rules (tenant_id, cycle_id, rule_id, role, recorded_at)
		VALUES (?, ?, 'plant/hot', ?, CURRENT_TIMESTAMP)`
	require.Error(t, db.Exec(appendRule, "b", "other", "RAISED").Error)
	require.Error(t, db.Exec(appendRule, "a", "same", "OTHER").Error)
	for _, tenant := range []string{"a", "b"} {
		require.NoError(t, db.Exec(appendRule, tenant, "same", "RAISED").Error)
		require.Error(t, db.Exec(appendRule, tenant, "same", "JOINED").Error)
	}
	require.NoError(t, Migrations[index].Migrate(db))
	require.NoError(t, db.Exec("DELETE FROM alarm_cycles WHERE tenant_id = 'a' AND cycle_id = 'same'").Error)
	var tenants []string
	require.NoError(t, db.Raw("SELECT tenant_id FROM alarm_cycle_rules").Scan(&tenants).Error)
	require.Equal(t, []string{"b"}, tenants)

	stmt := &gorm.Statement{DB: db}
	require.NoError(t, stmt.Parse(&alarmCycleRule{}))
	field := stmt.Schema.LookUpField("tenant_id")
	require.NotNil(t, field)
	require.True(t, field.NotNull)
	require.Equal(t, "varchar(128)", (&postgres.Dialector{}).DataTypeOf(field))
}

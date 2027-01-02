// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestAuditDeliveryMixedStartupCreatesNoTables(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	registered := false
	for _, m := range Migrations {
		if m.ID == "20270710000200" {
			registered = true
			require.NoError(t, m.Migrate(db))
			require.NoError(t, m.Migrate(db))
		}
	}
	require.True(t, registered)
	require.False(t, db.Migrator().HasTable("audit_stream_pending"))
	require.False(t, db.Migrator().HasTable("audit_stream_state"))
}

func TestAuditDeliveryReplayKeepsInstanceState(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, PrepareAuditDelivery(db))
	require.NoError(t, db.Exec("INSERT INTO audit_stream_pending (event_id, admitted_at) VALUES (42, CURRENT_TIMESTAMP)").Error)
	var incarnation string
	require.NoError(t, db.Raw("SELECT incarnation FROM audit_stream_state").Row().Scan(&incarnation))
	require.NotEmpty(t, incarnation)
	require.NoError(t, db.Exec(`UPDATE audit_stream_state SET generation = 8, batch_ids = '{42}',
		started_at = CURRENT_TIMESTAMP, stopped_at = CURRENT_TIMESTAMP`).Error)
	require.NoError(t, PrepareAuditDelivery(db))
	var rows int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM audit_stream_state CROSS JOIN audit_stream_pending
		WHERE generation = 8 AND batch_ids = '{42}' AND event_id = 42
		AND stopped_at IS NOT NULL AND incarnation = ?`, incarnation).Row().Scan(&rows))
	require.EqualValues(t, 1, rows)
	for _, table := range []string{"audit_stream_pending", "audit_stream_state"} {
		require.ErrorContains(t, db.Exec("UPDATE "+table+" SET tenant_id = 'green'").Error, "CHECK")
		require.NoError(t, db.Exec("DELETE FROM "+table+" WHERE tenant_id = 'green'").Error)
		require.NoError(t, db.Raw("SELECT count(*) FROM "+table).Row().Scan(&rows))
		require.EqualValues(t, 1, rows)
	}
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"testing"

	devicestate "github.com/devicechain-io/dc-device-state/model"
	notifications "github.com/devicechain-io/dc-notification-management/schema"
	"github.com/stretchr/testify/require"
)

func TestDeviceStateColumnBridgeBackfillAndReplay(t *testing.T) {
	tx := prevReleaseConn(t).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec(`DROP TRIGGER sync_inactivity_alarm_time ON "device-state".device_states`).Error)
	require.NoError(t, tx.Exec(`DROP TRIGGER sync_inactivity_alarm_time_insert ON "device-state".device_states`).Error)
	// Straddle a backfill batch boundary and include both a real timestamp and NULL.
	require.NoError(t, tx.Exec(`INSERT INTO "device-state".device_states
		(tenant_id, device_token, inactivity_alarm_time, inactivity_alarm_time_v2)
		SELECT 'device-state-bridge', n::text,
			CASE WHEN n <= 1001 THEN '2026-12-10 12:00:00Z'::timestamptz END,
			CASE WHEN n > 1001 THEN '2026-12-10 11:00:00Z'::timestamptz END
		FROM generate_series(1, 1002) n`).Error)
	migration := devicestate.NewInactivityAlarmTimeSyncSchema()
	require.NoError(t, migration.Migrate(tx))

	var atTime, cleared int
	require.NoError(t, tx.Raw(`SELECT
		count(*) FILTER (WHERE inactivity_alarm_time_v2 = '2026-12-10 12:00:00Z'),
		count(*) FILTER (WHERE inactivity_alarm_time_v2 IS NULL)
		FROM "device-state".device_states WHERE tenant_id = 'device-state-bridge'`).Row().Scan(&atTime, &cleared))
	require.Equal(t, 1001, atTime)
	require.Equal(t, 1, cleared)

	require.NoError(t, migration.Migrate(tx))
	// Replay the remainder of the chain before exercising the overlapping writers.
	// The vertical accuracy change is left out: it opens its own transaction to bound its lock
	// wait, and it touches only latest_locations, which these writers do not use.
	accuracy := devicestate.NewLocationVerticalAccuracySchema().ID
	for _, next := range devicestate.Migrations {
		if next.ID > migration.ID && next.ID != accuracy {
			require.NoError(t, next.Migrate(tx))
		}
	}

	// The v1.15 and v1.16 conflict arms each name only their own column.
	require.NoError(t, tx.Exec(`INSERT INTO "device-state".device_states (tenant_id, device_token, inactivity_alarm_time)
		VALUES ('device-state-bridge', '1', '2026-12-10 13:00:00Z')
		ON CONFLICT (tenant_id, device_token) DO UPDATE SET inactivity_alarm_time = excluded.inactivity_alarm_time`).Error)
	var oldVisible bool
	require.NoError(t, tx.Raw(`SELECT inactivity_alarm_time_v2 = '2026-12-10 13:00:00Z' FROM "device-state".device_states
		WHERE tenant_id = 'device-state-bridge' AND device_token = '1'`).Row().Scan(&oldVisible))
	require.True(t, oldVisible)

	require.NoError(t, tx.Exec(`INSERT INTO "device-state".device_states (tenant_id, device_token, inactivity_alarm_time_v2)
		VALUES ('device-state-bridge', '1', NULL), ('device-state-bridge', 'new', '2026-12-10 14:00:00Z')
		ON CONFLICT (tenant_id, device_token) DO UPDATE SET inactivity_alarm_time_v2 = excluded.inactivity_alarm_time_v2`).Error)
	var clearVisible, insertVisible bool
	require.NoError(t, tx.Raw(`SELECT
		bool_and(inactivity_alarm_time IS NULL) FILTER (WHERE device_token = '1'),
		bool_and(inactivity_alarm_time = '2026-12-10 14:00:00Z') FILTER (WHERE device_token = 'new')
		FROM "device-state".device_states WHERE tenant_id = 'device-state-bridge'`).Row().Scan(&clearVisible, &insertVisible))
	require.True(t, clearVisible)
	require.True(t, insertVisible)
}

func TestNotificationPolicyColumnBridgeBackfillAndReplay(t *testing.T) {
	tx := prevReleaseConn(t).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec(`DROP TRIGGER sync_policy_device_type_token ON "notification-management".notification_policies`).Error)
	require.NoError(t, tx.Exec(`INSERT INTO "notification-management".notification_policies
		(tenant_id, token, device_type_token, device_type_token_v2) VALUES
		('policy-bridge', 'null', NULL, 'stale'),
		('policy-bridge', 'blank', '', NULL),
		('policy-bridge', 'space', '  ', NULL),
		('policy-bridge', 'scope', 'thermostat', 'stale')`).Error)
	migration := notifications.NewPolicyScopeSyncSchema()
	for range 2 {
		require.NoError(t, migration.Migrate(tx))
	}
	var n int
	require.NoError(t, tx.Raw(`SELECT count(*) FROM "notification-management".notification_policies
		WHERE tenant_id = 'policy-bridge' AND device_type_token_v2 IS NOT DISTINCT FROM device_type_token`).Row().Scan(&n))
	require.Equal(t, 4, n)
}

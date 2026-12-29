// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestSharedReservationIndex(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, IntentExecutionsSchema.Migrate(db))
	require.NoError(t, OutcomeOffersSchema.Migrate(db))
	const spec = `{"target":{"groupToken":"g","groupVersion":1},"class":"OPTIMIZATION","point":{"configKey":"heat"},
		"value":{"valueType":"LONG","value":"21"},"ceiling":{"maxDevices":1},
		"reconcile":{"minIntervalSeconds":300,"maxLinesPerReconcile":1,"maxActuationsPerDevicePerDay":2}}`
	for i, token := range []string{"a", "b", ""} {
		id := uint(i + 1)
		if token != "" {
			require.NoError(t, db.Create(&intentPermit{ID: id, TenantId: "one", Spec: spec, ApprovalDigest: token, IntentToken: token}).Error)
		}
		require.NoError(t, db.Create(&intentPermitDevice{TenantId: "one", PermitId: int64(id), Incarnation: 7, DeviceId: 7}).Error)
	}
	for range 2 {
		require.NoError(t, OutcomePermitsSchema.Migrate(db))
		var keys []string
		require.NoError(t, db.Raw("SELECT COALESCE(config_key,'') FROM intent_permit_devices ORDER BY permit_id").Scan(&keys).Error)
		require.Equal(t, []string{"heat", "", ""}, keys)
	}
	require.Error(t, db.Exec("INSERT INTO intent_permit_devices (tenant_id,permit_id,device_id,incarnation,token,config_key) VALUES ('one',4,7,7,'room','heat')").Error)
}

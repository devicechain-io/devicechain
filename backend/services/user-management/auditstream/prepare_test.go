// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestAuditPrepareRequiresExplicitOptIn(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	for _, value := range []string{"", "false", "yes"} {
		t.Setenv("DC_AUDIT_STREAM_PREVIEW", value)
		err := Prepare(t.Context(), &rdb.RdbManager{Database: db})
		if value == "yes" {
			require.ErrorContains(t, err, "must be true or false")
		} else {
			require.NoError(t, err)
		}
		worker, pool, err := (Manager{DB: db}).OpenWorker()
		require.NoError(t, err)
		require.Nil(t, worker)
		require.Nil(t, pool)
		require.False(t, db.Migrator().HasTable("audit_stream_state"))
		require.False(t, db.Migrator().HasTable("audit_stream_pending"))
	}
}

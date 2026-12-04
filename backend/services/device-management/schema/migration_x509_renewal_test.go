// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
)

// The admission migration alters the table the renewal migration creates, so it must run
// after it. That is the property; their position in the chain is not, because later
// migrations self-register after them.
func TestX509RenewalMigrationsAreRegisteredInOrder(t *testing.T) {
	indexOf := func(id string) int {
		for i, migration := range Migrations {
			if migration.ID == id {
				return i
			}
		}
		return -1
	}
	renewal := indexOf(NewX509RenewalSchema().ID)
	admission := indexOf(NewX509RenewalAdmissionSchema().ID)
	require.GreaterOrEqual(t, renewal, 0, "the renewal migration is registered")
	require.GreaterOrEqual(t, admission, 0, "the renewal admission migration is registered")
	require.Less(t, renewal, admission, "the admission migration runs after the renewal migration it alters")
	seen := map[string]bool{}
	for _, migration := range Migrations {
		require.False(t, seen[migration.ID], "migration %s is registered twice", migration.ID)
		seen[migration.ID] = true
	}
}

func TestX509RenewalAdmissionMigrationAppliesAndReplays(t *testing.T) {
	db := putest.NewSQLiteDB(t)
	require.NoError(t, db.Exec("CREATE TABLE device_credentials (enabled bool, certificate_renewal_pending bool DEFAULT false)").Error)
	require.NoError(t, db.Exec("CREATE TABLE pending_certificate_retirement_kicks (origin bigint PRIMARY KEY)").Error)
	require.NoError(t, db.Exec("INSERT INTO device_credentials (enabled, certificate_renewal_pending) VALUES (true, true), (true, false)").Error)
	for range 2 {
		require.NoError(t, NewX509RenewalAdmissionSchema().Migrate(db))
	}
	require.NoError(t, db.Exec("INSERT INTO pending_certificate_retirement_kicks (origin) VALUES (1)").Error)
	var row pendingCertificateRetirementKick
	require.NoError(t, db.Raw("SELECT credential_id, server_id, connection_id FROM pending_certificate_retirement_kicks").Scan(&row).Error)
	require.Equal(t, pendingCertificateRetirementKick{}, row)
	var enabledCount int64
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM device_credentials WHERE enabled").Scan(&enabledCount).Error)
	require.EqualValues(t, 1, enabledCount)
}

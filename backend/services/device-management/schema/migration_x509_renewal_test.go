// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
)

func TestX509RenewalMigrationEndsChain(t *testing.T) {
	last := Migrations[len(Migrations)-1]
	previous := Migrations[len(Migrations)-2]
	require.Equal(t, NewX509RenewalAdmissionSchema().ID, last.ID)
	require.Equal(t, NewX509RenewalSchema().ID, previous.ID)
	require.Equal(t, NewControlClaimsSchema().ID, Migrations[len(Migrations)-3].ID)
	require.Less(t, previous.ID, last.ID)
	for _, migration := range Migrations[:len(Migrations)-1] {
		require.NotEqual(t, last.ID, migration.ID)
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

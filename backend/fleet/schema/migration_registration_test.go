// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRegistrationUniqueActiveEnrollment(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	require.NoError(t, err)
	require.NoError(t, db.Exec("CREATE TABLE provider_clusters(id text PRIMARY KEY, registered_enrollment_uid text)").Error)
	require.NoError(t, db.Exec("INSERT INTO provider_clusters VALUES ('east','one'),('west','one')").Error)
	for _, step := range Migrations {
		if step.ID == "20270701000002" {
			require.NoError(t, step.Migrate(db))
		}
	}
	require.NoError(t, db.Exec("UPDATE provider_clusters SET registration_state = 'active' WHERE id = 'east'").Error)
	require.Error(t, db.Exec("UPDATE provider_clusters SET registration_state = 'active' WHERE id = 'west'").Error)
}

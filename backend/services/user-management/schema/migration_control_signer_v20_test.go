// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestControlSignerRegistryConstraints(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	migration := NewControlSignerV20()
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))

	insert := "INSERT INTO iam_control_activation_signing_keys (key_id, public_key, active) VALUES (?, zeroblob(32), TRUE)"
	require.NoError(t, db.Exec(insert, strings.Repeat("a", 64)).Error)
	require.ErrorContains(t, db.Exec(insert, strings.Repeat("b", 64)).Error, "UNIQUE")
	require.NoError(t, db.Exec("UPDATE iam_control_activation_signing_keys SET active = FALSE").Error)
	require.NoError(t, db.Exec(insert, strings.Repeat("b", 64)).Error)
	require.ErrorContains(t, db.Exec("DELETE FROM iam_control_activation_signing_keys WHERE NOT active").Error,
		"activation verification keys are retained")
	require.ErrorContains(t, db.Exec("UPDATE iam_control_activation_signing_keys SET public_key = zeroblob(32) WHERE NOT active").Error,
		"activation verification keys are retained")
}

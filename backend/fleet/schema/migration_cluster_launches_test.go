// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLaunchMigration(t *testing.T) {
	var found bool
	for _, m := range Migrations {
		if m.ID == "20270320010000" {
			found = true
		}
	}
	require.True(t, found, "missing cluster launch migration")
}

// Keep the active set and the replay guards visible even in the untagged gate.
// The fleetpg tests also race real inserts and rerun the migration with data.
func TestLaunchIndexes(t *testing.T) {
	const holding = " WHERE state IN ('REQUESTED','UNKNOWN','SUCCEEDED')"
	want := map[string]string{
		"uix_provider_cluster_launches_target": "(cluster_uid)" + holding,
		"uix_provider_cluster_launches_cloud":  "(cloud, cloud_project, location, cloud_name)" + holding,
	}
	for _, ddl := range launchStatements {
		sql := strings.Join(strings.Fields(ddl), " ")
		for name, on := range want {
			if strings.Contains(sql, name) {
				require.Equal(t, "CREATE UNIQUE INDEX IF NOT EXISTS "+name+" ON provider_cluster_launches "+on, sql)
				delete(want, name)
			}
		}
		require.Regexp(t, "^CREATE (OR REPLACE |(UNIQUE )?INDEX IF NOT EXISTS )", sql)
	}
	require.Empty(t, want)
}

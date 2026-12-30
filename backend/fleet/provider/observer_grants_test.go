// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// Provisioning and verification share one manifest. Pin the contract independently
// so broadening it cannot make both sides agree on an unsafe login.
func TestObserverColumnGrants(t *testing.T) {
	const s, i, u = rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate
	want := map[string]map[rdb.Priv][]string{
		"provider_clusters": {
			s: {"id", "project_id", "registered_enrollment_uid", "checked_at", "registration_state", "registration_generation"},
			u: {"current_enrollment_uid", "enrollment_verified", "connected", "checked_at", "executor"},
		},
		"provider_instances": {
			s: {"project_id", "cluster_id", "enrollment_uid", "instance_uid", "deleting", "generation", "observed_at", "spec", "status"},
			i: {"id", "project_id", "cluster_id", "enrollment_uid", "instance_name", "instance_uid", "deleting", "generation", "observed_at", "spec", "status"},
			u: {"deleting", "generation", "observed_at", "spec", "status"},
		},
	}
	grants := ObserverGrants()
	require.Len(t, grants, 3)
	for _, g := range grants {
		require.False(t, g.Sequences)
		if g.Table == rdb.MigrationTableName("fleet") {
			require.Equal(t, []rdb.Priv{s}, g.Privs)
			require.Empty(t, g.Columns)
			continue
		}
		require.Empty(t, g.Privs)
		require.Contains(t, want, g.Table)
		require.Len(t, g.Columns, len(want[g.Table]))
		for priv, columns := range want[g.Table] {
			require.ElementsMatch(t, columns, g.Columns[priv], "%s %s", g.Table, priv)
		}
		delete(want, g.Table)
	}
	require.Empty(t, want)
}

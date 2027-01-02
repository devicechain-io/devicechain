// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// TestFleetPGUpgradeFromV20 replays the released manifest. Keep this snapshot frozen.
func RuntimeGrantsV20() []rdb.Grant {
	const s, i, u, d = rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate, rdb.PrivDelete
	return []rdb.Grant{
		{Table: rdb.MigrationTableName("fleet"), Privs: []rdb.Priv{s}},
		{Table: rdb.FenceTable, Privs: []rdb.Priv{s}},
		{Table: "audit_events", Privs: []rdb.Priv{s, i}, Sequences: true},
		{Table: "provider_project_grants", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"adoption_lock"}}},
		{Table: "provider_browser_states", Privs: []rdb.Priv{s, i, u, d}},
		{Table: "provider_clusters", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"adoption_lock"}}},
		{Table: "provider_instances", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"adopted"}}},
		{Table: "provider_adoption_keys", Privs: []rdb.Priv{s}},
		{Table: "provider_adoption_plans", Privs: []rdb.Priv{s, d}, Columns: map[rdb.Priv][]string{i: {"digest", "project_id", "cluster_id", "instance_id", "actor_incarnation", "expires_at"}, u: {"consumed_at"}}},
		{Table: "provider_adoptions", Columns: map[rdb.Priv][]string{i: {"plan_digest", "project_id", "cluster_id", "enrollment_uid", "instance_id", "instance_name", "instance_uid", "generation", "actor_issuer", "actor_subject", "actor_incarnation", "actor_sid", "accepted_at"}}},
	}
}

func TestRuntimeGrantsV20IsTheReleasedManifest(t *testing.T) {
	require.Equal(t, "1a11afc16617fbf0e7683061c9c1b071baccaf57ec318f5224c687b5e1795209", rdb.ManifestDigest(RuntimeGrantsV20()))
}

func TestRuntimeGrantsV22IsTheReleasedManifest(t *testing.T) {
	require.Equal(t, "149d6cb162d0b0bafe861c8cb9c7ae47a2d8afedde5ef2d7b0417cdb3aedf9bb", rdb.ManifestDigest(RuntimeGrantsV22()))
}

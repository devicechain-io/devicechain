// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"reflect"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/providerdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/release"
)

// The ledger decision behind upgradeContract, judged against a fake catalog:
// matches reports whether the snapshot holds exactly that chain and grants.
func TestProviderUpgradeLedger(t *testing.T) {
	ids := func(ids ...string) []*gormigrate.Migration {
		var out []*gormigrate.Migration
		for _, id := range ids {
			out = append(out, &gormigrate.Migration{ID: id})
		}
		return out
	}
	oldGrants := []rdb.Grant{{Table: "old"}}
	newGrants := []rdb.Grant{{Table: "new"}}
	target := &rdb.RdbManager{Migrations: ids("a", "b", "c"), RuntimeGrants: newGrants}
	// holds describes the live database: its exact ledger and grant manifest.
	holds := func(ledger []string, grants []rdb.Grant) func(*rdb.RdbManager) bool {
		return func(m *rdb.RdbManager) bool {
			var got []string
			for _, s := range m.Migrations {
				got = append(got, s.ID)
			}
			return slices.Equal(got, ledger) && reflect.DeepEqual(m.RuntimeGrants, grants)
		}
	}
	rollout := func(sourceTag string, op providerOperation, schema providerUpgradeSchema) *providerRollout {
		r := &providerRollout{last: &release.Release{Version: 4}, sourceRevisionNumber: 4, upgradeSchemas: [2]providerUpgradeSchema{schema, schema}}
		r.img.operator.Tag = "v2.1.0"
		r.source = &providerRollout{}
		r.source.img.operator.Tag = sourceTag
		r.fence = &providerInstallFence{lifecycle: &providerLifecycle{state: providerReceipt{Operation: op}}}
		return r
	}
	fresh := providerOperation{Kind: "install", Phase: completedPhase}
	pair := providerUpgradeSchema{added: []string{"c"}, grants: oldGrants}

	for _, c := range []struct {
		name   string
		r      *providerRollout
		live   func(*rdb.RdbManager) bool
		ready  bool
		refuse bool
	}{
		{"exactly the target", rollout("v2.0.0", fresh, pair), holds([]string{"a", "b", "c"}, newGrants), true, false},
		{"exactly the qualified source", rollout("v2.0.0", fresh, pair), holds([]string{"a", "b"}, oldGrants), false, false},
		{"source ledger with target grants", rollout("v2.0.0", fresh, pair), holds([]string{"a", "b"}, newGrants), false, true},
		{"a hole in the source ledger", rollout("v2.0.0", fresh, pair), holds([]string{"a"}, oldGrants), false, true},
		{"an extra unknown migration", rollout("v2.0.0", fresh, pair), holds([]string{"a", "b", "c", "d"}, newGrants), false, true},
		{"same release never migrates", rollout("v2.1.0", fresh, pair), holds([]string{"a", "b"}, oldGrants), false, true},
		{"pair names an ID the target lacks", rollout("v2.0.0", fresh, providerUpgradeSchema{added: []string{"z"}}), holds([]string{"a", "b"}, newGrants), false, true},
		{"already recorded as migrated", rollout("v2.0.0", providerOperation{Kind: "upgrade", Phase: "private", Upgrade: &providerUpgradeReceipt{Migrated: 2}}, pair), holds([]string{"a", "b"}, oldGrants), false, true},
		{"in-progress receipt without an upgrade record", rollout("v2.0.0", providerOperation{Kind: "upgrade", Phase: "private"}, pair), holds([]string{"a", "b"}, oldGrants), false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ready, err := c.r.upgradeLedger(target, 0, c.live)
			if c.refuse {
				require.ErrorIs(t, err, errProviderDB)
				require.False(t, ready)
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.ready, ready)
		})
	}

	t.Run("source revision no longer current", func(t *testing.T) {
		r := rollout("v2.0.0", fresh, pair)
		r.last.Version = 5
		_, err := r.upgradeLedger(target, 0, holds([]string{"a", "b"}, oldGrants))
		require.ErrorIs(t, err, errProviderDB)
	})
}

// What v2.0 left in each database, by its last migration and their number: a migration added
// since and not recorded would refuse every upgrade from v2.0.
func TestProviderSchemasFromV20(t *testing.T) {
	for i, c := range []struct {
		area  string
		last  string
		count int
	}{{providerdb.Area, "20270406000000", 51}, {"fleet", "20270407000001", 10}} {
		m := (&providerConnection{area: c.area}).migrationManager(providerSecrets{})
		var ids []string
		for _, step := range m.Migrations {
			if !slices.Contains(providerSchemasFromV20[i].added, step.ID) {
				ids = append(ids, step.ID)
			}
		}
		require.Len(t, ids, c.count, c.area)
		require.Equal(t, c.last, ids[len(ids)-1], c.area)
		require.Len(t, m.Migrations, c.count+len(providerSchemasFromV20[i].added), c.area)
	}
}

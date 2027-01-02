// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"reflect"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-fleet/provider"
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

	// v2.2.0 holds the target's chain, including the provider-only identity tail, without what
	// was added since. Exactly that ledger may migrate; a hole in it must fail before any owner
	// migration, and a new migration that is not recorded fails the count.
	t.Run("v2.2.0", func(t *testing.T) {
		pair, err := qualifiedProviderPairs.source("v2.2.0", providerImages{operator: fleetImage{Tag: "v2.3.0"}})
		require.NoError(t, err)
		for i, c := range []struct {
			area  string
			count int
			tail  []string
		}{{providerdb.Area, 53, []string{"20270601000151", "20270601000201", "20270406000000"}},
			{"fleet", 14, []string{"20270601000101", "20270601000102", "20270601000103", "20270601000111"}}} {
			m := (&providerConnection{area: c.area}).migrationManager(providerSecrets{})
			added := pair.schemas[i].added
			var all, ids []string
			for _, step := range m.Migrations {
				all = append(all, step.ID)
				if !slices.Contains(added, step.ID) {
					ids = append(ids, step.ID)
				}
			}
			require.Len(t, all, len(ids)+len(added), "%s: a recorded migration is not in the chain", c.area)
			require.Len(t, ids, c.count, c.area)
			require.Equal(t, c.tail, ids[len(ids)-len(c.tail):], c.area)
			r := rollout("v2.2.0", fresh, pair.schemas[i])
			r.img.operator.Tag = "v2.3.0"
			ready, err := r.upgradeLedger(m, i, holds(all, m.RuntimeGrants))
			require.NoError(t, err)
			require.True(t, ready)
			grants := pair.schemas[i].grants
			if grants == nil {
				grants = m.RuntimeGrants
			}
			if c.area == "fleet" {
				require.Equal(t, provider.RuntimeGrantsV22(), grants, "a changed grant is not recorded")
			}
			ready, err = r.upgradeLedger(m, i, holds(ids, grants))
			require.NoError(t, err)
			require.Equal(t, len(added) == 0, ready, "%s: the v2.2.0 ledger", c.area)
			for j, id := range ids {
				incomplete := slices.Delete(slices.Clone(ids), j, j+1)
				ready, err := r.upgradeLedger(m, i, holds(incomplete, grants))
				require.ErrorIs(t, err, errProviderDB, "%s missing %s", c.area, id)
				require.False(t, ready)
			}
		}
	})
}

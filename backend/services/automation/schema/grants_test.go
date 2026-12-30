// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
)

// The manifest names exactly the tables the chain creates: the three core/rdb creates in every
// area schema, the three the intents migration adds and the two the reconciler migration adds, in
// both directions. The control adds a table the chain could create: it is reported ungranted, and a
// grant for a table that does not exist is reported unknown.
func TestTheManifestCoversTheChainExactly(t *testing.T) {
	chain := []string{rdb.MigrationTableName(Area), "audit_events", rdb.FenceTable,
		"intents", "intent_versions", "intent_events", "intent_runtime", "intent_evaluation_events", "intent_prune_queue",
		"outcome_runtime", "outcome_versions", "outcome_decisions", "outcome_approvals",
		"intent_configuration_counts", "intent_actuation_policies", "intent_promotions", "intent_authorship", "agent_proposals", "intent_plans"}
	ungranted, unknown := ManifestCoverage(chain, RuntimeGrants)
	require.Empty(t, ungranted)
	require.Empty(t, unknown)

	ungranted, _ = ManifestCoverage(append(slices.Clone(chain), "intent_later"), RuntimeGrants)
	require.Equal(t, []string{"intent_later"}, ungranted, "control: a table with no grant is reported")
	_, unknown = ManifestCoverage(chain[:len(chain)-1], RuntimeGrants)
	require.Equal(t, []string{"intent_plans"}, unknown, "control: a grant naming no table is reported")
}

// Every grant is a row privilege on a table of the area's own schema. DELETE is granted on the
// runtime and retained evidence tables alone (the runtime row's own lifecycle and the prune pass); nothing else
// a serving pod does removes a row. UPDATE is granted on intents and intent_runtime as whole rows,
// never on intent_plans, and on intent_events only for its note columns
// (TestTheManifestKeepsTheJournalsAppendOnly pins those). The migration table is read-only to the
// runtime role, so it cannot forge an applied chain.
func TestTheManifestGrantsOnlyWhatServingNeeds(t *testing.T) {
	for _, g := range RuntimeGrants {
		for _, p := range g.Privs {
			if p == rdb.PrivDelete {
				require.Containsf(t, []string{"intent_runtime", "intent_plans", "intent_evaluation_events", "outcome_decisions"}, g.Table, "%s: only runtime and retained evidence are deleted", g.Table)
			}
			if p == rdb.PrivUpdate {
				require.Containsf(t, []string{"intents", "outcome_runtime", "intent_runtime", "intent_prune_queue", "intent_configuration_counts", "intent_actuation_policies", "agent_proposals"}, g.Table, "%s: only these are updated as a whole row", g.Table)
			}
		}
		if g.Table != "intent_events" && g.Table != "intent_promotions" && g.Table != "intent_authorship" && g.Table != "outcome_approvals" {
			require.Empty(t, g.Columns, g.Table)
		}
		if g.Table == "intent_authorship" {
			require.Equal(t, map[rdb.Priv][]string{rdb.PrivUpdate: {"draft_authors"}}, g.Columns)
		}
		if g.Table == "intent_promotions" || g.Table == "outcome_approvals" {
			require.Equal(t, map[rdb.Priv][]string{rdb.PrivUpdate: {"reviews", "revoked_at", "revoked_by"}}, g.Columns)
		}
		if g.Table == rdb.MigrationTableName(Area) {
			require.Equal(t, []rdb.Priv{rdb.PrivSelect}, g.Privs, "the runtime role must not write the migration table")
		}
	}
	require.Equal(t, "automation", Area)
}

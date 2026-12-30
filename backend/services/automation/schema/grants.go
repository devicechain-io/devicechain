// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/rdb"
)

// Area is the functional area this chain belongs to; its schema and migration table are named
// after it.
const Area = "automation"

// RuntimeGrants is the manifest of what the automation area's serving role may do, table by table
// (ADR-086 §5). The serving pods sign in as that role and start verify-only: they check the catalog
// against this manifest and refuse to serve on anything more. The migration Job (`automation
// migrate`, as the instance's own login) applies it after the chain.
//
// What every verify-only area needs:
//   - automation_migrations: SELECT, to see the chain is applied;
//   - audit_events: INSERT and SELECT with its sequence, for the audit journal (the INSERT returns
//     its key, which reads the row);
//   - purged_tenants: SELECT, for the erasure fence every tenant-scoped write reads.
//
// And the intent tables the intents migration adds:
//   - intents: SELECT, INSERT, UPDATE. There is no DELETE: no mutation deletes an intent, and a
//     retired one keeps its token for good.
//   - intent_versions: SELECT, INSERT. Append-only by privilege, not only by convention.
//   - intent_events: SELECT, INSERT, and UPDATE of note and note_redacted_at only, so a note can
//     be redacted while the event itself stays immutable.
//
// And the reconciler's two tables, which the reconciler migration adds:
//   - intent_runtime: SELECT, INSERT, UPDATE, DELETE. It is mutable bookkeeping, one row per
//     intent, and is the only place a claim lives.
//   - intent_plans: SELECT, INSERT, DELETE. Evidence is append-only: there is NO UPDATE, by
//     privilege, so a recorded plan cannot be rewritten. DELETE is the prune pass's alone.
//
// 🔴 IT GRANTS NO ROUTINE. A verify-only start refuses an executable SECURITY DEFINER routine and the
// migration Job withdraws PUBLIC EXECUTE in the schema, so a call from a serving pod into a
// function of the area's schema fails loudly. The lifecycle trigger runs as its invoker and
// changes only the row already being written. The evaluation journal permits inserts and
// retention deletes. The prune queue carries mutable scheduling and coverage bookkeeping.
//
// A table with no entry gets no grant, so the area fails loudly on first use rather than running
// over-privileged; every migration that adds a table extends this in the same change.
//
// 🔴 CHANGING AN EXISTING TABLE'S GRANTS TAKES TWO RELEASES. The migration job of a newer release
// re-grants while older pods are still running against the same tables, so a release may add a
// table with its grants, never narrow or widen the grants of one an older pod already uses.
var RuntimeGrants = []rdb.Grant{
	{Table: rdb.MigrationTableName(Area), Privs: []rdb.Priv{rdb.PrivSelect}},
	{Table: "audit_events", Privs: []rdb.Priv{rdb.PrivInsert, rdb.PrivSelect}, Sequences: true},
	{Table: rdb.FenceTable, Privs: []rdb.Priv{rdb.PrivSelect}},
	{Table: "intents", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate}, Sequences: true},
	{Table: "intent_versions", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert}, Sequences: true},
	{Table: "intent_events", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert},
		Columns: map[rdb.Priv][]string{rdb.PrivUpdate: {"note", "note_redacted_at"}}, Sequences: true},
	{Table: "intent_runtime", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate, rdb.PrivDelete}},
	{Table: "intent_plans", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivDelete}, Sequences: true},
	{Table: "intent_evaluation_events", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivDelete}, Sequences: true},
	{Table: "intent_prune_queue", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate}},
	{Table: "intent_configuration_counts", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate}},
	{Table: "intent_actuation_policies", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate}},
	// The draft is mutable. The published author set is insert-only.
	{Table: "intent_authorship", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert},
		Columns: map[rdb.Priv][]string{rdb.PrivUpdate: {"draft_authors"}}},
	{Table: "outcome_runtime", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate}},
	{Table: "outcome_versions", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert}},
	{Table: "outcome_decisions", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivDelete}},
	{Table: "outcome_approvals", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert},
		Columns: map[rdb.Priv][]string{rdb.PrivUpdate: {"reviews", "revoked_at", "revoked_by"}}},
	{Table: "intent_promotions", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert},
		Columns: map[rdb.Priv][]string{rdb.PrivUpdate: {"reviews", "revoked_at", "revoked_by"}}},
	// The ledger of what AI agents asked for. A proposal ends in a terminal state and is not deleted.
	{Table: "agent_proposals", Privs: []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate}, Sequences: true},
}

// ManifestCoverage compares the area schema's tables with the manifest in both directions: the
// tables no grant names, and the grants that name no table. rdb's own startup check refuses only
// the second, so a table the chain adds and the manifest forgets would otherwise pass every check
// and fail at its first use.
func ManifestCoverage(tables []string, manifest []rdb.Grant) (ungranted, unknown []string) {
	inCatalog := map[string]bool{}
	for _, t := range tables {
		inCatalog[t] = true
	}
	granted := map[string]bool{}
	for _, g := range manifest {
		granted[g.Table] = true
		if !inCatalog[g.Table] {
			unknown = append(unknown, g.Table)
		}
	}
	for _, t := range tables {
		if !granted[t] {
			ungranted = append(ungranted, t)
		}
	}
	return ungranted, unknown
}

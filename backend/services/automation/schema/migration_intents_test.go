// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var intentTables = []string{"intents", "intent_versions", "intent_events"}

func indexExists(t *testing.T, db *gorm.DB, name string) bool {
	t.Helper()
	var n int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM sqlite_master WHERE type='index' AND name = ?`, name).Scan(&n).Error)
	return n == 1
}

const insertIntent = `INSERT INTO intents (created_at, updated_at, tenant_id, token, name, owner, lifecycle)
 VALUES (CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, '%s', '%s', 'n', 'u', '%s')`

func TestTheIntentsMigrationCreatesItsTablesAndReplays(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	m := NewIntentsSchema()
	require.NoError(t, m.Migrate(db))
	for _, table := range intentTables {
		require.True(t, db.Migrator().HasTable(table), table)
	}
	for _, ix := range intentIndexes {
		require.True(t, indexExists(t, db, ix.Name), ix.Name)
	}
	require.NoError(t, db.Exec(fmt.Sprintf(insertIntent, "acme", "i1", "DRAFT")).Error)
	// Twice more over a populated database: nothing changes and nothing is lost.
	for range 2 {
		require.NoError(t, m.Migrate(db))
	}
	var n int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM intents`).Scan(&n).Error)
	require.Equal(t, int64(1), n)
}

// Migrations run without a transaction and replay from the top, so a failure after any statement
// must leave a state the replay completes: drop each index in turn, then each table, and re-run.
func TestTheIntentsMigrationRecoversFromEveryPartialFailure(t *testing.T) {
	for _, ix := range intentIndexes {
		t.Run(ix.Name, func(t *testing.T) {
			db := sqlitetest.OpenMemory(t, nil)
			m := NewIntentsSchema()
			require.NoError(t, m.Migrate(db))
			require.NoError(t, db.Exec(fmt.Sprintf(`DROP INDEX "%s"`, ix.Name)).Error)
			require.NoError(t, m.Migrate(db))
			require.True(t, indexExists(t, db, ix.Name), "the replay did not rebuild %s", ix.Name)
		})
	}
	for _, table := range intentTables {
		t.Run("missing "+table, func(t *testing.T) {
			db := sqlitetest.OpenMemory(t, nil)
			m := NewIntentsSchema()
			require.NoError(t, m.Migrate(db))
			require.NoError(t, db.Exec(`DROP TABLE "`+table+`"`).Error)
			require.NoError(t, m.Migrate(db))
			require.True(t, db.Migrator().HasTable(table))
			for _, ix := range intentIndexes {
				require.True(t, indexExists(t, db, ix.Name), ix.Name)
			}
		})
	}
}

// The CHECK holds the whole lifecycle vocabulary, ACTIVE included, and nothing else.
func TestTheLifecycleCheckHoldsTheVocabulary(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewIntentsSchema().Migrate(db))
	for i, l := range []string{"DRAFT", "SHADOW", "ACTIVE", "SUSPENDED", "RETIRED"} {
		require.NoError(t, db.Exec(fmt.Sprintf(insertIntent, "acme", fmt.Sprint("ok", i), l)).Error, l)
	}
	require.Error(t, db.Exec(fmt.Sprintf(insertIntent, "acme", "bad", "PAUSED")).Error)
}

// A token is unique among a tenant's live intents, and only there.
func TestTheTokenIsUniquePerTenant(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, NewIntentsSchema().Migrate(db))
	require.NoError(t, db.Exec(fmt.Sprintf(insertIntent, "acme", "i1", "RETIRED")).Error)
	require.Error(t, db.Exec(fmt.Sprintf(insertIntent, "acme", "i1", "DRAFT")).Error,
		"a retired intent keeps its token")
	require.NoError(t, db.Exec(fmt.Sprintf(insertIntent, "globex", "i1", "DRAFT")).Error)
}

func TestTheChainAppendsTheIntentsSchemaOnce(t *testing.T) {
	require.NoError(t, rdb.CheckMigrationIDs(Migrations))
	require.GreaterOrEqual(t, len(Migrations), 4)
	require.Equal(t, []string{BaselineID, IntentsSchemaID, IntentReconcileSchemaID}, []string{Migrations[0].ID, Migrations[1].ID, Migrations[2].ID})
	require.Equal(t, []string{ConfigurationCountsSchemaID, IntentPromotionSchemaID, AgentProposalsSchemaID, OutcomesSchemaID},
		[]string{Migrations[len(Migrations)-4].ID, Migrations[len(Migrations)-3].ID, Migrations[len(Migrations)-2].ID, Migrations[len(Migrations)-1].ID})
}

func TestTheManifestValidatesForTheArea(t *testing.T) {
	// The same shape check the migration job and a verify-only pod apply.
	require.NoError(t, rdb.ValidateManifest(Area, RuntimeGrants))
	tables := []string{rdb.MigrationTableName(Area), "audit_events", rdb.FenceTable, "intents", "intent_versions",
		"intent_events", "intent_runtime", "intent_plans", "intent_evaluation_events", "intent_prune_queue", "intent_configuration_counts",
		"outcome_runtime", "outcome_versions", "outcome_decisions", "outcome_approvals",
		"intent_actuation_policies", "intent_promotions", "intent_authorship", "agent_proposals"}
	ungranted, unknown := ManifestCoverage(tables, RuntimeGrants)
	require.Empty(t, ungranted)
	require.Empty(t, unknown)
}

// The negative controls of the validation above: the area's own manifest, broken one way at a
// time, must be refused, so the check that accepts RuntimeGrants is one that can say no.
func TestTheManifestValidationRefusesABrokenManifest(t *testing.T) {
	without := func(table string) []rdb.Grant {
		var out []rdb.Grant
		for _, g := range RuntimeGrants {
			if g.Table != table {
				out = append(out, g)
			}
		}
		require.Len(t, out, len(RuntimeGrants)-1, "%s is in the manifest", table)
		return out
	}
	with := func(extra rdb.Grant) []rdb.Grant {
		return append(append([]rdb.Grant{}, RuntimeGrants...), extra)
	}
	for name, manifest := range map[string][]rdb.Grant{
		"empty":                 nil,
		"no migration table":    without(rdb.MigrationTableName(Area)),
		"no audit journal":      without("audit_events"),
		"no erasure fence":      without(rdb.FenceTable),
		"intents twice":         with(rdb.Grant{Table: "intents", Privs: []rdb.Priv{rdb.PrivSelect}}),
		"a table with no priv":  with(rdb.Grant{Table: "intent_later"}),
		"a column delete":       with(rdb.Grant{Table: "intent_later", Columns: map[rdb.Priv][]string{rdb.PrivDelete: {"a"}}}),
		"update table and cols": with(rdb.Grant{Table: "intent_later", Privs: []rdb.Priv{rdb.PrivUpdate}, Columns: map[rdb.Priv][]string{rdb.PrivUpdate: {"a"}}}),
	} {
		t.Run(name, func(t *testing.T) {
			require.Error(t, rdb.ValidateManifest(Area, manifest))
		})
	}
	// Validated as another area, the manifest names the wrong migration table.
	require.Error(t, rdb.ValidateManifest("device-management", RuntimeGrants))
}

// The two controls of the coverage check: a table with no entry, and an entry naming no table.
func TestManifestCoverageSeesBothDirections(t *testing.T) {
	tables := []string{"intents", "intent_versions"}
	ungranted, unknown := ManifestCoverage(append(tables, "intent_plans"), []rdb.Grant{
		{Table: "intents"}, {Table: "intent_versions"}, {Table: "intent_runtime"},
	})
	require.Equal(t, []string{"intent_plans"}, ungranted)
	require.Equal(t, []string{"intent_runtime"}, unknown)
}

// The append-only tables are append-only by privilege: no UPDATE or DELETE on intent_versions or
// intent_events, an UPDATE of the note columns only on intent_events, and no UPDATE of any kind on
// intent_plans (evidence is never rewritten). DELETE exists on the reconciler's tables alone.
func TestTheManifestKeepsTheJournalsAppendOnly(t *testing.T) {
	byTable := map[string]rdb.Grant{}
	for _, g := range RuntimeGrants {
		byTable[g.Table] = g
		for _, p := range g.Privs {
			if p == rdb.PrivDelete {
				require.Contains(t, []string{"intent_runtime", "intent_plans", "intent_evaluation_events", "outcome_decisions"}, g.Table, "only runtime and retained evidence are deleted")
			}
		}
	}
	require.ElementsMatch(t, []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivDelete}, byTable["intent_plans"].Privs, "no UPDATE: a plan is never rewritten")
	require.Empty(t, byTable["intent_plans"].Columns)
	require.ElementsMatch(t, []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivDelete}, byTable["intent_evaluation_events"].Privs)
	require.Empty(t, byTable["intent_evaluation_events"].Columns)
	require.ElementsMatch(t, []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate, rdb.PrivDelete}, byTable["intent_runtime"].Privs)
	require.ElementsMatch(t, []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate}, byTable["outcome_runtime"].Privs)
	require.ElementsMatch(t, []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert}, byTable["outcome_versions"].Privs)
	require.ElementsMatch(t, []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert, rdb.PrivDelete}, byTable["outcome_decisions"].Privs)
	require.ElementsMatch(t, []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert}, byTable["outcome_approvals"].Privs)
	require.ElementsMatch(t, []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert}, byTable["intent_versions"].Privs)
	require.Empty(t, byTable["intent_versions"].Columns)
	require.ElementsMatch(t, []rdb.Priv{rdb.PrivSelect, rdb.PrivInsert}, byTable["intent_events"].Privs)
	require.Equal(t, map[rdb.Priv][]string{rdb.PrivUpdate: {"note", "note_redacted_at"}}, byTable["intent_events"].Columns)
}

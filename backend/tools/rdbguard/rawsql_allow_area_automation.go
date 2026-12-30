// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

var rawAllowAutomation = rawAreaAllowList{
	sql: []siteEntry{
		// --- candidates ---
		{
			Path: "backend/services/automation/model/api_tick.go", Func: "Api.intentTickCandidates", Count: 1,
			Why: "the reconciler's cross-tenant candidate read, under a system context declared in " +
				"core/test/systemcontext_repo_test.go: a row_number() OVER (PARTITION BY tenant_id) ranking " +
				"over intents LEFT JOIN intent_runtime that gorm cannot express. It selects only " +
				"(tenant_id, intent_id) and every table reference carries tenant_id in the join; it writes " +
				"nothing, and each acquire, renew and completion after it re-checks under that tenant's own context",
		},
		{
			Path: "backend/services/automation/model/api_tick.go", Func: "Api.intentPruneCandidates", Count: 1,
			Why: "the prune pass's cross-tenant candidate read, under a system context declared in " +
				"core/test/systemcontext_repo_test.go: a row_number() OVER (PARTITION BY tenant_id, intent_id) " +
				"ranking over intent_plans LEFT JOIN intent_runtime that gorm cannot express. It selects only " +
				"(tenant_id, intent_id), the join carries tenant_id, and it deletes nothing: every delete after " +
				"it is typed gorm under that tenant's own context with tenant_id in its predicate",
		},
		{
			Path: "backend/services/automation/model/api_tick.go", Func: "Api.indexedTickCandidates", Count: 2,
			Why: "the Postgres arm of the reconciler's cross-tenant candidate read (see intentTickCandidates), " +
				"under the same system context declared in core/test/systemcontext_repo_test.go: a due-index " +
				"sample over intent_runtime and intents (the runtime row's intent is looked up by id AND " +
				"tenant_id) that gorm cannot express, once to count the backlog and once to rank for tenant " +
				"fairness. Both select only counts and (tenant_id, intent_id) hints and write nothing; every " +
				"acquire after it re-checks under that tenant's own context",
		},
		{
			Path: "backend/services/automation/model/api_tick.go", Func: "Api.AcquireIntent", Count: 1,
			Why: "clears intents.epoch_due_at for the one intent being claimed, inside the claim transaction " +
				"under the tenant's own context: the statement binds tenant_id and the intent id explicitly, " +
				"and is Postgres-only because the column's due index exists only there",
		},
		{
			Path: "backend/services/automation/model/prune.go", Func: "schedulePrune", Count: 1,
			Why: "queues one intent for pruning inside a transaction under the tenant's own context: the " +
				"INSERT binds tenant_id, and its conflict update is guarded by the stored tenant_id equalling " +
				"the inserted one, so one tenant can never move another's queue row",
		},
		{
			Path: "backend/services/automation/model/prune.go", Func: "Api.PruneIntentPlans", Count: 1,
			Why: "reschedules the one intent's prune queue row after a batch, inside the tenant's own " +
				"transaction: the UPDATE binds both tenant_id and intent_id",
		},
		{
			Path: "backend/services/automation/model/prune.go", Func: "pruneEvaluationJournal", Count: 1,
			Why: "records the journal's new coverage floor on the one intent's prune queue row, inside the " +
				"tenant's own transaction: the UPDATE binds both tenant_id and intent_id",
		},
		{
			Path: "backend/services/automation/model/api_shadow_report.go", Func: "Api.readShadowReport", Count: 2,
			Why: "the shadow report's two bounded reads of the intent's lifecycle and evaluation journals, under " +
				"the tenant's own context. The SQL is assembled by reportEventsSQL from constant fragments only " +
				"(the two table names are literals, the predicate and order are literals at the two call " +
				"sites) and every table's branch carries tenant_id = ? AND intent_id = ? bound to the " +
				"caller's tenant and the intent just read under it, which is why the guard cannot read it statically",
		},
		{
			Path: "backend/services/automation/model/api_journal.go", Func: "Api.ReadJournal", Count: 1,
			Why: "the intent journal page: one keyset-ordered UNION ALL over intent_events and " +
				"intent_evaluation_events, which the model's query builder cannot express. The text is the " +
				"constant journalProjectionSQL plus the constant seek predicate and order (assembled by " +
				"concatenation, which is why the guard cannot read it), and BOTH branches carry " +
				"tenant_id = ? AND intent_id = ? bound to the caller's tenant and the intent just read under it",
		},
		{
			Path: "backend/services/automation/model/api_feed.go", Func: "readFeedPage", Count: 2,
			Why: "the intent events feed's tail-head probe and its page read, both over the same constant " +
				"journalProjectionSQL as ReadJournal plus constant fragments: both table branches bind " +
				"tenant_id = ? AND intent_id = ? to the tenant the intent was just read under, inside the " +
				"tenant's own read-only transaction",
		},
	},
	joins: []siteEntry{
		{
			Path: "backend/services/automation/model/outcome_list.go", Func: "Api.OutcomeIntents", Count: 1,
			Why: "joins a SUBQUERY that selects tenant_id with the review it finds, and the ON clause equates " +
				"review.tenant_id with outcome_versions.tenant_id; the reader cannot parse a subquery join, so it " +
				"fails closed here",
		},
	},
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

var rawAllowEventProcessing = rawAreaAllowList{
	sql: []siteEntry{
		{
			Path: "backend/services/event-processing/model/rule_stat_store.go", Func: "RuleStatStore.SweepStranded", Count: 1,
			Why: "the stranded rule-stat sweep's DELETE for ONE tenant: both the outer statement and its bounding " +
				"subquery repeat ruleStatStrandedPredicate, whose first clause binds rule_stats.tenant to the " +
				"tenant the call names (the context carries the same tenant), and its profile_actives subqueries " +
				"equate pp.tenant and pa.tenant with the row's own tenant. It deletes only that tenant's rows, and only derived " +
				"health counters. Raw because the anti-join and the re-checked bounded subquery have no gorm form.",
		},
	},
}

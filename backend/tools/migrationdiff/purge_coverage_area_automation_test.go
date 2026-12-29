// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var purgeCoverageAutomation = purgeCoverageArea{
	seeds: []seededLocation{
		{"automation.intents", `automation.intents`, "tenant_id = ?", 1},
		{"automation.intent_authorship", `automation.intent_authorship`, "tenant_id = ?", 2},
		{"automation.intent_versions", `automation.intent_versions`, "tenant_id = ?", 1},
		{"automation.intent_events", `automation.intent_events`, "tenant_id = ?", 1},
		{"automation.intent_runtime", `automation.intent_runtime`, "tenant_id = ?", 1},
		{"automation.intent_plans", `automation.intent_plans`, "tenant_id = ?", 1},
		{"automation.intent_evaluation_events", `automation.intent_evaluation_events`, "tenant_id = ?", 1},
		{"automation.intent_prune_queue", `automation.intent_prune_queue`, "tenant_id = ?", 1},
		{"automation.intent_configuration_counts", `automation.intent_configuration_counts`, "tenant_id = ?", 1},
		{"automation.intent_actuation_policies", `automation.intent_actuation_policies`, "tenant_id = ?", 1},
		{"automation.intent_promotions", `automation.intent_promotions`, "tenant_id = ?", 1},
		{"automation.agent_proposals", `automation.agent_proposals`, "tenant_id = ?", 1},
		{"automation.outcome_runtime", `automation.outcome_runtime`, "tenant_id = ?", 1},
		{"automation.outcome_versions", `automation.outcome_versions`, "tenant_id = ?", 1},
		{"automation.outcome_decisions", `automation.outcome_decisions`, "tenant_id = ?", 1},
		{"automation.outcome_approvals", `automation.outcome_approvals`, "tenant_id = ?", 1},
	},
	exemptions: map[string]string{
		"automation.audit_events":          sharedJournal,
		"automation.automation_migrations": migrationTable,
		"automation.purged_tenants":        purgeTombstone,
	},
}

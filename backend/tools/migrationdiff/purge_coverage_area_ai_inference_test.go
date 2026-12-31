// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var purgeCoverageAiInference = purgeCoverageArea{
	seeds: []seededLocation{
		{"ai-inference.ai_assistant_daily_turns", `"ai-inference".ai_assistant_daily_turns`, "tenant_id = ?", 1},
		{"ai-inference.ai_assistant_opt_ins", `"ai-inference".ai_assistant_opt_ins`, "tenant_id = ?", 1},
		{"ai-inference.ai_assistant_turn_records", `"ai-inference".ai_assistant_turn_records`, "tenant_id = ?", 1},
		{"ai-inference.tenant_usage_ai_receipts", `"ai-inference".tenant_usage_ai_receipts`, "tenant_id = ?", 1},
	},
	exemptions: map[string]string{
		"ai-inference.ai_function_assignments":   representedTenantPredicate,
		"ai-inference.ai_inference_buckets":      representedTenantPredicate,
		"ai-inference.ai_inference_migrations":   migrationTable,
		"ai-inference.ai_provider_tenant_grants": representedTenantPredicate,
		"ai-inference.ai_provider_tier_grants":   indirectTable,
		"ai-inference.ai_providers":              indirectTable,
		"ai-inference.audit_events":              sharedJournal,
		"ai-inference.purged_tenants":            purgeTombstone,
		"ai-inference.secrets":                   representedTenantPredicate,
	},
}

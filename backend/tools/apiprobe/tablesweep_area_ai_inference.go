// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var tableSweepExemptionsAiInference = tableSweepArea{
	exemptions: map[string]string{
		"ai-inference.ai_assistant_daily_turns": "created only by a question to the Console assistant, which needs a " +
			"person's own sign-in session, the Preview switches and a model provider. The probe has none. The purge coverage gate proves the table's tenant column.",
		"ai-inference.ai_assistant_opt_ins": "created only when a tenant administrator turns the Console " +
			"assistant on or off, which needs a person's own sign-in session and the instance's Preview " +
			"switch. The probe leaves both off. The purge coverage gate proves the table's tenant column.",
		"ai-inference.ai_assistant_turn_records": "one row per question to the Console assistant, for the reason above the " +
			"probe asks none. The purge coverage gate proves the table's tenant column.",
		"ai-inference.secrets": "ai-inference's secret store holds only INSTANCE-scoped rows — an AI " +
			"provider's write-only API key, keyed by AIProviderSecretRef (scope instance, tenant_id the " +
			"empty instance sentinel). Providers are instance-wide, operator-managed records; nothing in " +
			"ai-inference writes a tenant-scoped secret, so no tenant can own a row here. The table " +
			"carries tenant_id only because it is core's shared secret-store table.",
		"ai-inference.tenant_usage_ai_receipts": "one row per tenant inference that resolved a provider and " +
			"was about to call it. Providers are instance-wide records the drill does not register " +
			"(ai-inference.secrets above), so no tenant inference reaches a provider and none is recorded. " +
			"The purge coverage gate proves the table's tenant column.",
	},
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var tableSweepExemptionsCommandDelivery = tableSweepArea{
	exemptions: map[string]string{
		"command-delivery.agent_proposals": "the agent command-proposal ledger. Only an AI agent's access token " +
			"carrying command:propose may write it, and only while infrastructure.mcp.commandProposals is on " +
			"(off by default and on no drill instance); a person's console token, like the tenant administrator " +
			"this probe runs as, is refused by design. The table's tenant column is proved by the purge " +
			"coverage gate.",
		"command-delivery.agent_actuation_fences": "command-delivery's per-tenant local kill fence: a row " +
			"appears when the first agent command execution of a tenant seeds it or when a kill event for the " +
			"tenant is applied. The seed neither executes an agent proposal nor kills one, so no row is " +
			"expected; an absent row means \"never killed\".",
		"command-delivery.unit_admission_gates":           "The command owner creates this gate during physical unit admission or closure. Neither path is enabled for the baseline seed. The purge drill exercises both tenants.",
		"command-delivery.control_budget_scopes":          "Command effect reservations are dormant. Only isolated fixtures supply an interlock policy.",
		"command-delivery.control_activation_identities":  "command activation is not served. The owner migration and purge drill cover this private tenant fence.",
		"command-delivery.command_dispatch_gates":         "Only the activation of a tenant that enforces claims writes a gate. The purge drill seeds this table.",
		"command-delivery.control_handoff_receipts":       "A receipt is written only for a tenant that enforces claims, or when a stopped process left a send open. The purge drill seeds this table.",
		"command-delivery.control_activation_rounds":      "STAGED records the manifest an activation was opened with. Activation is dormant and the purge drill seeds this table.",
		"command-delivery.control_activation_undo":        "PREPARE captures a private before-image. Activation is dormant and the purge drill seeds this table.",
		"command-delivery.control_activation_aborts":      "Only a signed ABORT writes a tombstone. Activation is dormant and the purge drill seeds this table.",
		"command-delivery.control_delivery_holds":         "The owner requires a signed delivery operation. Activation is dormant and the purge drill seeds this table.",
		"command-delivery.control_external_route_history": "External grant history is written only for a tenant that enforces claims. The purge drill seeds this table.",
		"command-delivery.control_route_exclusions":       "Only the owner's route closure writes it, and nothing serves that operation yet. The purge drill seeds this table.",
		"command-delivery.control_activation_releases":    "command activation is not served. The owner migration and purge drill cover this private release history.",
		"command-delivery.control_writer_admission":       "the instance-wide writer floor singleton, with an enforced NULL tenant marker. The purge drill checks that it survives.",
		"command-delivery.control_writer_generations":     "instance-wide writer login registrations with an enforced NULL tenant marker. Nothing registers one yet; the purge drill seeds one and checks that it survives.",
		"command-delivery.command_dispatch_attempts":      "Only an LwM2M broker or wake claim records a dispatch attempt, and the baseline seed sends no LwM2M command. The two-tenant PostgreSQL purge witness (TestPurgeDrillErasesOneTenantAndLeavesTheOther) seeds this table for both tenants.",
		"command-delivery.bulk_command_receipts":          "Only device-management's bound peer writes a receipt, while a bulk command change runs. The seed runs none. The purge drill seeds this table for both tenants.",
		"command-delivery.command_units":                  "Unit binding is disabled for ordinary command writers. The purge drill exercises both tenants.",
		"command-delivery.control_http_pull_exclusions":   "An HTTP pull closure is written only for a tenant that enforces claims. The purge drill seeds this table.",
		"command-delivery.control_activation_stages": "a tenant's prepared activation stamp in command-delivery. " +
			"A row exists only while the coordinator has an epoch prepared, and only isolated fixtures drive the " +
			"coordinator: no served policy change can prepare an epoch.",
		"command-delivery.tenant_usage_commands": "the daily totals can be empty until the first covered " +
			"admission is sealed. Batches can already have moved some counts here during a drain.",
		"command-delivery.tenant_usage_command_stripes": "the admission trigger writes per-writer counts " +
			"that the daily seal consumes. No stripe remains when all admissions have been folded.",
		"command-delivery.campaign_cycles": "one row per planned firing of a campaign, written only by the " +
			"scheduler's planCampaign -> materializeCycle, which skips a campaign that is not enabled. The drill's " +
			"campaign is created switched off so that it never commands a device, so it has no cycle to plan; " +
			"the campaign definition itself is seeded and read back. The purge coverage gate proves the table's " +
			"tenant column.",
		"command-delivery.campaign_elements": "one row per device per step of a planned cycle, written " +
			"alongside the cycle by materializeCycle. Empty for the same reason as campaign_cycles: the seeded " +
			"campaign is switched off, so no cycle exists to expand into elements.",
	},
	conditions: map[string]tableSweepCondition{
		"command-delivery.tenant_usage_commands":        usageCommandsRowsExpected,
		"command-delivery.tenant_usage_command_stripes": usageStripesRowsExpected,
	},
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var tableSweepExemptionsAutomation = tableSweepArea{
	exemptions: map[string]string{
		"automation.agent_proposals": "the ledger of intents AI agents asked for, written only by proposeIntent, which accepts nothing but an " +
			"AI agent's access token carrying intent:propose. The probe runs as a person, whom it refuses with AGENT_ONLY. The table's tenant " +
			"column is proved by the purge coverage gate, and its reads are swept through agentProposals.",
		"automation.outcome_runtime":   "The outcome inbox reads trial state only with Preview and tenant opt-in enabled. The probe leaves both off. The purge drill seeds a row per tenant.",
		"automation.outcome_versions":  "Publishing needs outcome Preview, which the probe leaves off, so outcomeIntents has no row to return. The purge drill inserts a version per tenant.",
		"automation.outcome_decisions": "The inbox checks the latest decision only under outcome Preview and tenant opt-in. The probe leaves both off. The purge drill seeds decisions.",
		"automation.outcome_approvals": "The outcome inbox needs Preview, tenant opt-in and a qualifying 24-hour trial. The probe has none. The purge drill seeds a pinned review per tenant.",
		"automation.intent_actuation_policies": "created only by changing the tenant's opt-in. The probe leaves actuation " +
			"disabled and sweeps the default through intentActuationPolicy. The purge drill seeds the tenant row.",
		"automation.intent_promotions": "requires an opted-in tenant and a published intent with 24 hours of shadow evidence. " +
			"The probe seeds only a draft. The promotion workflow tests cover reviews and the purge drill seeds the tenant row.",
		"automation.intent_runtime": "written only by the reconciler tick (acquire, renew, complete), a background " +
			"pass of the automation pod that no GraphQL operation reaches and the probe does not run; the " +
			"table's tenant column is proved by the purge coverage gate.",
		"automation.intent_configuration_counts": "written only by ReadConfigurationCounts (backend/services/automation/model/configuration_counts.go) when it marks demand for a PUBLISHED, observing intent, and then filled by the reconciler tick; the seed holds only a DRAFT intent and never publishes it, so the row is never created and intentConfigurationCounts answers NOT_OBSERVING from the stored lifecycle alone",
		"automation.intent_plans": "written only by the reconciler's completion transaction, which the probe " +
			"does not run (it records a plan only after an evaluation observes the intent's target through " +
			"device-management); the table's tenant column is proved by the purge coverage gate.",
		"automation.intent_evaluation_events": "written only by the reconciler's completion transaction (CompleteEvaluation, backend/services/automation/model/api_tick.go:627-633), one row per evaluation event of a PUBLISHED intent the tick claimed. The seed creates a draft and never publishes (publishesNotCovered), and a draft is never a tick candidate, so no evaluation happens; the probe does not run the reconciler. The table's tenant column is proved by the purge coverage gate, and the journal by the automation model's evaluate and history suites.",
		"automation.intent_prune_queue":       "written only by schedulePrune (backend/services/automation/model/prune.go:88-93), whose single caller is the reconciler's completion transaction after it records a plan or evaluation event (api_tick.go:636-639), and by the prune pass that reschedules a row it already holds. With no published intent there is no evaluation, hence no plan or event and no queue row. The table's tenant column is proved by the purge coverage gate, and the queue by the automation prune suites.",
		"automation.intent_versions": "written only by publishIntent, which the seed does not exercise: " +
			"a publish asks device-management to observe the intent's target, which a baseline may not serve, " +
			"and the reason is written in publishesNotCovered. The upgrade drill's automation stage publishes " +
			"at the seeded target in another tenant and counts the row it writes; the probe's draft intent " +
			"covers intents and intent_events; the table's tenant column is proved by the purge coverage gate.",
	},
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var tableSweepExemptionsEventProcessing = tableSweepArea{
	exemptions: map[string]string{
		// 🔑 event-processing.device_attributes IS NOT HERE, AND IT WAS. The exemption said it
		// is "fed from the event pipeline rather than from the tenant API", and that was simply
		// wrong: setEntityAttribute in device-management PROJECTS into it, so seeding a tenant
		// attribute covers it. The Stale bucket caught the mistake on the next run, which is
		// the entire argument for having that bucket — a wrong exemption failed exactly as
		// loudly as a missing one. event-processing.device_attribute_deletions left the same way:
		// the seed now deletes a throwaway device, and its attributes' removal lands there.
		"event-processing.average_usage": "Only the live averages leader writes usage. The probe publishes no window averages and the Preview is off.",
		"event-processing.rule_stats": "written only by RuleStatStore.RecordFire, i.e. when a rule actually " +
			"FIRES. The reading's profile has no rules to fire.",
		"event-processing.rule_stat_sweeps": "written only by the hourly stranded rule-stat sweep, in the " +
			"transaction that deletes a superseded version's rule_stats rows after a week without a fire. " +
			"No fire means no rule_stats row to sweep (see event-processing.rule_stats), so no record. The " +
			"record and its delete are proved by event-processing's Postgres sweep tests.",
		"event-processing.gate_crossings": "written only when a published crossing rule finds a passage through " +
			"a box geofence, a Preview that is off by default. The seed enables no rule.",
		"event-processing.detect_rules": "projected from a DetectionRulesPublishedEvent, and the publish gate " +
			"submits only a profile's ENABLED draft rules. Both seeded detection rules are authored " +
			"DISABLED on purpose: the probe asserts that the rule document and its scope survive an " +
			"upgrade, not that the engine runs. Enabling one to fill this table would change what the " +
			"drill claims, so it is a decision rather than an omission.",
		"event-processing.audit_events": "same mechanism: event-processing's tenant-plane mutations are " +
			"draftDetectionRuleFromText and a stream subscription, neither of which is an entity write.",
	},
}

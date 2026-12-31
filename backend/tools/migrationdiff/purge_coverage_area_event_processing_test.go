// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var purgeCoverageEventProcessing = purgeCoverageArea{
	seeds: []seededLocation{
		{"event-processing.average_usage", `"event-processing".average_usage`, "tenant_id = ?", 2},
		{"event-processing.device_rosters", `"event-processing".device_rosters`, "tenant = ?", 1},
	},
	exemptions: map[string]string{
		"event-processing.audit_events":                sharedJournal,
		"event-processing.detect_rules":                representedTenantPredicate,
		"event-processing.detect_snapshots":            indirectTable,
		"event-processing.detect_stream_topology":      indirectTable,
		"event-processing.device_attribute_deletions":  representedTenantPredicate,
		"event-processing.device_attributes":           representedTenantPredicate,
		"event-processing.event_processing_migrations": migrationTable,
		"event-processing.gate_crossings":              representedTenantPredicate,
		"event-processing.profile_actives":             representedTenantPredicate,
		"event-processing.purged_tenants":              purgeTombstone,
		"event-processing.rule_stat_sweeps":            representedTenantPredicate,
		"event-processing.rule_stats":                  representedTenantPredicate,
	},
}

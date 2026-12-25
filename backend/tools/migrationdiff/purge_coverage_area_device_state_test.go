// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var purgeCoverageDeviceState = purgeCoverageArea{
	exemptions: map[string]string{
		"device-state.dropped_measurements":                    representedTenantPredicate,
		"device-state.latest_measurement_texts":                representedTenantPredicate,
		"device-state.latest_measurements":                     representedTenantPredicate,
		"device-state.purged_tenants":                          purgeTombstone,
		"device-state.projection_affinity_bootstrap":           indirectTable,
		"device-state.projection_affinity_bucket_checkpoints":  indirectTable,
		"device-state.projection_affinity_bucket_leases":       indirectTable,
		"device-state.projection_affinity_relay_leases":        indirectTable,
		"device-state.projection_affinity_relay_progress":      indirectTable,
		"device-state.projection_affinity_worker_leases":       indirectTable,
		"device-state.projection_affinity_source_dedup":        representedTenantPredicate,
		"device-state.projection_affinity_source_dispositions": representedTenantPredicate,
		"device-state.audit_events":                            sharedJournal,
		"device-state.device_state_migrations":                 migrationTable,
		"device-state.device_states":                           representedTenantPredicate,
		"device-state.latest_locations":                        representedTenantPredicate,
		"device-state.pending_ownerships":                      representedTenantPredicate,
	},
}

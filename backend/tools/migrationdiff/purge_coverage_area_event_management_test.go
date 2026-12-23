// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var purgeCoverageEventManagement = purgeCoverageArea{
	seeds: []seededLocation{
		{"event-management.tenant_usage_dimensions", `"event-management".tenant_usage_dimensions`, "tenant_id = ?", 2},
		{"event-management.measurement_events", `"event-management".measurement_events`, "tenant_id = ?", 3},
		{"event-management.failed_event_records", `"event-management".failed_event_records`, "tenant_id = ?", 2},
		{"event-management.replay_budgets", `"event-management".replay_budgets`, "tenant_id = ?", 1},
		{"event-management.replay_items", `"event-management".replay_items`, "tenant_id = ?", 1},
		{"event-management.replay_jobs", `"event-management".replay_jobs`, "tenant_id = ?", 1},
		{"event-management.replay_receipts", `"event-management".replay_receipts`, "tenant_id = ?", 1},
		{"event-management.replay_quota_accounts", `"event-management".replay_quota_accounts`, "tenant_id = ?", 1},
		{"event-management.replay_quota_registrations", `"event-management".replay_quota_registrations`, "tenant_id = ?", 1},
		{"event-management.replay_quota_reservations", `"event-management".replay_quota_reservations`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_inventories", `"event-management".replay_coverage_inventories`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_owners", `"event-management".replay_coverage_owners`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_routes", `"event-management".replay_coverage_routes`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_proofs", `"event-management".replay_coverage_proofs`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_replicas", `"event-management".replay_coverage_replicas`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_replica_routes", `"event-management".replay_coverage_replica_routes`, "tenant_id = ?", 2},
		{"event-management.tenant_usage_coverage_generations", `"event-management".tenant_usage_coverage_generations`, "tenant_id = ?", 1},
		{"event-management.tenant_usage_coverage_hours", `"event-management".tenant_usage_coverage_hours`, "tenant_id = ?", 1},
		{"event-management.tenant_usage_coverage_receipts", `"event-management".tenant_usage_coverage_receipts`, "tenant_id = ?", 1},
	},
	exemptions: map[string]string{
		"event-management.alert_events":                 representedTenantPredicate,
		"event-management.analytics_surface_generation": indirectTable,
		"event-management.audit_events":                 sharedJournal,
		"event-management.calculated_backfills":         representedTenantPredicate,
		"event-management.entity_deletion_watermarks":   representedTenantPredicate,
		"event-management.device_token_holders":         representedTenantPredicate,
		"event-management.event_anchors":                representedTenantPredicate,
		"event-management.event_management_migrations":  migrationTable,
		"event-management.events":                       representedTenantPredicate,
		"event-management.location_events":              representedTenantPredicate,
		"event-management.purged_tenants":               purgeTombstone,
		"event-management.replay_cutoffs":               "Instance-wide broker stream coverage and quota holder fences have an enforced NULL tenant marker and are checked separately by the drill.",
		"event-management.rollup_levels":                indirectTable,
		"event-management.state_change_events":          representedTenantPredicate,
		"event-management.tenant_usage_daily":           representedTenantPredicate,
		"event-management.tenant_usage_devices":         representedTenantPredicate,
		"event-management.tenant_usage_hourly":          representedTenantPredicate,
		"event-management.tenant_usage_ledger":          indirectTable,
		"event-management.tenant_usage_state":           indirectTable,
	},
}

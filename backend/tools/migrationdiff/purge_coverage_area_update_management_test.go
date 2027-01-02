// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var purgeCoverageUpdateManagement = purgeCoverageArea{
	seeds: []seededLocation{
		{"update-management.update_rollouts", `"update-management".update_rollouts`, "tenant_id = ?", 1},
		{"update-management.artifacts", `"update-management".artifacts`, "tenant_id = ?", 1},
		{"update-management.comparison_members", `"update-management".comparison_members`, "tenant_id = ?", 1},
		{"update-management.rollout_comparisons", `"update-management".rollout_comparisons`, "tenant_id = ?", 1},
		{"update-management.control_firmware_closures", `"update-management".control_firmware_closures`, "tenant_id = ?", 1},
		{"update-management.control_issuer_fences", `"update-management".control_issuer_fences`, "tenant_id = ?", 1},
		{"update-management.control_issuer_receipts", `"update-management".control_issuer_receipts`, "tenant_id = ?", 1},
		{"update-management.control_issuer_work", `"update-management".control_issuer_work`, "tenant_id = ?", 2},
		{"update-management.device_deletion_works", `"update-management".device_deletion_works`, "tenant_id = ?", 1},
		{"update-management.unit_admission_gates", `"update-management".unit_admission_gates`, "tenant_id = ?", 1},
	},
	exemptions: map[string]string{
		"update-management.control_issuer_boots":         "Instance registry with a checked NULL tenant marker. The purge drill checks survival.",
		"update-management.artifact_signatures":          representedTenantPredicate,
		"update-management.artifact_signers":             representedTenantPredicate,
		"update-management.device_installed_components":  representedTenantPredicate,
		"update-management.audit_events":                 sharedJournal,
		"update-management.purged_tenants":               purgeTombstone,
		"update-management.secrets":                      representedTenantPredicate,
		"update-management.update_assignments":           representedTenantPredicate,
		"update-management.update_attempts":              representedTenantPredicate,
		"update-management.ota_assignment_receipts":      representedTenantPredicate,
		"update-management.update_management_migrations": migrationTable,
		"update-management.update_rollout_targets":       representedTenantPredicate,
	},
}

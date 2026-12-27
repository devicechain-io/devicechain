// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var purgeCoverageDashboardManagement = purgeCoverageArea{
	seeds: []seededLocation{
		{"dashboard-management.dashboards", `"dashboard-management".dashboards`, "tenant_id = ?", 1},
		{"dashboard-management.dashboard_versions", `"dashboard-management".dashboard_versions`, "tenant_id = ?", 1},
	},
	exemptions: map[string]string{
		"dashboard-management.audit_events":                    sharedJournal,
		"dashboard-management.dashboard_management_migrations": migrationTable,
		"dashboard-management.dashboard_notes":                 representedTenantPredicate,
		"dashboard-management.dashboard_shares":                representedTenantPredicate,
		"dashboard-management.dashboard_share_budgets":         indirectTable,
		"dashboard-management.dashboard_share_link_audits":     representedTenantPredicate,
		"dashboard-management.dashboard_share_links":           representedTenantPredicate,
		"dashboard-management.purged_tenants":                  purgeTombstone,
	},
}

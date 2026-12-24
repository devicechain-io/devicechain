// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var tableSweepExemptionsDashboardManagement = tableSweepArea{
	exemptions: map[string]string{
		"dashboard-management.dashboard_share_links": "public share links are off unless the dashboard-management " +
			"pods list the tenant in DC_DASHBOARD_SHARE_LINK_TENANTS, a deployment setting rather than tenant data, so the " +
			"probe's seeded tenant cannot create one through createDashboardShareLink; the table's tenant column is proved " +
			"by the purge coverage gate.",
		"dashboard-management.dashboard_share_link_audits": "written only when a public share link is created or revoked, " +
			"which a seeded tenant cannot reach while share links are off for it (DC_DASHBOARD_SHARE_LINK_TENANTS is a " +
			"deployment setting); the table's tenant column is proved by the purge coverage gate.",
	},
}

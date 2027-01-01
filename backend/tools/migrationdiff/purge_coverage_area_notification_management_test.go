// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var purgeCoverageNotificationManagement = purgeCoverageArea{
	seeds: []seededLocation{
		{"notification-management.sms_sends", `"notification-management".sms_sends`, "tenant_id = ?", 1},
		{"notification-management.sms_daily", `"notification-management".sms_daily`, "tenant_id = ?", 1},
	},
	exemptions: map[string]string{
		"notification-management.audit_events":                       sharedJournal,
		"notification-management.board_report_deliveries":            representedTenantPredicate,
		"notification-management.board_report_recipients":            representedTenantPredicate,
		"notification-management.board_report_runs":                  representedTenantPredicate,
		"notification-management.board_reports":                      representedTenantPredicate,
		"notification-management.notification_attempts":              representedTenantPredicate,
		"notification-management.notification_channels":              representedTenantPredicate,
		"notification-management.notification_deferrals":             representedTenantPredicate,
		"notification-management.notification_management_migrations": migrationTable,
		"notification-management.notification_policies":              representedTenantPredicate,
		"notification-management.notification_rules":                 representedTenantPredicate,
		"notification-management.notification_states":                representedTenantPredicate,
		"notification-management.purged_tenants":                     purgeTombstone,
		"notification-management.secrets":                            representedTenantPredicate,
	},
}

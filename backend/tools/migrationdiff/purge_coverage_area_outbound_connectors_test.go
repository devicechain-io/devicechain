// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var purgeCoverageOutboundConnectors = purgeCoverageArea{
	seeds: []seededLocation{
		{"outbound-connectors.tenant_usage_connector_receipts", `"outbound-connectors".tenant_usage_connector_receipts`, "tenant_id = ?", 1},
		{"outbound-connectors.connectors", `"outbound-connectors".connectors`, "tenant_id = ?", 1},
		{"outbound-connectors.connector_versions", `"outbound-connectors".connector_versions`, "tenant_id = ?", 1},
	},
	exemptions: map[string]string{
		"outbound-connectors.audit_events":                   sharedJournal,
		"outbound-connectors.lpwan_pending_acks":             representedTenantPredicate,
		"outbound-connectors.outbound_connectors_migrations": migrationTable,
		"outbound-connectors.purged_tenants":                 purgeTombstone,
		"outbound-connectors.secrets":                        representedTenantPredicate,
	},
}

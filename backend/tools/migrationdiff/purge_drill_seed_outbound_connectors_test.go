// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || purgemeasure

package main

import (
	"testing"

	"gorm.io/gorm"
)

func seedTenantOutboundConnectors(t *testing.T, db *gorm.DB, tenant string, base int) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "outbound-connectors".tenant_usage_connector_receipts (tenant_id, dispatch_key)
		VALUES (?, 'same-dispatch-key')`, tenant)
	mustExec(t, db, `INSERT INTO "outbound-connectors".connectors (id, tenant_id, token, type, config) VALUES (?, ?, ?, 'httpCall', '{}')`, base+20, tenant, tenant+"-connector")
	mustExec(t, db, `INSERT INTO "outbound-connectors".connector_versions (id, tenant_id, connector_id, version, type, config) VALUES (?, ?, ?, 1, 'httpCall', '{}')`, base+21, tenant, base+20)
}

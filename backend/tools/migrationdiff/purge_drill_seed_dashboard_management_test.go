// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || purgemeasure

package main

import (
	"testing"

	"gorm.io/gorm"
)

func seedTenantDashboardManagement(t *testing.T, db *gorm.DB, tenant string, base int) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "dashboard-management".dashboards (id, tenant_id, token, definition, published_version) VALUES (?, ?, ?, '{}', 1)`, base+20, tenant, tenant+"-dashboard")
	mustExec(t, db, `INSERT INTO "dashboard-management".dashboard_versions (id, tenant_id, dashboard_id, version, definition) VALUES (?, ?, ?, 1, '{}')`, base+21, tenant, base+20)
}

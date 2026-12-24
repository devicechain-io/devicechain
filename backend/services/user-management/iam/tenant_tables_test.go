// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"gorm.io/gorm"
)

// The tenant table with the birth column the schema migration adds and Tenant does not
// declare, and the purge ledger, before a fixture migrates its own models.
func init() {
	sqlitetest.Prepare = func(t testing.TB, db *gorm.DB) {
		t.Helper()
		if err := db.AutoMigrate(&tenantBirth{}, &TenantPurge{}); err != nil {
			t.Fatalf("tenant tables: %v", err)
		}
	}
}

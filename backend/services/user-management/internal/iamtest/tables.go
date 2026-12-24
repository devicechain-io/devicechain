// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package iamtest gives fixtures the tenant tables a claims build reads. Only test
// files import it.
package iamtest

import (
	"testing"

	"github.com/devicechain-io/dc-user-management/iam"
	"gorm.io/gorm"
)

// tenant is iam.Tenant with the birth column the schema migration adds and the model
// does not declare.
type tenant struct {
	iam.Tenant
	ControlCreationPending *bool
}

// Tables creates the tenant table with its birth column, and the purge ledger, before
// a fixture migrates its own models. It has the shape of sqlitetest.Prepare.
func Tables(t testing.TB, db *gorm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&tenant{}, &iam.TenantPurge{}); err != nil {
		t.Fatalf("tenant tables: %v", err)
	}
}

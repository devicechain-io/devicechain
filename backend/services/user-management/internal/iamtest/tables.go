// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package iamtest gives fixtures the tenant column a claims build reads. Only test
// files import it.
//
// Pattern-exempt: test support.
package iamtest

import (
	"strings"
	"testing"

	"gorm.io/gorm"
)

// Tables adds control_creation_pending, which the schema migration adds and the Tenant
// model does not declare, as soon as a fixture creates iam_tenants. It adds nothing
// before that, so a fixture migrates exactly the models it did. It has the shape of
// sqlitetest.Prepare.
func Tables(t testing.TB, db *gorm.DB) {
	t.Helper()
	err := db.Callback().Raw().After("gorm:raw").Register("iamtest:creation_column", func(tx *gorm.DB) {
		if tx.Error != nil || !strings.HasPrefix(tx.Statement.SQL.String(), "CREATE TABLE `iam_tenants`") {
			return
		}
		// The migration's own column and constraint, which it then finds in place.
		add := tx.Session(&gorm.Session{NewDB: true}).Exec("ALTER TABLE iam_tenants ADD COLUMN control_creation_pending boolean " +
			"CONSTRAINT chk_iam_tenants_creation_restricted CHECK (NOT control_creation_pending OR NOT enabled)")
		_ = tx.AddError(add.Error)
	})
	if err != nil {
		t.Fatalf("tenant tables: %v", err)
	}
}

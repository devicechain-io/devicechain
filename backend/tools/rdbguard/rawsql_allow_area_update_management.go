// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

var rawAllowUpdateManagement = rawAreaAllowList{
	sql: []siteEntry{
		// Existing migration lock sites. Pin their counts
		// so a second statement cannot inherit a reviewed exception.
		{"backend/services/update-management/schema/migration_unit_admission.go", "NewUnitAdmissionSchema", 1, "local timeout for creation of the new gates table"},
		{"backend/services/update-management/schema/migration_control_issuers.go", "NewIssuerSchema", 2, "create and verify four new tables under one lock, which no released pod writes"},
	},
}

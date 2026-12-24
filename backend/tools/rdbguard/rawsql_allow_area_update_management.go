// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

var rawAllowUpdateManagement = rawAreaAllowList{
	sql: []siteEntry{
		{"backend/services/update-management/model/control_issuer.go", "issuerStore.finish", 1, "settle an exact finished download ticket behind the tenant erasure fence"},
		// Existing migration lock sites. Pin their counts
		// so a second statement cannot inherit a reviewed exception.
		{"backend/services/update-management/schema/migration_unit_admission.go", "NewUnitAdmissionSchema", 1, "local timeout for creation of the new gates table"},
		{"backend/services/update-management/schema/migration_control_issuers.go", "NewIssuerSchema", 2, "create and verify four new tables under one lock, which no released pod writes"},
		{"backend/services/update-management/schema/migration_firmware_closure.go", "NewFirmwareClosureSchema", 1, "create the new firmware closure table under a local lock timeout"},
	},
}

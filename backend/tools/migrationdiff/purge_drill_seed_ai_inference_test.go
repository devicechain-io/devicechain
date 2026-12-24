// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || purgemeasure

package main

import (
	"testing"

	"gorm.io/gorm"
)

func seedTenantAiInference(t *testing.T, db *gorm.DB, tenant string, base int) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "ai-inference".tenant_usage_ai_receipts (tenant_id, receipt_id)
		VALUES (?, 'same-receipt-id')`, tenant)
}

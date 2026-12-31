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
	mustExec(t, db, `INSERT INTO "ai-inference".ai_assistant_opt_ins (tenant_id, enabled, changed_at, changed_by)
		VALUES (?, true, now(), 'person@example.com')`, tenant)
	mustExec(t, db, `INSERT INTO "ai-inference".ai_assistant_daily_turns (tenant_id, day, turns) VALUES (?, '2026-11-01', 3)`, tenant)
	mustExec(t, db, `INSERT INTO "ai-inference".ai_assistant_turn_records (id, tenant_id, asked_by, ended_at, outcome)
		VALUES (?, ?, 'person@example.com', now(), 'ANSWERED')`, "record-"+tenant, tenant)
}

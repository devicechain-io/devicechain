// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || purgemeasure

package main

import (
	"testing"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedTenantUpdateManagement(t *testing.T, db *gorm.DB, tenant string, base int) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "update-management".artifacts (tenant_id, token, kind, name, version, component, size_bytes,
		digest, media_type, compatible_profiles, trust_status, state)
		VALUES (?, 'fixture', 'FIRMWARE', 'fixture', 'new', 'firmware', 1, 'fixture', 'fixture', '[]', 'UNVERIFIED', 'AVAILABLE')`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".update_rollouts (tenant_id, token, name, artifact_id, group_token,
		max_in_flight, state, pause_reason, target_count)
		SELECT ?, 'fixture', 'fixture', id, 'fixture', 1, 'DRAFT', '', 0
		FROM "update-management".artifacts WHERE tenant_id = ? AND token = 'fixture'`, tenant, tenant)
	mustExec(t, db, `INSERT INTO "update-management".rollout_comparisons
		SELECT tenant_id, id, artifact_id, 0, 'PLANNED', 1, 'fixture', '{}', now()
		FROM "update-management".update_rollouts WHERE tenant_id = ? AND token = 'fixture'`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".comparison_members
		SELECT tenant_id, rollout_id, 'fixture', 0, 1, 1, NULL, 0, 0
		FROM "update-management".rollout_comparisons WHERE tenant_id = ?`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".control_firmware_closures
		VALUES (?, 'CLOSED', FALSE, 1, 0, 0, 0, now(), NULL, 'drill', 'drill')`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".control_issuer_fences
		VALUES (?, 'FENCED', 1, 1, 1, sha256('binding'), sha256('census'), now(), NULL, NULL, NULL)`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".control_issuer_receipts
		VALUES (?, 'pod', 'drill', 1, 1, 1, 1, sha256('census'), 'proof', now(), now()+interval '1 minute')`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".control_issuer_work VALUES (?, 'work', 'drill', 0), (?, ?, 'drill', 0)`, tenant, tenant, cj.DownloadWorkPrefix+"drill")
	mustExec(t, db, `INSERT INTO "update-management".device_deletion_works
		(tenant_id, device_token, device_incarnation, deleted_at, claim_id) VALUES (?,?,?,CURRENT_TIMESTAMP,'drill')`, tenant, "deleted-device", base)
	mustExec(t, db, `INSERT INTO "update-management".unit_admission_gates (tenant_id,device_id) VALUES (?,?)`, tenant, base)
}

func seedPurgeDrillIssuerBoot(t *testing.T, db *gorm.DB) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "update-management".control_issuer_boots
		VALUES (NULL, 'pod', 'drill', 1, FALSE) ON CONFLICT DO NOTHING`)
	require.Error(t, db.Exec(`UPDATE "update-management".control_issuer_boots SET tenant_id=? WHERE boot_id='drill'`, victim).Error)
}

func assertPurgeDrillIssuerBootSurvived(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.EqualValues(t, 1, count(t, db, `"update-management".control_issuer_boots`, "tenant_id IS NULL AND boot_id='drill'"))
}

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
	// Reuse every local identifier across tenants to expose unscoped keys or erasure.
	mustExec(t, db, `INSERT INTO "update-management".sbom_revisions
		(tenant_id,revision,artifact_id,artifact_digest,blob_ref,digest,size_bytes,format,parser_version,uploaded_by,uploaded_at,component_count,identified_count)
		VALUES (?, 'sample', 1, 'firmware', 'fixture', 'parts', 1, 'SPDX', 'test', 'drill', now(), 1, 1)`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".sbom_components
		(tenant_id,revision,ordinal,name,version,package_url,unmatched_reason)
		VALUES (?, 'sample', 1, 'part', '1', 'pkg:generic/part@1', '')`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".sbom_finding_pages
		(tenant_id,artifact_id,number,snapshot,exact,possible,items) VALUES (?,1,1,'sample',0,0,'[]')`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".sbom_heads
		(tenant_id,artifact_id,revision) VALUES (?, 1, 'sample')`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".sbom_feed_generations
		(tenant_id,generation,source,revision,digest,published_at,imported_at,imported_by,pair_count)
		VALUES (?, 1, 'fixture', 'first', 'feed', now(), now(), 'drill', 1)`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".sbom_advisory_pairs
		(tenant_id,generation,package_url,advisory_id,aliases,revision,published_at,severity)
		VALUES (?, 1, 'pkg:generic/part@1', 'sample', '[]', 'first', now(), 'low')`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".sbom_feed_heads
		(tenant_id,generation,activated_at) VALUES (?, 1, now())`, tenant)
	mustExec(t, db, `INSERT INTO "update-management".sbom_import_attempts
		(tenant_id,request_id,tenant_epoch,kind,actor,started_at,lease_until,reserved_bytes,state,rejection_code)
		VALUES (?, 'sample', now(), 'feed', 'drill', now(), now(), 1, 'pending', '')`, tenant)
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

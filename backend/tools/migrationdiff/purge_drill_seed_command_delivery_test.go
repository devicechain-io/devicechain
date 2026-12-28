// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || purgemeasure

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"
)

func seedTenantCommandDelivery(t *testing.T, db *gorm.DB, tenant string, base int) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "command-delivery".unit_admission_gates (tenant_id,device_id) VALUES (?,?)`, tenant, base)
	mustExec(t, db, `INSERT INTO "command-delivery".command_dispatch_attempts
        (tenant_id,command_id,dispatch_nonce,route,provenance) VALUES (?,?,'same','lwm2m','wake')`, tenant, base)
	mustExec(t, db, `INSERT INTO "command-delivery".command_gateway_dispatches
        (tenant_id,command_id,dispatch_nonce,gateway,store_id,device_id,first_sent_at,repeat_at) VALUES (?,?,'same','gateway','store',1,now(),now())`, tenant, base)
	mustExec(t, db, `INSERT INTO "command-delivery".command_dispatch_gates
        VALUES (?, ?, 0, 0, 0, 0, 1, 1, 1, 'OPEN', '', 0, 0, 0, NULL)`, tenant, base)
	mustExec(t, db, `INSERT INTO "command-delivery".command_dispatch_reservations
        VALUES (?, ?, '00000000-0000-4000-8000-000000000001', '00000000-0000-4000-8000-000000000002',
            'drill', 1, 1, 'device', '{}', '{}', 'NOT_SENT', now(), NULL)`, tenant, base)
	mustExec(t, db, `INSERT INTO "command-delivery".control_handoff_receipts
        VALUES (?, ?, '00000000-0000-4000-8000-000000000001', 'RESERVED', 1, '{}', '{}', sha256('drill'))`, tenant, base)
	mustExec(t, db, `INSERT INTO "command-delivery".control_activation_rounds
 (tenant_id,incarnation,epoch,proof_round,request_id,census_hash,manifest)
 VALUES (?,1,1,1,'drill',sha256('census'),'manifest')`, tenant)
	mustExec(t, db, `INSERT INTO "command-delivery".control_activation_undo
 VALUES (?,1,3,sha256('binding'),'null',sha256('null'))`, tenant)
	mustExec(t, db, `INSERT INTO "command-delivery".control_activation_aborts
 VALUES (?,1,2,sha256('binding'),'cancel','decision')`, tenant)
	mustExec(t, db, `INSERT INTO "command-delivery".control_delivery_holds
 VALUES (?,1,1,sha256('binding'),NULL)`, tenant)
	mustExec(t, db, `INSERT INTO "command-delivery".control_external_route_history
 (tenant_id, placement_group, placement_epoch, erasure_epoch, state, generation)
 VALUES (?, 0, 0, 0, 'EXPOSED', 1)`, tenant)
	mustExec(t, db, `INSERT INTO "command-delivery".control_route_exclusions
 (tenant_id,route,state,generation,placement_group,placement_epoch,erasure_epoch,closing_at,actor,reason)
 VALUES (?,'MARK_COMMAND_SENT','CLOSING',1,0,0,0,now(),'drill','drill')`, tenant)
	mustExec(t, db, `INSERT INTO "command-delivery".control_activation_identities
		(tenant_id, incarnation, placement_group, placement_epoch, erasure_epoch, epoch, revision, request_id, target,
		 binding_hash, state, prepared_at, committed_at, released_at)
		VALUES (?, ?, 0, 0, 0, 1, 1, 'drill', 'SHADOW', sha256('binding'), 'RELEASED', now(), now(), now())`, tenant, base)
	mustExec(t, db, `INSERT INTO "command-delivery".control_activation_releases
		(tenant_id, incarnation, placement_group, placement_epoch, erasure_epoch, epoch, revision, request_id, target,
		 binding_hash, release_hash, "authorization", released_at)
		VALUES (?, ?, 0, 0, 0, 1, 1, 'drill', 'SHADOW', sha256('binding'), sha256('release'), 'release', now())`, tenant, base)
	mustExec(t, db, `INSERT INTO "command-delivery".tenant_usage_command_stripes (tenant_id, day, writer, count)
		VALUES (?, '2026-11-01', 7, 11)`, tenant)
	mustExec(t, db, `INSERT INTO "command-delivery".tenant_usage_commands (tenant_id, day, count)
		VALUES (?, '2026-11-01', 11)`, tenant)
	mustExec(t, db, `INSERT INTO "command-delivery".command_units (tenant_id,command_id,unit_generation) VALUES (?,?,0)`, tenant, base)
	mustExec(t, db, `INSERT INTO "command-delivery".bulk_command_receipts
		(tenant_id,source_instance,operation_id,line_id,request_digest,device_token,command_token,refusal_code,refusal_detail,created_at)
		VALUES (?,'drill',1,1,'digest','device','command','','',now())`, tenant)
	mustExec(t, db, `INSERT INTO "command-delivery".control_http_pull_exclusions
 (tenant_id,route,state,generation,placement_group,placement_epoch,erasure_epoch,closing_at,actor,reason)
 VALUES (?,'HTTP_PULL','CLOSING',1,0,0,0,now(),'drill','drill')`, tenant)
}

func seedSharedCommandDelivery(t *testing.T, db *gorm.DB) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "command-delivery".command_shadow_boots
		(boot_id, pod_name, pod_uid, node_name, release, process_key_id, started_at)
		VALUES ('drill-boot','cd','uid','node','v2','drill-boot',now()) ON CONFLICT DO NOTHING`)
	mustExec(t, db, `INSERT INTO "command-delivery".command_shadow_publishers
 (boot_id,pod_uid,node_uid,container_id,container_started_at,process_started_at) VALUES ('drill-boot','uid','node-uid','container',now(),now()) ON CONFLICT DO NOTHING`)
	mustExec(t, db, `INSERT INTO "command-delivery".command_shadow_observations
		(boot_id, registration, state, look_id, began_at, first_at, first_look, observed_at, second_look)
		VALUES ('past-boot','{}','OBSERVED','second',now(),now()-interval '1 minute','{}',now(),'{}') ON CONFLICT DO NOTHING`)
}

func assertSharedCommandDelivery(t *testing.T, db *gorm.DB) {
	t.Helper()
	assert.Equal(t, int64(1), count(t, db, `"command-delivery".command_shadow_boots`, "boot_id = ?", "drill-boot"))
	assert.Equal(t, int64(1), count(t, db, `"command-delivery".command_shadow_publishers`, "boot_id = ?", "drill-boot"))
	assert.Equal(t, int64(1), count(t, db, `"command-delivery".command_shadow_observations`, "boot_id = ?", "past-boot"))
}

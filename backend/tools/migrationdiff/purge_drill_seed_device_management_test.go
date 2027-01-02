// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || purgemeasure

package main

import (
	"testing"

	"gorm.io/gorm"
)

func seedTenantDeviceManagement(t *testing.T, db *gorm.DB, tenant string, base int) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "device-management".diagnostic_requests
 (tenant_id,tenant_epoch,device_id,unit_generation,request_id,retry_id,kind,status,created_at,expires_at)
 VALUES (?,now(),?,0,'offer','retry','crash','offered',now(),now())`, tenant, base+3)
	mustExec(t, db, `INSERT INTO "device-management".diagnostic_attempts
 (tenant_id,tenant_epoch,device_id,unit_generation,attempt_id,request_id,credential_id,created_at,object_ref,secret_name,charged_bytes)
 VALUES (?,now(),?,0,'attempt','offer',1,now(),'object','fixture',42)`, tenant, base+3)
	mustExec(t, db, `INSERT INTO "device-management".diagnostic_quotas
 (tenant_id,tenant_epoch,charged_files,charged_bytes) VALUES (?,now(),2,84)`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".diagnostic_deletions
 (tenant_id,tenant_epoch,attempt_id,object_ref,charged_bytes,next_attempt_at) VALUES (?,now(),'old','retired',42,now())`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".diagnostic_consents
 (tenant_id,device_id,tenant_epoch,unit_generation,enabled) VALUES (?,?,now(),0,true)`, tenant, base+3)
	mustExec(t, db, `INSERT INTO "device-management".package_receipts
 (tenant_id, request_id, created_at, actor, package_digest, plan_digest, profile_id, activation_id, rule_id, entity_token, draft_digest)
 VALUES (?, 'drill', now(), 'drill', 'package', 'plan', ?, 1, 1, 'rule', 'draft')`, tenant, base+5)
	mustExec(t, db, `INSERT INTO "device-management".control_activation_rounds
 (tenant_id,incarnation,epoch,proof_round,request_id,census_hash,manifest)
 VALUES (?,1,1,1,'drill',sha256('census'),'manifest')`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".control_activation_undo
 VALUES (?,1,3,sha256('binding'),'null',sha256('null'))`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".control_activation_aborts
 VALUES (?,1,2,sha256('binding'),'cancel','decision')`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".control_delivery_holds
 VALUES (?,1,1,sha256('binding'),NULL)`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".control_route_exclusions
 (tenant_id,route,state,generation,placement_group,placement_epoch,erasure_epoch,closing_at,actor,reason)
 VALUES (?,'DESIRED_CONFIGURATION','CLOSING',1,0,0,0,now(),'drill','drill')`, tenant)
	// The model's PostgreSQL purge test covers the pending-row veto and proof cleanup.
	mustExec(t, db, `INSERT INTO "device-management".desired_publish_obligations
 (tenant_id,route,attempt_id,boot_id,placement_group,placement_epoch,erasure_epoch,device_token,revision,digest,cleared)
 VALUES (?,'DESIRED_CONFIGURATION','drill','drill',0,0,0,'drill',1,'sha256:' || repeat('0',64),true)`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".control_activation_identities
 (tenant_id,incarnation,placement_group,placement_epoch,erasure_epoch,epoch,revision,request_id,target,binding_hash,state,prepared_at,committed_at,released_at)
 VALUES (?,1,0,0,0,1,1,'drill','SHADOW',sha256('binding'),'RELEASED',now(),now(),now())`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".control_activation_releases
 (tenant_id,incarnation,placement_group,placement_epoch,erasure_epoch,epoch,revision,request_id,target,binding_hash,release_hash,"authorization",released_at)
 VALUES (?,1,0,0,0,1,1,'drill','SHADOW',sha256('binding'),sha256('release'),'release',now())`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".control_hold_intents
 (tenant_id,request_id,phase,started_at,request,seal)
 VALUES (?,gen_random_uuid(),'PENDING',now(),'request','seal')`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".unit_replacements
 (tenant_id,operation,device_id,expected,actor,prepared_at) VALUES (?,gen_random_uuid(),?,0,'operator',now())`, tenant, base)
	mustExec(t, db, `INSERT INTO "device-management".tenant_usage_inventory (tenant_id, day, count)
		VALUES (?, '2026-11-01', 7)`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".area_types (id, tenant_id, token)
	             VALUES (?, ?, ?)`, base+1, tenant, tenant+"-at")
	mustExec(t, db, `INSERT INTO "device-management".areas (id, tenant_id, token, area_type_id)
	             VALUES (?, ?, ?, ?)`, base+2, tenant, tenant+"-area", base+1)
	mustExec(t, db, `INSERT INTO "device-management".devices (id, tenant_id, token)
	             VALUES (?, ?, ?)`, base+3, tenant, tenant+"-dev")
	mustExec(t, db, `INSERT INTO "device-management".buildings
		(id,tenant_id,created_at,updated_at,token,name,frame_id,draft,published_version)
		VALUES (?,?,now(),now(),'office','Office',?,'{}',1)`, base, tenant, base)
	mustExec(t, db, `INSERT INTO "device-management".building_versions
		(tenant_id,building_id,created_at,version,document,published_by)
		VALUES (?,?,now(),1,'{}','drill')`, tenant, base)
	mustExec(t, db, `INSERT INTO "device-management".building_spaces
		(tenant_id,building_id,created_at,version,floor_key,space_key,area_id)
		VALUES (?,?,now(),1,'ground','hall',?)`, tenant, base, base+2)
	mustExec(t, db, `INSERT INTO "device-management".geo_fences (id,tenant_id,token,geometry)
		VALUES (?,?,'room-drill','{}')`, base, tenant)
	mustExec(t, db, `INSERT INTO "device-management".room_fences (tenant_id,building_id,space_key,fence_id,token)
		VALUES (?,?,'hall',?,'room-drill')`, tenant, base, base)
	mustExec(t, db, `INSERT INTO "device-management".placements
		(tenant_id,building_id,created_at,updated_at,device_id,device_token,floor_key,space_key,x_mm,y_mm,z_mm,updated_by)
		VALUES (?,?,now(),now(),?,?,'ground','hall',0,0,0,'drill')`, tenant, base, base+3, tenant+"-dev")
	mustExec(t, db, `INSERT INTO "device-management".building_picture_deletions
		(tenant_id,picture_id,token,sha256,object_ref,size_bytes) VALUES (?,1,'old',repeat('a',64),'ref',100)`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".building_pictures
		(tenant_id,building_id,created_at,token,status,sha256,size_bytes,width_px,height_px,object_ref,created_by)
		VALUES (?,?,now(),'plan','READY',repeat('a',64),100,1,1,'drill','drill')`, tenant, base)
	mustExec(t, db, `INSERT INTO "device-management".gateway_bindings
		(tenant_id, device_token, device_id, generation) VALUES (?, ?, ?, 1)`, tenant, tenant+"-dev", base+3)
	// One current raise through the legacy writer, plus a previous cycle
	// with the same ID in both tenants to exercise the composite cascade.
	mustExec(t, db, `INSERT INTO "device-management".alarms
		(tenant_id, token, originator_type, originator_id, alarm_key, metric_key, severity, state, raised_time)
		VALUES (?, 'drill-alarm', 'device', ?, 'hot', 'temperature', 'MAJOR', 'ACTIVE', now())`, tenant, base+3)
	// Also sweep a detached owner awaiting cleanup after its last cycle.
	mustExec(t, db, `INSERT INTO "device-management".alarm_cycle_owners
        (tenant_id, alarm_id, live_alarm_id) VALUES (?, ?, NULL)`, tenant, -base)
	mustExec(t, db, `INSERT INTO "device-management".alarm_cycles
		(tenant_id, cycle_id, alarm_id, alarm_token, originator_type, originator_id, alarm_key, metric_key, severity, raised_at)
		SELECT tenant_id, '00000000-0000-4000-8000-000000000001', id, token, originator_type, originator_id,
		       alarm_key, metric_key, severity, raised_time - interval '2 days'
		FROM "device-management".alarms WHERE tenant_id = ? AND token = 'drill-alarm'`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".alarm_cycle_milestones
		(tenant_id, cycle_id, kind, occurred_at)
		VALUES (?, '00000000-0000-4000-8000-000000000001', 'CLEAR', now() - interval '1 day')`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".alarm_assignment_changes
		(tenant_id, cycle_id, revision, actor_membership_id, new_membership_id, changed_at)
		VALUES (?, '00000000-0000-4000-8000-000000000001', 1, 11, 12, now() - interval '2 days')`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".device_esim (tenant_id, device_id, eid, source, observed_at)
	             VALUES (?, ?, '89049032123451234512345678901235', 'DEVICE_REPORT', now())`, tenant, base+3)
	mustExec(t, db, `INSERT INTO "device-management".edge_agents
	               (tenant_id, device_id, version, os, arch, started_at, reported_at, every_seconds,
	                backlog_events, backlog_bytes, dropped_events, commands_enabled, waiting_commands, store_id)
	             VALUES (?, ?, '2.1.0', 'linux', 'arm64', now(), now(), 60, 0, 0, 0, true, 0,
	                     '00000000-0000-4000-8000-000000000001')`, tenant, base+3)
	mustExec(t, db, `INSERT INTO "device-management".delegated_alarm_proposals
	               (created_at, expires_at, tenant_id, token, membership, customer, request_id, principal, session_id, digest, terms)
	             VALUES (now(), now() + interval '15 minutes', ?, 'shared-proposal', 'shared-member',
	                     'shared-customer', 'shared-request', ?, 'session', 'digest', '{}')`, tenant, tenant+"-proposer")
	mustExec(t, db, `INSERT INTO "device-management".delegated_alarm_decisions
	               (tenant_id, proposal_token, decision, actor, digest, decided_at, effect_ref)
	             VALUES (?, 'shared-proposal', 'REJECTED', ?, 'digest', now(), '')`, tenant, tenant+"-reviewer")
	mustExec(t, db, `INSERT INTO "device-management".effect_permits
	               (tenant_id, tenant_epoch, effect_id, device_id, device_token, device_generation, request_hash,
	                writer, point, state, owner, generation, evidence_kind, evidence_ref, created_at)
	             VALUES (?, TIMESTAMPTZ '0001-01-01 00:00:00+00', 'drill-effect', ?, ?, 0, decode(repeat('ab', 32), 'hex'),
	                     'command', 'handoff', 'exposed', 'drill-worker', 1, '', '', now())`, tenant, base+3, tenant+"-dev")
	mustExec(t, db, `INSERT INTO "device-management".device_token_tombstones
	               (tenant_id, token, deleted_at, strict_mqtt, awaiting_session_end, recovery_fingerprint)
	             VALUES (?, 'shared-token', now(), false, false, '')`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".device_token_incarnations
	               (tenant_id, token, generation)
	             VALUES (?, 'shared-token', 1)`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".device_certificate_resets
	               (tenant_id, device_id, requested_at)
	             VALUES (?, ?, now())`, tenant, base+3)
	mustExec(t, db, `INSERT INTO "device-management".device_credentials
	               (id, tenant_id, token, device_id, credential_type, credential_id)
	             VALUES (?, ?, ?, ?, 'token', ?)`,
		base+4, tenant, tenant+"-cred", base+3, tenant+"-cid")
	// A PROTECTED device profile, with its policy, a pending loosening and a break-glass
	// record. The guard triggers refuse deleting a protected profile, so this proves the
	// sweep's foreign-key order removes the policy (a child of the profile) first and the
	// profile then deletes. The version and the type binding are written BEFORE the policy,
	// because the triggers would refuse them afterwards.
	mustExec(t, db, `INSERT INTO "device-management".device_profiles (id, tenant_id, token, active_version)
	             VALUES (?, ?, ?, 1)`, base+5, tenant, tenant+"-profile")
	mustExec(t, db, `INSERT INTO "device-management".device_profile_versions (id, tenant_id, device_profile_id, version, snapshot)
	             VALUES (?, ?, ?, 1, '{}')`, base+6, tenant, base+5)
	mustExec(t, db, `INSERT INTO "device-management".device_types (id, tenant_id, token, profile_id)
	             VALUES (?, ?, ?, ?)`, base+7, tenant, tenant+"-type", base+5)
	mustExec(t, db, `INSERT INTO "device-management".intent_execution_policies (tenant_id, enabled, changed_at, changed_by)
		VALUES (?, true, now(), 'drill')`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".outcome_posts
		(tenant_id, line_id, incarnation, config_key, permit_id, decision_digest, before, after, revision, posted_at)
		VALUES (?, 1, 7, 'heat', 1, 'd', 20, 21, 1, now())`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".outcome_offers
		(tenant_id, token, version, review_digest, terms_digest, review, reviewers, expires_at, created_at)
		VALUES (?, 'trial', 1, 'd', 't', '{}', '[]', now(), now())`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".intent_offers
		(tenant_id, token, intent_token, intent_id, version, epoch, compiler_build, spec, spec_digest, approval_digest, approval_round,
		 reviewers, terms_digest, device_count, expires_at, offered_at, reviewed)
		VALUES (?, 'drill', 'drill', 1, 1, 1, 'b', '{}', 's', 'a', 1, '[]', 't', 1, now(), now(), '[]')`, tenant)
	mustExec(t, db, `INSERT INTO "device-management".intent_permits
		(id, tenant_id, intent_token, intent_id, version, epoch, compiler_build, spec, spec_digest, approval_digest, approval_round,
		 reviewers, terms_digest, device_count, expires_at, offered_at, daily_limit, started_by, started_session, started_at)
		VALUES (?, ?, 'drill', 1, 1, 1, 'b', '{}', 's', 'a', 1, '[]', 't', 1, now(), now(), 1, 'drill', 'drill', now())`, base+11, tenant)
	mustExec(t, db, `INSERT INTO "device-management".intent_permit_devices (tenant_id, permit_id, device_id, incarnation, token)
		VALUES (?, ?, 1, 1, 'drill')`, tenant, base+11)
	mustExec(t, db, `INSERT INTO "device-management".automation_review_policies (id, tenant_id, device_profile_id, required, updated_by)
	             VALUES (?, ?, ?, true, 'drill')`, base+8, tenant, base+5)
	mustExec(t, db, `INSERT INTO "device-management".automation_review_policy_changes
	               (id, tenant_id, token, device_profile_id, base_revision, proposed, proposed_by, state)
	             VALUES (?, ?, ?, ?, 1, '{"required":false}', 'drill', 'PENDING')`, base+9, tenant, tenant+"-change", base+5)
	mustExec(t, db, `INSERT INTO "device-management".automation_review_break_glass
	               (id, tenant_id, device_profile_id, action, target, reason, actor, amr, txid)
	             VALUES (?, ?, ?, 'ROLLBACK', '1', 'drill', 'drill', '[]', 1)`, base+10, tenant, base+5)
	// Published versions are independent rows, not merely their live parents.
	mustExec(t, db, `INSERT INTO "device-management".asset_types (id, tenant_id, token, active_version) VALUES (?, ?, ?, 1)`, base+20, tenant, tenant+"-asset-type")
	mustExec(t, db, `INSERT INTO "device-management".asset_type_versions (id, tenant_id, asset_type_id, version, property_schema) VALUES (?, ?, ?, 1, '{}')`, base+21, tenant, base+20)
	mustExec(t, db, `INSERT INTO "device-management".entity_groups (id, tenant_id, token, member_type, membership_mode, active_version) VALUES (?, ?, ?, 'DEVICE', 'STATIC', 1)`, base+22, tenant, tenant+"-group")
	// The graph tables' deferred trigger has already written this tenant's version row; the
	// explicit upsert seeds it whether or not the trigger did, and stays one row either way.
	mustExec(t, db, `INSERT INTO "device-management".event_scope_versions (tenant_id, version) VALUES (?, ?) ON CONFLICT (tenant_id) DO UPDATE SET version = EXCLUDED.version`, tenant, tenant+"-scope")
	mustExec(t, db, `INSERT INTO "device-management".entity_group_versions (id, tenant_id, entity_group_id, version, selector, member_type, selector_schema) VALUES (?, ?, ?, 1, 'true', 'DEVICE', 1)`, base+23, tenant, base+22)
	mustExec(t, db, `INSERT INTO "device-management".geo_fence_set_versions (id, tenant_id, version, snapshot, minted_at) VALUES (?, ?, 1, '{}', now())`, base+24, tenant)
}

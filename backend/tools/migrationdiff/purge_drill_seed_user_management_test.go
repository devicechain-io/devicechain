// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || purgemeasure

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"
)

func seedTenantUserManagement(t *testing.T, db *gorm.DB, tenant string, base int) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "user-management".iam_control_shadow_receipts
		(tenant_id, incarnation, request_id, request_hash, revision)
		VALUES (?, ?, 'noop', sha256('noop'), 1)`, tenant, base)
	mustExec(t, db, `INSERT INTO "user-management".iam_control_return_confirmations
		(tenant_id, incarnation, request_id, claim_generation, epoch, actor, reason, incident, created_at)
		VALUES (?, ?, 'back', 0, 2, 'operator', 'purge', 'INC-1', now())`, tenant, base)
	mustExec(t, db, `INSERT INTO "user-management".iam_control_delivery_recovery
		(tenant_id, incarnation, epoch, request_id, target, revision, placement_group, placement_epoch,
		 proof_round, census_hash, device_floor, command_floor, reason, created_at, device_hold_ack)
		VALUES (?, ?, 1, 'held', 'ENFORCE', 1, 0, 0, 1, sha256('census'), 0, 0, 'EXCLUSION_LOST', now(), 'ack')`, tenant, base)
	mustExec(t, db, `INSERT INTO "user-management".iam_control_placement_intervals
		(tenant_id, incarnation, first_epoch, vpartition, shard_group, from_generation, protected, created_at)
		VALUES (?, ?, 1, 0, 0, 0, false, now())`, tenant, base)
	mustExec(t, db, `INSERT INTO "user-management".iam_control_activation_returns
		(tenant_id, incarnation, after_epoch, request_id, request_hash, actor, reason, created_at)
		VALUES (?, ?, 1, 'return', sha256('return'), 'operator', 'purge drill', now())`, tenant, base)
	mustExec(t, db, `INSERT INTO "user-management".iam_control_activation_requests
		(tenant_id, incarnation, placement_group, placement_epoch, epoch, revision, request_id, target,
		 expected_revision, expected_effective_revision, request_hash, actor, reason, phase, proof_round,
		 lease_generation, created_at, updated_at, finished_at)
		VALUES (?, ?, 0, 0, 1, 1, 'drill', 'SHADOW', 0, 0, sha256('request'), 'operator', 'purge drill',
		        'COMPLETE', 1, 1, now(), now(), now())`, tenant, base)
	mustExec(t, db, `INSERT INTO "user-management".iam_control_activation_receipts
		(tenant_id, incarnation, placement_group, placement_epoch, epoch, revision, request_id, target,
		 proof_round, owner, kind, subject, census_hash, evidence_hash, evidence, observed_at, created_at)
		VALUES (?, ?, 0, 0, 1, 1, 'drill', 'SHADOW', 1, 'user-management', 'RELEASE', 'store',
		        sha256('census'), sha256('decision'), 'decision', now(), now())`, tenant, base)
	mustExec(t, db, `INSERT INTO "user-management".iam_agent_policies (id, tenant_id, published_version) VALUES (?, ?, 1)`, base+20, tenant)
	mustExec(t, db, `INSERT INTO "user-management".iam_agent_policy_versions (id, tenant_id, version, document, origin, published_by) VALUES (?, ?, 1, '{}', 'TENANT', 'drill')`, base+21, tenant)
	mustExec(t, db, `INSERT INTO "user-management".iam_memberships (id, identity_id, tenant_id)
	             VALUES (?, ?, ?)`, base+5, sharedIdentityID, tenant)
	mustExec(t, db, `INSERT INTO "user-management".iam_favourites (tenant_id, membership_id, kind, page_key, record_id)
	             VALUES (?, ?, 'PAGE', 'home', 0)`, tenant, base+5)
	mustExec(t, db, `INSERT INTO "user-management".iam_idp_connections (id, token, name, kind, protocol, issuer, client_id)
	             VALUES (?, ?, 'SAML', 'tenant', 'saml', 'https://idp.example/entity', '')`, base+22, "saml-"+tenant)
	mustExec(t, db, `INSERT INTO "user-management".iam_idp_connection_tenants (connection_id, tenant_id) VALUES (?, ?)`, base+22, tenant)
	mustExec(t, db, `INSERT INTO "user-management".iam_scim_directories (id, connection_id, tenant_id, tenant_incarnation)
	             VALUES (?, ?, ?, ?)`, base+23, base+22, tenant, base)
	mustExec(t, db, `INSERT INTO "user-management".iam_scim_tokens
	             (directory_id, tenant_id, digest, key_id, created_at, expires_at, created_by)
	             VALUES (?, ?, ?, 'drill', now(), now() + interval '1 hour', 'drill')`, base+23, tenant, "drill-"+tenant)
	mustExec(t, db, `INSERT INTO "user-management".iam_identities (id, email, password_hash)
	             VALUES (?, ?, '')`, base+24, tenant+"@example.com")
	mustExec(t, db, `INSERT INTO "user-management".iam_scim_users
	             (id, directory_id, tenant_id, external_id, identity_id, user_name, display_name, active, version, created_at, updated_at)
	             VALUES (?, ?, ?, 'subject', ?, ?, 'Drill', true, 1, now(), now())`, "user-"+tenant, base+23, tenant, base+24, tenant+"@example.com")
	mustExec(t, db, `INSERT INTO "user-management".iam_scim_groups
	             (id, directory_id, tenant_id, display_name, external_id, version, created_at, updated_at)
	             VALUES (?, ?, ?, 'Drill', '', 1, now(), now())`, "group-"+tenant, base+23, tenant)
	mustExec(t, db, `INSERT INTO "user-management".iam_scim_group_members
	             (group_id, user_id, directory_id, tenant_id) VALUES (?, ?, ?, ?)`, "group-"+tenant, "user-"+tenant, base+23, tenant)
	mustExec(t, db, `INSERT INTO "user-management".iam_saml_connections (connection_id, tenant_id, tenant_incarnation)
	             VALUES (?, ?, ?)`, base+22, tenant, base)
	mustExec(t, db, `INSERT INTO "user-management".iam_saml_certificates
		(connection_id, tenant_id, fingerprint, key_digest, certificate, not_before, not_after, state, staged_at, staged_by)
		VALUES (?, ?, 'f', 'k', 'pem', now(), now(), 'staged', now(), 'drill')`, base+22, tenant)
	mustExec(t, db, `INSERT INTO "user-management".iam_saml_assertions (connection_id, tenant_id, assertion_id, expires_at)
		VALUES (?, ?, 'a', now())`, base+22, tenant)
	mustExec(t, db, `INSERT INTO "user-management".iam_membership_tenant_roles (membership_id, role_id)
	             VALUES (?, ?)`, base+5, sharedRoleID)
}

func seedSharedUserManagement(t *testing.T, db *gorm.DB) {
	t.Helper()
	mustExec(t, db, `INSERT INTO "user-management".iam_identities (id, email, password_hash)
	             VALUES (?, 'shared@example.com', 'x')`, sharedIdentityID)
	mustExec(t, db, `INSERT INTO "user-management".iam_roles (id, token, scope)
	             VALUES (?, 'drill-role', 'tenant')`, sharedRoleID)
}

func assertSharedUserManagement(t *testing.T, db *gorm.DB) {
	t.Helper()
	assert.Equal(t, int64(1), count(t, db, `"user-management".iam_identities`, "id = ?", sharedIdentityID),
		"the purge deleted a PERSON because one of their tenants was removed")
	assert.Equal(t, int64(1), count(t, db, `"user-management".iam_roles`, "id = ?", sharedRoleID),
		"the purge deleted an instance-wide role")
}

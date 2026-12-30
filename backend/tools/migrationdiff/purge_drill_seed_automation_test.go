// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration || purgemeasure

package main

import (
	"fmt"
	"testing"

	"gorm.io/gorm"
)

func seedTenantAutomation(t *testing.T, db *gorm.DB, tenant string, base int) {
	t.Helper()
	// An intent, its published version and its journal entry (automation). None has a foreign
	// key, so each is reached by its own tenant column.
	mustExec(t, db, `INSERT INTO "automation".intents (id, created_at, updated_at, tenant_id, token, name, owner, lifecycle, epoch, published_version) VALUES (?, now(), now(), ?, ?, 'drill', 'drill', 'SHADOW', 1, 1)`, base+30, tenant, tenant+"-intent")
	mustExec(t, db, `INSERT INTO "automation".intent_versions (id, created_at, tenant_id, intent_id, version, spec, spec_digest, spec_schema, compiler_build, group_token, group_version, point_key, class, published_by) VALUES (?, now(), ?, ?, 1, '{}', 'sha256:drill', 1, 'drill', 'g', 1, 'k', 'SCHEDULE', 'drill')`, base+31, tenant, base+30)
	mustExec(t, db, `INSERT INTO "automation".intent_authorship (tenant_id, intent_id, version, draft_authors, authors)
		VALUES (?, ?, 0, ?, NULL), (?, ?, 1, NULL, ?)`, tenant, base+30, fmt.Sprintf("sha256:drill\n[%q]", tenant+"@example.test"), tenant, base+30, fmt.Sprintf("[%q]", tenant+"@example.test"))
	mustExec(t, db, `INSERT INTO "automation".intent_events (id, tenant_id, intent_id, at, kind, actor) VALUES (?, ?, ?, now(), 'CREATED', ?)`, base+32, tenant, base+30, tenant+"@example.test")
	mustExec(t, db, `INSERT INTO "automation".intent_runtime (intent_id, tenant_id, next_due_at) VALUES (?, ?, now())`, base+30, tenant)
	mustExec(t, db, `INSERT INTO "automation".intent_plans (id, tenant_id, intent_id, version, epoch, claim_gen, mode, evaluated_at, inputs_digest, observation_digest, compiler_build, counts) VALUES (?, ?, ?, 1, 1, 1, 'SHADOW', now(), 'sha256:drill', 'sha256:drill', 'drill', '{}')`, base+33, tenant, base+30)
	mustExec(t, db, `INSERT INTO "automation".intent_evaluation_events
	               (id, tenant_id, intent_id, at, kind, code, epoch, claim_gen, version)
	             VALUES (?, ?, ?, now(), 'STATUS', 'SATISFIED', 1, 1, 1)`, base+34, tenant, base+30)
	mustExec(t, db, `INSERT INTO "automation".intent_prune_queue (intent_id, tenant_id, due_at, journal_from)
	             VALUES (?, ?, now(), now())`, base+30, tenant)
	mustExec(t, db, `INSERT INTO "automation".intent_configuration_counts
	               (tenant_id, intent_id, requested_at, next_eligible_at, epoch, version)
	             VALUES (?, ?, now(), now(), 1, 1)`, tenant, base+30)
	mustExec(t, db, `INSERT INTO "automation".intent_actuation_policies
	               (tenant_id, enabled, generation, installation, changed_at, changed_by)
	             VALUES (?, true, 1, 'drill', now(), 'policy@example.test')`, tenant)
	mustExec(t, db, `INSERT INTO "automation".intent_promotions (tenant_id, digest, evidence, reviews)
	             VALUES (?, 'sha256:promotion-drill', '{}', '[]')`, tenant)
	mustExec(t, db, `INSERT INTO "automation".outcome_runtime (tenant_id, claim_gen, claim_until, due_at, state)
		VALUES (?, 1, now(), now(), '{}')`, tenant)
	mustExec(t, db, `INSERT INTO "automation".outcome_versions
		(tenant_id, token, version, spec, spec_digest, compiler_build, published_by, published_at)
		VALUES (?, 'room', 1, '{}', 'sha256:rule', 'drill', 'author', now())`, tenant)
	mustExec(t, db, `INSERT INTO "automation".outcome_decisions
		(tenant_id, digest, token, version, evaluated_at, evidence, action, reason)
		VALUES (?, 'sha256:decision', 'room', 1, now(), '{}', 'HOLD', '')`, tenant)
	mustExec(t, db, `INSERT INTO "automation".outcome_approvals
		(tenant_id, digest, decision_digest, evidence, reviews)
		VALUES (?, 'sha256:approval', 'sha256:decision', '{}', '[]')`, tenant)
	mustExec(t, db, `INSERT INTO "automation".agent_proposals
	               (tenant_id, token, request_id, effect_token, kind, state, payload, target_set, dependencies, digest, impact,
	                target_count, proposer_sub, proposer_client, client_attested, policy_version, required_approvals, approvals, revision, reasons, expires_at)
	             VALUES (?, 'agp_drill', 'r1', 'agp_effect', 'INTENT_PUBLISH', 'REJECTED', '{}', '[]', '{}', 'sha256:drill', 'NORMAL',
	                0, 'person@example.test', 'drill-agent', true, 1, 1, '[]', 0, '[]', now())`, tenant)
}

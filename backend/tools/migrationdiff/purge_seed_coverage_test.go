// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// seededLocation is one place seedTenant writes, with how many rows it puts there.
type seededLocation struct {
	label, table, where string
	rows                int64
}

// tenantRowCounts is every seeded location. The row count is carried per location rather
// than assumed to be one, so a location seeded with several rows cannot quietly pass an
// assertion written for a single one.
func tenantRowCounts() []seededLocation {
	return []seededLocation{
		{"device-management.tenant_usage_inventory", `"device-management".tenant_usage_inventory`, "tenant_id = ?", 1},
		{"command-delivery.command_units", `"command-delivery".command_units`, "tenant_id = ?", 1},
		{"command-delivery.control_activation_identities", `"command-delivery".control_activation_identities`, "tenant_id = ?", 1},
		{"device-management.unit_replacements", `"device-management".unit_replacements`, "tenant_id = ?", 1},
		{"command-delivery.unit_admission_gates", `"command-delivery".unit_admission_gates`, "tenant_id = ?", 1},
		{"update-management.control_issuer_fences", `"update-management".control_issuer_fences`, "tenant_id = ?", 1},
		{"update-management.control_issuer_receipts", `"update-management".control_issuer_receipts`, "tenant_id = ?", 1},
		{"update-management.control_issuer_work", `"update-management".control_issuer_work`, "tenant_id = ?", 1},
		{"update-management.unit_admission_gates", `"update-management".unit_admission_gates`, "tenant_id = ?", 1},
		{"command-delivery.command_dispatch_gates", `"command-delivery".command_dispatch_gates`, "tenant_id = ?", 1},
		{"command-delivery.command_dispatch_reservations", `"command-delivery".command_dispatch_reservations`, "tenant_id = ?", 1},
		{"command-delivery.control_handoff_receipts", `"command-delivery".control_handoff_receipts`, "tenant_id = ?", 1},
		{"command-delivery.control_activation_undo", `"command-delivery".control_activation_undo`, "tenant_id = ?", 1},
		{"command-delivery.control_activation_aborts", `"command-delivery".control_activation_aborts`, "tenant_id = ?", 1},
		{"command-delivery.control_delivery_holds", `"command-delivery".control_delivery_holds`, "tenant_id = ?", 1},
		{"command-delivery.control_external_route_history", `"command-delivery".control_external_route_history`, "tenant_id = ?", 1},
		{"command-delivery.control_http_pull_exclusions", `"command-delivery".control_http_pull_exclusions`, "tenant_id = ?", 1},
		{"command-delivery.control_route_exclusions", `"command-delivery".control_route_exclusions`, "tenant_id = ?", 1},
		{"command-delivery.control_activation_releases", `"command-delivery".control_activation_releases`, "tenant_id = ?", 1},
		{"command-delivery.tenant_usage_command_stripes", `"command-delivery".tenant_usage_command_stripes`, "tenant_id = ?", 1},
		{"command-delivery.tenant_usage_commands", `"command-delivery".tenant_usage_commands`, "tenant_id = ?", 1},
		{"event-management.tenant_usage_dimensions", `"event-management".tenant_usage_dimensions`, "tenant_id = ?", 2},
		{"ai-inference.tenant_usage_ai_receipts", `"ai-inference".tenant_usage_ai_receipts`, "tenant_id = ?", 1},
		{"outbound-connectors.tenant_usage_connector_receipts", `"outbound-connectors".tenant_usage_connector_receipts`, "tenant_id = ?", 1},
		{"device-management.asset_types", `"device-management".asset_types`, "tenant_id = ?", 1},
		{"device-management.delegated_alarm_proposals", `"device-management".delegated_alarm_proposals`, "tenant_id = ?", 1},
		{"device-management.delegated_alarm_decisions", `"device-management".delegated_alarm_decisions`, "tenant_id = ?", 1},
		{"device-management.asset_type_versions", `"device-management".asset_type_versions`, "tenant_id = ?", 1},
		{"device-management.entity_groups", `"device-management".entity_groups`, "tenant_id = ?", 1},
		{"device-management.entity_group_versions", `"device-management".entity_group_versions`, "tenant_id = ?", 1},
		{"device-management.event_scope_versions", `"device-management".event_scope_versions`, "tenant_id = ?", 1},
		{"device-management.geo_fence_set_versions", `"device-management".geo_fence_set_versions`, "tenant_id = ?", 1},
		{"dashboard-management.dashboards", `"dashboard-management".dashboards`, "tenant_id = ?", 1},
		{"dashboard-management.dashboard_versions", `"dashboard-management".dashboard_versions`, "tenant_id = ?", 1},
		{"outbound-connectors.connectors", `"outbound-connectors".connectors`, "tenant_id = ?", 1},
		{"outbound-connectors.connector_versions", `"outbound-connectors".connector_versions`, "tenant_id = ?", 1},
		{"user-management.iam_agent_policies", `"user-management".iam_agent_policies`, "tenant_id = ?", 1},
		{"device-management.control_activation_identities", `"device-management".control_activation_identities`, "tenant_id = ?", 1},
		{"device-management.control_activation_undo", `"device-management".control_activation_undo`, "tenant_id = ?", 1},
		{"device-management.control_activation_aborts", `"device-management".control_activation_aborts`, "tenant_id = ?", 1},
		{"device-management.control_delivery_holds", `"device-management".control_delivery_holds`, "tenant_id = ?", 1},
		{"device-management.control_route_exclusions", `"device-management".control_route_exclusions`, "tenant_id = ?", 1},
		{"device-management.control_activation_releases", `"device-management".control_activation_releases`, "tenant_id = ?", 1},
		{"device-management.control_hold_intents", `"device-management".control_hold_intents`, "tenant_id = ?", 1},
		{"user-management.iam_control_shadow_receipts", `"user-management".iam_control_shadow_receipts`, "tenant_id = ?", 1},
		{"user-management.iam_control_activation_returns", `"user-management".iam_control_activation_returns`, "tenant_id = ?", 1},
		{"user-management.iam_control_delivery_recovery", `"user-management".iam_control_delivery_recovery`, "tenant_id = ?", 1},
		{"user-management.iam_control_placement_intervals", `"user-management".iam_control_placement_intervals`, "tenant_id = ?", 1},
		{"user-management.iam_control_activation_requests", `"user-management".iam_control_activation_requests`, "tenant_id = ?", 1},
		{"user-management.iam_control_activation_receipts", `"user-management".iam_control_activation_receipts`, "tenant_id = ?", 1},
		{"user-management.iam_agent_policy_versions", `"user-management".iam_agent_policy_versions`, "tenant_id = ?", 1},

		{"device-management.area_types", `"device-management".area_types`, "tenant_id = ?", 1},
		{"device-management.areas", `"device-management".areas`, "tenant_id = ?", 1},
		{"device-management.device_esim", `"device-management".device_esim`, "tenant_id = ?", 1},
		{"device-management.devices", `"device-management".devices`, "tenant_id = ?", 1},
		{"device-management.effect_permits", `"device-management".effect_permits`, "tenant_id = ?", 1},
		{"device-management.device_token_tombstones", `"device-management".device_token_tombstones`, "tenant_id = ?", 1},
		{"device-management.device_token_incarnations", `"device-management".device_token_incarnations`, "tenant_id = ?", 2},
		{"device-management.device_certificate_resets", `"device-management".device_certificate_resets`, "tenant_id = ?", 1},
		{"device-management.device_credentials", `"device-management".device_credentials`, "tenant_id = ?", 1},
		{"device-management.device_profiles", `"device-management".device_profiles`, "tenant_id = ?", 1},
		{"device-management.device_profile_versions", `"device-management".device_profile_versions`, "tenant_id = ?", 1},
		{"device-management.device_types", `"device-management".device_types`, "tenant_id = ?", 1},
		{"device-management.automation_review_policies", `"device-management".automation_review_policies`, "tenant_id = ?", 1},
		{"device-management.automation_review_policy_changes", `"device-management".automation_review_policy_changes`, "tenant_id = ?", 1},
		{"device-management.automation_review_break_glass", `"device-management".automation_review_break_glass`, "tenant_id = ?", 1},
		{"event-processing.device_rosters", `"event-processing".device_rosters`, "tenant = ?", 1},
		{"user-management.iam_memberships", `"user-management".iam_memberships`, "tenant_id = ?", 1},
		{"event-management.measurement_events", `"event-management".measurement_events`, "tenant_id = ?", 3},
		{"event-management.failed_event_records", `"event-management".failed_event_records`, "tenant_id = ?", 2},
		{"event-management.replay_budgets", `"event-management".replay_budgets`, "tenant_id = ?", 1},
		{"event-management.replay_items", `"event-management".replay_items`, "tenant_id = ?", 1},
		{"event-management.replay_jobs", `"event-management".replay_jobs`, "tenant_id = ?", 1},
		{"event-management.replay_receipts", `"event-management".replay_receipts`, "tenant_id = ?", 1},
		{"event-management.replay_quota_accounts", `"event-management".replay_quota_accounts`, "tenant_id = ?", 1},
		{"event-management.replay_quota_registrations", `"event-management".replay_quota_registrations`, "tenant_id = ?", 1},
		{"event-management.replay_quota_reservations", `"event-management".replay_quota_reservations`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_inventories", `"event-management".replay_coverage_inventories`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_owners", `"event-management".replay_coverage_owners`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_routes", `"event-management".replay_coverage_routes`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_proofs", `"event-management".replay_coverage_proofs`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_replicas", `"event-management".replay_coverage_replicas`, "tenant_id = ?", 1},
		{"event-management.replay_coverage_replica_routes", `"event-management".replay_coverage_replica_routes`, "tenant_id = ?", 2},
		{"event-management.tenant_usage_coverage_generations", `"event-management".tenant_usage_coverage_generations`, "tenant_id = ?", 1},
		{"event-management.tenant_usage_coverage_hours", `"event-management".tenant_usage_coverage_hours`, "tenant_id = ?", 1},
		{"event-management.tenant_usage_coverage_receipts", `"event-management".tenant_usage_coverage_receipts`, "tenant_id = ?", 1},
		{"automation.intents", `automation.intents`, "tenant_id = ?", 1},
		{"automation.intent_authorship", `automation.intent_authorship`, "tenant_id = ?", 2},
		{"automation.intent_versions", `automation.intent_versions`, "tenant_id = ?", 1},
		{"automation.intent_events", `automation.intent_events`, "tenant_id = ?", 1},
		{"automation.intent_runtime", `automation.intent_runtime`, "tenant_id = ?", 1},
		{"automation.intent_plans", `automation.intent_plans`, "tenant_id = ?", 1},
		{"automation.intent_evaluation_events", `automation.intent_evaluation_events`, "tenant_id = ?", 1},
		{"automation.intent_prune_queue", `automation.intent_prune_queue`, "tenant_id = ?", 1},
		{"automation.intent_configuration_counts", `automation.intent_configuration_counts`, "tenant_id = ?", 1},
		{"automation.intent_actuation_policies", `automation.intent_actuation_policies`, "tenant_id = ?", 1},
		{"automation.intent_promotions", `automation.intent_promotions`, "tenant_id = ?", 1},
	}
}

// Drill exemptions never change what the purge erases. Keep the limits of the
// seeded proof explicit. New tables need a seeded assertion or an individually
// reviewed reason here. Published versions must always be seeded.
const (
	migrationTable             = "Migration bookkeeping has no tenant rows."
	purgeTombstone             = "Erasure tombstone intentionally survives; exercised by the purge fence tests."
	sharedJournal              = "Shared redaction mechanism; the drill asserts user-management and device-management journals separately."
	separateDrillAssertion     = "Seeded and asserted separately by the drill as shared identity/role or transitive join data."
	indirectTable              = "No direct tenant column; catalog classification and its exemption/FK rules remain the coverage gate."
	representedTenantPredicate = "Not seeded in this drill: ordinary tenant-column erasure is represented by devices; catalog classification remains enforced."
)

var purgeSeedExemptions = map[string]string{
	"device-state.dropped_measurements":                          representedTenantPredicate,
	"device-state.latest_measurement_texts":                      representedTenantPredicate,
	"device-state.latest_measurements":                           representedTenantPredicate,
	"device-state.purged_tenants":                                purgeTombstone,
	"device-state.projection_affinity_bootstrap":                 indirectTable,
	"device-state.projection_affinity_bucket_checkpoints":        indirectTable,
	"device-state.projection_affinity_bucket_leases":             indirectTable,
	"device-state.projection_affinity_relay_leases":              indirectTable,
	"device-state.projection_affinity_relay_progress":            indirectTable,
	"device-state.projection_affinity_worker_leases":             indirectTable,
	"device-state.projection_affinity_source_dedup":              representedTenantPredicate,
	"device-state.projection_affinity_source_dispositions":       representedTenantPredicate,
	"ai-inference.ai_function_assignments":                       representedTenantPredicate,
	"ai-inference.ai_inference_buckets":                          representedTenantPredicate,
	"ai-inference.ai_inference_migrations":                       migrationTable,
	"ai-inference.ai_provider_tenant_grants":                     representedTenantPredicate,
	"ai-inference.ai_provider_tier_grants":                       indirectTable,
	"ai-inference.ai_providers":                                  indirectTable,
	"ai-inference.audit_events":                                  sharedJournal,
	"ai-inference.purged_tenants":                                purgeTombstone,
	"ai-inference.secrets":                                       representedTenantPredicate,
	"automation.audit_events":                                    sharedJournal,
	"automation.automation_migrations":                           migrationTable,
	"automation.purged_tenants":                                  purgeTombstone,
	"command-delivery.command_shadow_boots":                      "Instance-wide boot identity seeded once and checked after purge in the shared-row assertions.",
	"command-delivery.command_shadow_brokers":                    "Instance-wide generation with a checked NULL tenant marker. TestClaimsV20CDBrokerRegistrationPostgres checks survival.",
	"command-delivery.command_shadow_publishers":                 "Instance-wide publisher pins seeded and checked alongside their parent boots.",
	"command-delivery.command_shadow_observations":               "Instance-wide boot observations seeded once and checked after purge in the shared-row assertions.",
	"command-delivery.audit_events":                              sharedJournal,
	"command-delivery.agent_actuation_fences":                    representedTenantPredicate,
	"command-delivery.agent_proposals":                           representedTenantPredicate,
	"command-delivery.campaign_cycles":                           representedTenantPredicate,
	"command-delivery.campaign_elements":                         representedTenantPredicate,
	"command-delivery.campaigns":                                 representedTenantPredicate,
	"command-delivery.command_batches":                           representedTenantPredicate,
	"command-delivery.command_delivery_migrations":               migrationTable,
	"command-delivery.commands":                                  representedTenantPredicate,
	"command-delivery.control_budget_scopes":                     representedTenantPredicate,
	"command-delivery.control_writer_admission":                  "Instance floor with a checked NULL tenant marker. The purge drill verifies survival.",
	"command-delivery.control_writer_generations":                "Instance registrations with checked NULL tenant markers. The purge drill verifies survival.",
	"command-delivery.control_activation_stages":                 representedTenantPredicate,
	"command-delivery.control_admission_journal":                 "Tenant erasure is tested with two tenants in TestControlJournalReplayAndPurgeOnPostgres.",
	"command-delivery.control_admission_policies":                "Tenant erasure is tested with two tenants in TestControlJournalReplayAndPurgeOnPostgres.",
	"command-delivery.command_control_floors":                    "Tenant erasure is tested with two tenants in TestDispatchFloorReplayAndPurgeOnPostgres.",
	"command-delivery.command_control_verdicts":                  "Tenant erasure is tested with two tenants in TestDispatchFloorReplayAndPurgeOnPostgres.",
	"command-delivery.device_gate_syncs":                         representedTenantPredicate,
	"command-delivery.device_gates":                              representedTenantPredicate,
	"command-delivery.purged_tenants":                            purgeTombstone,
	"dashboard-management.audit_events":                          sharedJournal,
	"dashboard-management.dashboard_management_migrations":       migrationTable,
	"dashboard-management.dashboard_shares":                      representedTenantPredicate,
	"dashboard-management.dashboard_share_budgets":               indirectTable,
	"dashboard-management.dashboard_share_link_audits":           representedTenantPredicate,
	"dashboard-management.dashboard_share_links":                 representedTenantPredicate,
	"dashboard-management.purged_tenants":                        purgeTombstone,
	"device-management.agent_actuation_fences":                   representedTenantPredicate,
	"device-management.agent_effect_outboxes":                    representedTenantPredicate,
	"device-management.agent_proposals":                          representedTenantPredicate,
	"device-management.alarm_cycle_suppressions":                 representedTenantPredicate,
	"device-management.alarm_dispositions":                       representedTenantPredicate,
	"device-management.alarm_suppression_windows":                representedTenantPredicate,
	"device-management.alarms":                                   representedTenantPredicate,
	"device-management.assets":                                   representedTenantPredicate,
	"device-management.audit_events":                             sharedJournal,
	"device-management.automation_reviews":                       representedTenantPredicate,
	"device-management.command_definitions":                      representedTenantPredicate,
	"device-management.control_budget_scopes":                    representedTenantPredicate,
	"device-management.control_writer_admission":                 "Instance floor with a checked NULL tenant marker. The purge drill verifies survival.",
	"device-management.control_writer_generations":               "Instance registrations with checked NULL tenant markers. The purge drill verifies survival.",
	"device-management.control_activation_stages":                representedTenantPredicate,
	"device-management.control_admission_journal":                representedTenantPredicate,
	"device-management.control_admission_policies":               representedTenantPredicate,
	"device-management.control_claim_events":                     representedTenantPredicate,
	"device-management.control_claim_heads":                      representedTenantPredicate,
	"device-management.control_claims":                           representedTenantPredicate,
	"device-management.customer_types":                           representedTenantPredicate,
	"device-management.customers":                                representedTenantPredicate,
	"device-management.detection_rule_scope_refs":                representedTenantPredicate,
	"device-management.detection_rules":                          representedTenantPredicate,
	"device-management.device_aliases":                           representedTenantPredicate,
	"device-management.device_past_revoked_serials":              representedTenantPredicate,
	"device-management.device_certificate_renewals":              "Tenant-column erasure is represented by devices. The device foreign key also cascades its renewal history.",
	"device-management.device_claims":                            representedTenantPredicate,
	"device-management.device_configuration_reports":             representedTenantPredicate,
	"device-management.device_configuration_revisions":           representedTenantPredicate,
	"device-management.device_configuration_states":              representedTenantPredicate,
	"device-management.device_credential_chain_links":            representedTenantPredicate,
	"device-management.device_management_migrations":             migrationTable,
	"device-management.device_profile_activations":               representedTenantPredicate,
	"device-management.device_replacements":                      representedTenantPredicate,
	"device-management.device_revocation_issuers":                representedTenantPredicate,
	"device-management.device_revocation_lists":                  representedTenantPredicate,
	"device-management.device_revoked_certificates":              representedTenantPredicate,
	"device-management.device_trust_anchors":                     representedTenantPredicate,
	"device-management.entity_attribute_generations":             representedTenantPredicate,
	"device-management.entity_attributes":                        representedTenantPredicate,
	"device-management.entity_group_facet_refs":                  representedTenantPredicate,
	"device-management.entity_group_memberships":                 representedTenantPredicate,
	"device-management.entity_relationship_types":                representedTenantPredicate,
	"device-management.entity_relationships":                     representedTenantPredicate,
	"device-management.facet_keys":                               representedTenantPredicate,
	"device-management.fleet_operation_contracts":                representedTenantPredicate,
	"device-management.fleet_operation_counters":                 representedTenantPredicate,
	"device-management.fleet_operation_events":                   representedTenantPredicate,
	"device-management.fleet_operation_lines":                    representedTenantPredicate,
	"device-management.fleet_operation_runtime":                  representedTenantPredicate,
	"device-management.fleet_operation_formats":                  representedTenantPredicate,
	"device-management.fleet_operation_stripes":                  representedTenantPredicate,
	"device-management.fleet_operation_waves":                    representedTenantPredicate,
	"device-management.fleet_operations":                         representedTenantPredicate,
	"device-management.fleet_scale_pace_windows":                 "Tenant-column erasure is represented by devices. The shared instance pacing row is keyed by the empty tenant and belongs to no tenant.",
	"device-management.fleet_target_snapshot_members":            representedTenantPredicate,
	"device-management.fleet_target_snapshots":                   representedTenantPredicate,
	"device-management.geo_fence_geometry_blobs":                 representedTenantPredicate,
	"device-management.geo_fences":                               representedTenantPredicate,
	"device-management.integration_device_types":                 representedTenantPredicate,
	"device-management.integration_unregistered_devices":         representedTenantPredicate,
	"device-management.integrations":                             representedTenantPredicate,
	"device-management.issued_customer_tokens":                   representedTenantPredicate,
	"device-management.issued_group_tokens":                      representedTenantPredicate,
	"device-management.maintenance_windows":                      representedTenantPredicate,
	"device-management.metric_definitions":                       representedTenantPredicate,
	"device-management.pending_attribute_repairs":                representedTenantPredicate,
	"device-management.pending_alarm_events":                     representedTenantPredicate,
	"device-management.pending_entity_deletions":                 representedTenantPredicate,
	"device-management.pending_ownership_facts":                  representedTenantPredicate,
	"device-management.pending_revocation_expansion_serials":     representedTenantPredicate,
	"device-management.pending_certificate_retirement_kicks":     representedTenantPredicate,
	"device-management.pending_revocation_expansions":            representedTenantPredicate,
	"device-management.pending_revocation_kicks":                 representedTenantPredicate,
	"device-management.pending_session_kicks":                    representedTenantPredicate,
	"device-management.profile_decoder_healths":                  representedTenantPredicate,
	"device-management.profile_decoder_samples":                  representedTenantPredicate,
	"device-management.provisioning_profiles":                    representedTenantPredicate,
	"device-management.purged_tenants":                           purgeTombstone,
	"device-management.secrets":                                  representedTenantPredicate,
	"device-management.semantic_contexts":                        representedTenantPredicate,
	"device-management.static_membership_generations":            representedTenantPredicate,
	"device-state.audit_events":                                  sharedJournal,
	"device-state.device_state_migrations":                       migrationTable,
	"device-state.device_states":                                 representedTenantPredicate,
	"device-state.latest_locations":                              representedTenantPredicate,
	"device-state.pending_ownerships":                            representedTenantPredicate,
	"event-management.alert_events":                              representedTenantPredicate,
	"event-management.analytics_surface_generation":              indirectTable,
	"event-management.audit_events":                              sharedJournal,
	"event-management.calculated_backfills":                      representedTenantPredicate,
	"event-management.entity_deletion_watermarks":                representedTenantPredicate,
	"event-management.device_token_holders":                      representedTenantPredicate,
	"event-management.event_anchors":                             representedTenantPredicate,
	"event-management.event_management_migrations":               migrationTable,
	"event-management.events":                                    representedTenantPredicate,
	"event-management.location_events":                           representedTenantPredicate,
	"event-management.purged_tenants":                            purgeTombstone,
	"event-management.replay_cutoffs":                            "Instance-wide broker stream coverage and quota holder fences have an enforced NULL tenant marker and are checked separately by the drill.",
	"event-management.rollup_levels":                             indirectTable,
	"event-management.state_change_events":                       representedTenantPredicate,
	"event-management.tenant_usage_daily":                        representedTenantPredicate,
	"command-delivery.usage_command_coverage":                    indirectTable,
	"device-management.usage_inventory_seals":                    indirectTable,
	"event-management.tenant_usage_devices":                      representedTenantPredicate,
	"event-management.tenant_usage_hourly":                       representedTenantPredicate,
	"event-management.tenant_usage_ledger":                       indirectTable,
	"event-management.tenant_usage_state":                        indirectTable,
	"event-processing.audit_events":                              sharedJournal,
	"event-processing.detect_rules":                              representedTenantPredicate,
	"event-processing.detect_snapshots":                          indirectTable,
	"event-processing.detect_stream_topology":                    indirectTable,
	"event-processing.device_attribute_deletions":                representedTenantPredicate,
	"event-processing.device_attributes":                         representedTenantPredicate,
	"event-processing.event_processing_migrations":               migrationTable,
	"event-processing.profile_actives":                           representedTenantPredicate,
	"event-processing.purged_tenants":                            purgeTombstone,
	"event-processing.rule_stat_sweeps":                          representedTenantPredicate,
	"event-processing.rule_stats":                                representedTenantPredicate,
	"notification-management.audit_events":                       sharedJournal,
	"notification-management.notification_attempts":              representedTenantPredicate,
	"notification-management.notification_channels":              representedTenantPredicate,
	"notification-management.notification_deferrals":             representedTenantPredicate,
	"notification-management.notification_management_migrations": migrationTable,
	"notification-management.notification_policies":              representedTenantPredicate,
	"notification-management.notification_rules":                 representedTenantPredicate,
	"notification-management.notification_states":                representedTenantPredicate,
	"notification-management.purged_tenants":                     purgeTombstone,
	"notification-management.secrets":                            representedTenantPredicate,
	"outbound-connectors.audit_events":                           sharedJournal,
	"outbound-connectors.lpwan_pending_acks":                     representedTenantPredicate,
	"outbound-connectors.outbound_connectors_migrations":         migrationTable,
	"outbound-connectors.purged_tenants":                         purgeTombstone,
	"outbound-connectors.secrets":                                representedTenantPredicate,
	"update-management.control_issuer_boots":                     "Instance registry with a checked NULL tenant marker. The purge drill checks survival.",
	"update-management.artifact_signatures":                      representedTenantPredicate,
	"update-management.artifact_signers":                         representedTenantPredicate,
	"update-management.artifacts":                                representedTenantPredicate,
	"update-management.device_installed_components":              representedTenantPredicate,
	"update-management.audit_events":                             sharedJournal,
	"update-management.purged_tenants":                           purgeTombstone,
	"update-management.secrets":                                  representedTenantPredicate,
	"update-management.update_assignments":                       representedTenantPredicate,
	"update-management.update_attempts":                          representedTenantPredicate,
	"update-management.ota_assignment_receipts":                  representedTenantPredicate,
	"update-management.update_management_migrations":             migrationTable,
	"update-management.update_rollout_targets":                   representedTenantPredicate,
	"update-management.update_rollouts":                          representedTenantPredicate,
	"user-management.audit_events":                               sharedJournal,
	"user-management.dead_letters":                               representedTenantPredicate,
	"user-management.iam_identities":                             separateDrillAssertion,
	"user-management.iam_control_activation_events":              representedTenantPredicate,
	"user-management.iam_control_activation_signing_keys":        "Instance-wide public keys have an enforced NULL tenant marker. The drill checks that they survive a purge.",
	"user-management.iam_control_policy_epoch_version":           "Instance-wide MVCC marker with enforced NULL tenant_id. TestClaimsV20UMCrashReplayAndTenantErasure checks it survives a purge.",
	"user-management.iam_control_admission_policy_revisions":     representedTenantPredicate,
	"user-management.iam_identity_links":                         indirectTable,
	"user-management.iam_identity_system_roles":                  indirectTable,
	"user-management.iam_idp_connection_domains":                 indirectTable,
	"user-management.iam_idp_connection_tenants":                 representedTenantPredicate,
	"user-management.iam_idp_connections":                        indirectTable,
	"user-management.iam_idp_role_mappings":                      representedTenantPredicate,
	"user-management.iam_invitations":                            representedTenantPredicate,
	"user-management.iam_membership_tenant_roles":                separateDrillAssertion,
	"user-management.iam_mfa_factors":                            indirectTable,
	"user-management.iam_mfa_recovery_codes":                     indirectTable,
	"user-management.iam_mfa_source_failures":                    indirectTable,
	"user-management.iam_oauth_clients":                          indirectTable,
	"user-management.iam_partition_config":                       indirectTable,
	"user-management.iam_roles":                                  separateDrillAssertion,
	"user-management.iam_service_account_roles":                  indirectTable,
	"user-management.iam_service_account_secrets":                indirectTable,
	"user-management.iam_service_accounts":                       representedTenantPredicate,
	"user-management.iam_sso_link_requests":                      indirectTable,
	"user-management.iam_tenant_purge_stores":                    indirectTable,
	"user-management.iam_tenant_purges":                          indirectTable,
	"user-management.iam_tenant_tiers":                           indirectTable,
	"user-management.iam_tenant_vpartition_overrides":            indirectTable,
	"user-management.iam_tenants":                                indirectTable,
	"user-management.iam_vpartition_assignments":                 indirectTable,
	"user-management.purged_tenants":                             purgeTombstone,
	"user-management.secrets":                                    representedTenantPredicate,
	"user-management.signing_keys":                               indirectTable,
	"user-management.system_settings":                            indirectTable,
	"user-management.user_management_migrations":                 migrationTable,
}

func checkPurgeSeedCoverage(tables []string, seeds []seededLocation, exemptions map[string]string) error {
	catalog := map[string]bool{}
	for _, name := range tables {
		catalog[name] = true
	}
	covered := map[string]bool{}
	for _, seed := range seeds {
		if !catalog[seed.label] || covered[seed.label] || seed.rows <= 0 || strings.TrimSpace(seed.where) == "" {
			return fmt.Errorf("invalid or stale seeded assertion for %s", seed.label)
		}
		covered[seed.label] = true
	}
	for name, reason := range exemptions {
		if !catalog[name] || covered[name] || strings.TrimSpace(reason) == "" {
			return fmt.Errorf("invalid, stale or overlapping drill exemption for %s", name)
		}
		if strings.HasSuffix(name, "_versions") {
			return fmt.Errorf("published versions must be seeded: %s", name)
		}
		covered[name] = true
	}
	var missing []string
	for name := range catalog {
		if !covered[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) != 0 {
		return fmt.Errorf("tables lack seeded purge assertions or reasoned drill exemptions: %s", strings.Join(missing, ", "))
	}
	return nil
}

func TestPurgeDrillSeedCoverage(t *testing.T) {
	all, err := filepath.Glob("golden/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	// The purge is about TENANT data. A non-tenant area (fleet) has a golden of its own that this
	// drill neither seeds nor sweeps, so it is excluded here by name rather than counted.
	var files []string
	for _, f := range all {
		isFleet := false
		for _, fa := range fleetAreas {
			if strings.TrimSuffix(filepath.Base(f), ".sql") == fa.name {
				isFleet = true
			}
		}
		if !isFleet {
			files = append(files, f)
		}
	}
	if len(all)-len(files) != len(fleetAreas) {
		t.Fatalf("expected a golden for each of the %d non-tenant area(s), got %d", len(fleetAreas), len(all)-len(files))
	}
	if len(files) != len(areas) {
		t.Fatalf("got %d golden schemas for %d areas", len(files), len(areas))
	}
	// pg_dump quotes a schema only when it must: "update-management" is quoted, automation is not.
	tableStart := regexp.MustCompile(`(?m)^CREATE TABLE (?:"([^"]+)"|([a-z_][a-z_0-9]*))\.([a-z_][a-z_0-9]*) \(`)
	var tables []string
	seenSchemas := map[string]bool{}
	for _, file := range files {
		seenSchemas[strings.TrimSuffix(filepath.Base(file), ".sql")] = true
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		matches := tableStart.FindAllStringSubmatch(string(data), -1)
		if len(matches) == 0 || len(matches) != strings.Count(string(data), "CREATE TABLE ") {
			t.Fatalf("unrecognized or empty table catalog: %s", file)
		}
		for _, m := range matches {
			tables = append(tables, m[1]+m[2]+"."+m[3])
		}
	}
	for _, area := range areas {
		if !seenSchemas[area.name] {
			t.Fatalf("missing golden schema %s", area.name)
		}
	}
	if err := checkPurgeSeedCoverage(tables, tenantRowCounts(), purgeSeedExemptions); err != nil {
		t.Fatal(err)
	}
}

func TestPurgeSeedCoverageRefusals(t *testing.T) {
	seed := seededLocation{"area.devices", `"area".devices`, "tenant_id = ?", 1}
	tests := []struct {
		name       string
		tables     []string
		seeds      []seededLocation
		exemptions map[string]string
		want       string
	}{
		{"new table", []string{"area.devices", "area.new"}, []seededLocation{seed}, nil, "area.new"},
		{"removed seed", []string{"area.devices"}, nil, nil, "area.devices"},
		{"empty reason", []string{"area.other"}, nil, map[string]string{"area.other": " "}, "area.other"},
		{"stale exemption", []string{"area.devices"}, []seededLocation{seed}, map[string]string{"area.gone": "removed"}, "area.gone"},
		{"stale seed", nil, []seededLocation{seed}, nil, "area.devices"},
		{"duplicate seed", []string{"area.devices"}, []seededLocation{seed, seed}, nil, "area.devices"},
		{"overlap", []string{"area.devices"}, []seededLocation{seed}, map[string]string{"area.devices": "redundant"}, "area.devices"},
		{"published version", []string{"area.profile_versions"}, nil, map[string]string{"area.profile_versions": "must not excuse history"}, "published versions must be seeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkPurgeSeedCoverage(tt.tables, tt.seeds, tt.exemptions)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v; want refusal naming %s", err, tt.want)
			}
		})
	}
	if err := checkPurgeSeedCoverage([]string{"area.devices", "area.other"}, []seededLocation{seed}, map[string]string{"area.other": "verified elsewhere"}); err != nil {
		t.Fatal(err)
	}
	seed.rows = 0
	if err := checkPurgeSeedCoverage([]string{"area.devices"}, []seededLocation{seed}, nil); err == nil {
		t.Fatal("zero-row seed must fail")
	}
}

// Listing a row assertion must not count as seeding the integration fixture.
func TestPurgeDrillAssertionsHaveInserts(t *testing.T) {
	const prefix = "purge_drill_seed_"
	const suffix = "_test.go"
	files, err := filepath.Glob(prefix + "*" + suffix)
	if err != nil {
		t.Fatal(err)
	}
	known := make(map[string]bool, len(areas))
	for _, area := range areas {
		known[area.name] = true
	}

	// Count only area functions actually called by seedTenant. An uncalled
	// fixture can otherwise make the assertion pass without inserting a row.
	orchestrator := purgeDrillSource(t, "purge_drill_test.go")
	calls := make(map[string]bool)
	for _, decl := range orchestrator.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "seedTenant" {
			continue
		}
		for _, stmt := range fn.Body.List {
			expr, ok := stmt.(*ast.ExprStmt)
			if !ok {
				continue
			}
			call, ok := expr.X.(*ast.CallExpr)
			if !ok {
				continue
			}
			id, ok := call.Fun.(*ast.Ident)
			if !ok || !strings.HasPrefix(id.Name, "seedTenant") {
				continue
			}
			if calls[id.Name] {
				t.Errorf("duplicate purge seed call %s", id.Name)
			}
			calls[id.Name] = true
		}
	}

	inserts := make(map[string]bool)
	for _, filename := range files {
		area := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(filename, prefix), suffix), "_", "-")
		if !known[area] {
			t.Errorf("unknown or duplicate purge seed area in %s", filename)
			continue
		}
		delete(known, area)
		fragments := 0
		for _, decl := range purgeDrillSource(t, filename).Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !strings.HasPrefix(fn.Name.Name, "seedTenant") {
				continue
			}
			fragments++
			if !calls[fn.Name.Name] {
				t.Errorf("%s is not called by seedTenant", fn.Name.Name)
			}
			delete(calls, fn.Name.Name)
			recordPurgeDrillInserts(t, fn, area, inserts)
		}
		if fragments != 1 {
			t.Errorf("%s has %d tenant seed functions, want 1", filename, fragments)
		}
	}
	for fn := range calls {
		t.Errorf("missing purge seed file for %s", fn)
	}
	for _, seed := range tenantRowCounts() {
		if !inserts[seed.label] {
			t.Errorf("%s has a row assertion but no seedTenant INSERT", seed.label)
		}
	}
}

func purgeDrillSource(t *testing.T, filename string) *ast.File {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), filename, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func recordPurgeDrillInserts(t *testing.T, fn *ast.FuncDecl, area string, inserts map[string]bool) {
	t.Helper()
	insert := regexp.MustCompile(`^INSERT INTO "([^"]+)"\.([a-z_][a-z_0-9]*)\s`)
	found := false
	ast.Inspect(fn.Body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || len(call.Args) < 3 {
			return true
		}
		name, ok := call.Fun.(*ast.Ident)
		if !ok || name.Name != "mustExec" {
			return true
		}
		literal, ok := call.Args[2].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		sql, err := strconv.Unquote(literal.Value)
		if err != nil {
			t.Fatal(err)
		}
		if m := insert.FindStringSubmatch(sql); m != nil {
			if m[1] != area {
				t.Errorf("%s seeds %s outside its area %s", fn.Name.Name, m[1]+"."+m[2], area)
			}
			inserts[m[1]+"."+m[2]] = true
			found = true
		}
		return true
	})
	if !found {
		t.Errorf("empty purge seed for %s", area)
	}
}

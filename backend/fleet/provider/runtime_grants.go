// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import "github.com/devicechain-io/dc-microservice/rdb"

// PendingIdentityTrust keeps the prepared Secret unusable by static-key
// servers, including older replicas. A snapshot of the signing key would
// outlive rotation and bypass the provider's live standing checks.
const PendingIdentityTrust = "pending-provider-identity"

// RuntimeGrants is for the provider API, without cluster observation
// writers. Generated adoption_lock columns permit row locks only.
func RuntimeGrants() []rdb.Grant {
	const s, i, u, d = rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate, rdb.PrivDelete
	return []rdb.Grant{
		{Table: rdb.MigrationTableName("fleet"), Privs: []rdb.Priv{s}},
		{Table: rdb.FenceTable, Privs: []rdb.Priv{s}},
		{Table: "audit_events", Privs: []rdb.Priv{s, i}, Sequences: true},
		{Table: "provider_project_grants", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"adoption_lock"}}},
		{Table: "provider_browser_states", Privs: []rdb.Priv{s, i, u, d}},
		{Table: "provider_placements", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{
			i: {"project_id", "id", "token", "pending", "request_id", "instance_id", "name", "tier", "pinned_https", "pinned_mqtt",
				"cluster_id", "enrollment_uid", "instance_name", "instance_uid", "https", "mqtt", "registered_at", "registered_by"},
			u: {"retired_at", "retired_by", "pending", "https", "mqtt", "confirmed_at", "confirmed_by"},
		}},
		{Table: "provider_clusters", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"adoption_lock"}}},
		{Table: "provider_instances", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"adopted"}}},
		{Table: "provider_adoption_keys", Privs: []rdb.Priv{s}},
		{Table: "provider_adoption_plans", Privs: []rdb.Priv{s, d}, Columns: map[rdb.Priv][]string{i: {"digest", "project_id", "cluster_id", "instance_id", "actor_incarnation", "expires_at"}, u: {"consumed_at"}}},
		{Table: "provider_adoptions", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{i: {"plan_digest", "project_id", "cluster_id", "enrollment_uid", "instance_id", "instance_name", "instance_uid", "generation", "actor_issuer", "actor_subject", "actor_incarnation", "actor_sid", "accepted_at"}}},
		// The instance's decisions are read and spent here, never made here.
		{Table: "provider_management_approvals", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"consumed_at"}}},
		{Table: "provider_management_authorizations", Privs: []rdb.Priv{s, i}},
		{Table: "provider_instance_operations", Privs: []rdb.Priv{s, i}, Columns: map[rdb.Priv][]string{u: {"state", "state_reason", "last_progress_at", "expires_at"}}},
		{Table: "provider_instance_operation_events", Privs: []rdb.Priv{s, i}},
		{Table: "provider_instance_operation_approvals", Privs: []rdb.Priv{s, i}, Columns: map[rdb.Priv][]string{u: {"consumed_at"}}},
		{Table: "provider_instance_operation_dispatches", Privs: []rdb.Priv{s, i}},
		{Table: "provider_instance_operation_deliveries", Privs: []rdb.Priv{s}},
		// The observer collects usage; the API only reads it.
		{Table: "provider_usage_sources", Privs: []rdb.Priv{s}},
		{Table: "provider_usage_reports", Privs: []rdb.Priv{s}},
		{Table: "provider_usage_days", Privs: []rdb.Priv{s}},
		{Table: "provider_usage_corrections", Privs: []rdb.Priv{s}},
	}
}

// RuntimeGrantsV22 is the manifest v2.2 stamped, which an upgrade from it must find. It is a
// record of that release: never edit it.
func RuntimeGrantsV22() []rdb.Grant {
	const s, i, u, d = rdb.PrivSelect, rdb.PrivInsert, rdb.PrivUpdate, rdb.PrivDelete
	return []rdb.Grant{
		{Table: rdb.MigrationTableName("fleet"), Privs: []rdb.Priv{s}},
		{Table: rdb.FenceTable, Privs: []rdb.Priv{s}},
		{Table: "audit_events", Privs: []rdb.Priv{s, i}, Sequences: true},
		{Table: "provider_project_grants", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"adoption_lock"}}},
		{Table: "provider_browser_states", Privs: []rdb.Priv{s, i, u, d}},
		{Table: "provider_clusters", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"adoption_lock"}}},
		{Table: "provider_instances", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"adopted"}}},
		{Table: "provider_adoption_keys", Privs: []rdb.Priv{s}},
		{Table: "provider_adoption_plans", Privs: []rdb.Priv{s, d}, Columns: map[rdb.Priv][]string{i: {"digest", "project_id", "cluster_id", "instance_id", "actor_incarnation", "expires_at"}, u: {"consumed_at"}}},
		{Table: "provider_adoptions", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{i: {"plan_digest", "project_id", "cluster_id", "enrollment_uid", "instance_id", "instance_name", "instance_uid", "generation", "actor_issuer", "actor_subject", "actor_incarnation", "actor_sid", "accepted_at"}}},
		// The instance's decisions are read and spent here, never made here.
		{Table: "provider_management_approvals", Privs: []rdb.Priv{s}, Columns: map[rdb.Priv][]string{u: {"consumed_at"}}},
		{Table: "provider_management_authorizations", Privs: []rdb.Priv{s, i}},
		{Table: "provider_instance_operations", Privs: []rdb.Priv{s, i}, Columns: map[rdb.Priv][]string{u: {"state", "state_reason", "last_progress_at", "expires_at"}}},
		{Table: "provider_instance_operation_events", Privs: []rdb.Priv{s, i}},
		{Table: "provider_instance_operation_approvals", Privs: []rdb.Priv{s, i}, Columns: map[rdb.Priv][]string{u: {"consumed_at"}}},
		{Table: "provider_instance_operation_dispatches", Privs: []rdb.Priv{s, i}},
		{Table: "provider_instance_operation_deliveries", Privs: []rdb.Priv{s}},
		// The observer collects usage; the API only reads it.
		{Table: "provider_usage_sources", Privs: []rdb.Priv{s}},
		{Table: "provider_usage_reports", Privs: []rdb.Priv{s}},
		{Table: "provider_usage_days", Privs: []rdb.Priv{s}},
		{Table: "provider_usage_corrections", Privs: []rdb.Priv{s}},
	}
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

// LaunchJournalGrants are the rights of the role that requests, dispatches and settles
// launches. role is a quoted identifier. It can read its evidence but cannot write it, nor
// a run's attribution: the launch guard runs with its owner's rights and takes the locks.
//
// Nothing applies these yet. The launch journal has no shipped caller, and whoever wires it
// up must connect it under a role of its own.
func LaunchJournalGrants(role string) []string {
	return []string{
		"GRANT SELECT ON provider_cluster_launches, provider_cluster_launch_events, provider_cluster_launch_evidence, cloud_identities TO " + role,
		"GRANT INSERT ON provider_cluster_launches TO " + role,
		`GRANT UPDATE (state, submission_deadline, operation_name, operation_source, operation_id, last_progress_at,
			cancelled_issuer, cancelled_subject, cancelled_incarnation, cancelled_sid, cancel_reason) ON provider_cluster_launches TO ` + role,
	}
}

// LaunchEvidenceGrants are the rights of the role that runs the writer slot and records what
// the Observer and the runners report. It can read a launch but not move it.
func LaunchEvidenceGrants(role string) []string {
	return []string{
		`GRANT SELECT, INSERT, UPDATE ON cloud_identities, writer_slots, writer_slot_transitions, cluster_observations, runs,
			state_heads, cloud_operations, import_records, manager_lease TO ` + role,
		"GRANT USAGE ON ALL SEQUENCES IN SCHEMA fleet TO " + role,
		"GRANT SELECT ON provider_cluster_launches, provider_cluster_launch_events TO " + role,
	}
}

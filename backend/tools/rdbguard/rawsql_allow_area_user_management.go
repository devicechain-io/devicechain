// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

const (
	umMigration     = "backend/services/user-management/schema/migration_"
	umAuditCapture  = "backend/services/user-management/auditstream/capture.go"
	umAuditReceiver = "backend/services/user-management/auditstream/destination.go"
	umAuditQueue    = "backend/services/user-management/auditstream/queue.go"
	umAuditWorker   = "backend/services/user-management/auditstream/worker.go"
	providerFence   = "the provider holds the lease check and migration chain in one outer transaction, so the helper cannot own or retry it"
)

var rawAllowUserManagement = rawAreaAllowList{
	sql: []siteEntry{
		// Existing migration lock sites. Pin their counts
		// so a second statement cannot inherit a reviewed exception.
		{umMigration + "control_policy_v20.go", "NewControlPolicyV20", 1, providerFence},
		{umMigration + "control_policy_v20.go", "<package-level>", 1, "bound only the lock wait of the validation step that follows the budgeted install"},
		{umMigration + "control_policy_epoch.go", "NewControlPolicyEpochGuard", 1, providerFence},
		{umMigration + "control_catalog_v20.go", "journalMigrationV20", 1, "existing journal transaction timeout"},
		{umMigration + "control_catalog_v20.go", "installJournalTable", 1, "stabilize the existing journal on replay"},
		{umMigration + "control_abort_v20.go", "NewControlAbortV20", 1, "change the receipt constraint under journalMigrationV20"},
		{umMigration + "control_receipts_v20.go", "NewControlReceiptsV20", 1, "protect the parent during journal FK installation"},
		{umMigration + "control_placement_intervals.go", "NewControlPlacementIntervals", 1, "capture placement intervals under the existing journal transaction"},

		// Instance controls operate on the singleton and its queue under system scope.
		{umAuditCapture, "beginInterval", 1, "open a tested interval on the instance singleton, whose tenant marker is always NULL."},
		{umAuditCapture, "Manager.reset", 1, "fence attempts on the paused instance singleton, constrained to NULL tenant_id."},
		{umAuditCapture, "Manager.Discard", 2, "discard the confirmed instance backlog and retire its batch sequence. Both tables constrain tenant_id to NULL."},
		{umAuditCapture, "Manager.ResetIncarnation", 2, "replace the restored instance identity on the singleton whose tenant marker is always NULL."},
		{umAuditCapture, "openCoverage", 1, "CREATE TRIGGER on the journal, which reads and writes no rows, at a journal boundary. Capture covers every tenant on purpose."},
		{umAuditCapture, "pause", 2, "DROP TRIGGER on the journal, which reads and writes no rows, and archive the closed interval. State and coverage constrain tenant_id to NULL."},
		{umAuditCapture, "verify", 1, "names the journal only to look up its trigger in the catalog, beside the instance-wide state row. It reads no journal rows."},
		{umAuditReceiver, "Manager.edit", 3, "the instance's one receiver setting and, to refuse a change while rows wait, whether the queue is empty. Both tables' tenant_id is always NULL."},
		{umAuditReceiver, "Manager.probe", 2, "the instance's one receiver setting, whose tenant_id is always NULL."},
		{"backend/services/user-management/auditstream/status.go", "Manager.Status", 2, "instance singleton, queue aggregates and bounded coverage in one snapshot. All three tables constrain tenant_id to NULL."},
		{umAuditQueue, "Batch.selectPending", 1, "ordered journal IDs only from the instance queue, whose tenant_id is always NULL."},
		{umAuditQueue, "Worker.claim", 2, "reserve an attempt or defer selection on the locked instance singleton, whose tenant_id is always NULL."},
		{umAuditQueue, "Worker.finish", 4, "conditional retry or acceptance on the singleton and exact pending IDs. Both tables constrain tenant_id to NULL."},
		{umAuditWorker, "Worker.transmit", 1, "check the attempt against the instance singleton and backlog, both constrained to NULL tenant_id."},

		// --- control-plane ---
		{
			Path: "backend/services/user-management/purge/detect.go", Func: "Detect.checkpointedPartitions", Count: 1,
			Why: "reads the partition-keyed detect snapshot table, which the purge catalog classes external " +
				"(the detect store erases it out of band) rather than tenant-scoped, through a query " +
				"constant owned by tenantpurge; system path",
		},
		{
			Path: "backend/services/user-management/identity/control_activation.go", Func: "ActivationSigner.writeKeyOnce", Count: 1,
			Why: "LOCK TABLE on the instance's activation key registry. It reads and writes no rows, and the table's tenant_id is always NULL.",
		},
		{
			Path: "backend/services/user-management/iam/control_admission_policy.go", Func: "lockControlPolicies", Count: 1,
			Why: "a fixed LOCK TABLE in SHARE ROW EXCLUSIVE mode reads and writes no rows. It serializes every reader of the revisions that goes on to append one, and waits out an append by an older pod, which takes no other lock.",
		},
		{
			Path: "backend/services/user-management/iam/control_admission_policy.go", Func: "holdControlPolicies", Count: 1,
			Why: "a fixed LOCK TABLE in SHARE mode reads and writes no rows. It keeps every append out while a release is renewed, and lets other renewals run beside it.",
		},
		{
			Path: "backend/services/user-management/iam/store.go", Func: "Store.DeleteRole", Count: 3,
			Why: "deletes the identity-, membership- and service-account-to-role join rows of the ONE role being deleted, by its " +
				"primary key, under the system context; the caller has already resolved and authorised that role " +
				"for its own plane (a catalogue role on the admin plane, the caller's own tenant role on the tenant " +
				"plane), so the statements cannot reach another tenant's rows",
		},
	},
	joins: []siteEntry{
		{Path: "backend/services/user-management/iam/agent_policy.go", Func: "Store.AgentActuationRows", Count: 1,
			Why: "matches the policy's tenant_id to the requested tenant's canonical token in iam_tenants, whose tenant key is named token"},
		{
			Path: "backend/services/user-management/iam/store.go", Func: "Store.ListTenants", Count: 1,
			Why: "control-plane: joins iam_tenant_tiers to iam_tenants by the tenant's tier id, under a system " +
				"context. Both tables are instance-scoped catalogue rows with no tenant column; the join reads " +
				"tenant and tier in one statement so a concurrent tier reassignment cannot be seen half-applied",
		},
		{
			Path: "backend/services/user-management/iam/store.go", Func: "Store.TenantByToken", Count: 1,
			Why: "control-plane: joins iam_tenant_tiers to iam_tenants by the tenant's tier id, under a system " +
				"context. Both tables are instance-scoped catalogue rows with no tenant column; the join reads " +
				"tenant and tier in one statement so a concurrent tier reassignment cannot be seen half-applied",
		},
		{
			Path: "backend/services/user-management/iam/tenant_creation.go", Func: "Store.TenantForTraffic", Count: 1,
			Why: "control-plane: joins iam_tenant_tiers to iam_tenants by the tenant's tier id, under a system " +
				"context. Both tables are instance-scoped catalogue rows with no tenant column; the join reads " +
				"tenant, tier and creation state in one statement so none of them is seen from another moment",
		},
		{
			Path: "backend/services/user-management/iam/store.go", Func: "Store.MembershipTenants", Count: 1,
			Why: "control-plane: joins iam_tenant_tiers to iam_tenants by the tenant's tier id, under a system " +
				"context, for the tenants one identity is a member of. Both tables are instance-scoped catalogue " +
				"rows with no tenant column; one statement reads the name, state and tier policy so a roster " +
				"never mixes two moments",
		},
	},
}

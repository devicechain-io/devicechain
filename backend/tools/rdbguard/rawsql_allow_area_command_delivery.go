// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

const (
	cdMigration = "backend/services/command-delivery/model/migration_"
)

var rawAllowCommandDelivery = rawAreaAllowList{
	sql: []siteEntry{
		// Existing migration lock sites. Pin their counts
		// so a second statement cannot inherit a reviewed exception.
		{cdMigration + "control_writer_admission.go", "<package-level>", 3, "runtime writer and floor functions"},
		{cdMigration + "unit_admission.go", "NewUnitAdmissionSchema", 1, "local timeout for creation of the new gates table"},
		{cdMigration + "control_owner_v20.go", "commandMigrationV20", 1, "existing command catalog transaction timeout"},
		{cdMigration + "control_owner_v20.go", "NewCommandOwnerV20", 1, "verify both new owner tables together"},
		{cdMigration + "control_external_history.go", "NewControlExternalHistorySchema", 1, "create, comment and verify a new table under one lock, which no released pod writes"},
		{cdMigration + "control_recovery.go", "NewControlRecoverySchema", 1, "verify the new recovery tables together"},
		{cdMigration + "control_route_exclusions.go", "NewControlRouteExclusionSchema", 1, "verify the new route exclusion table"},

		{
			Path: "backend/services/command-delivery/model/control_activation.go", Func: "legacyDispatchGuardDormant", Count: 1,
			Why: "readiness and activation inspect only PostgreSQL trigger and function metadata to verify the " +
				"v1.16 dispatch guard stays disabled with its frozen source. The command and verdict table names identify catalog entries",
		},
		{
			Path: "backend/services/command-delivery/model/control_activation.go", Func: "Api.CommandGrantsClear", Count: 1,
			Why: "the PostgreSQL SHARE lock on commands waits out in-flight claimers and reads no rows. " +
				"The subsequent SENT count uses Model(&Command{}) with the tenant predicate",
		},
		{
			Path: "backend/services/command-delivery/model/usage_commands.go", Func: "sealUsageCommands", Count: 1,
			Why: "the instance-wide accepted-command seal: a table lock, taken only when the single coverage " +
				"row says a new day is due, drains in-flight admissions before that row is advanced. Its trigger folds " +
				"writer counts grouped by tenant and day. The report reads totals under tenant scope.",
		},
		{
			Path: "backend/services/command-delivery/model/usage_commands.go", Func: "foldUsageCommands", Count: 1,
			Why: "one bounded batch of the instance-wide seal, under a system context: it moves closed-day writer " +
				"stripes into the per-tenant totals, grouped and keyed by (tenant_id, day), and touches no day after " +
				"the drained boundary. Readers see totals only through the tenant-scoped report.",
		},
		{
			Path: "backend/services/command-delivery/model/control_floor_batch.go", Func: "Api.syncEnforcingFloors", Count: 2,
			Why: "orders the overdue enforcing tenant IDs of one shard's database, then rechecks a claimed page in a new snapshot. " +
				"The floor joins bind the tenant and the owner's placement and erasure epochs, and both return only tenant IDs",
		},
		{
			Path: "backend/services/command-delivery/model/control_floor_batch.go", Func: "Api.lockStoredFloors", Count: 1,
			Why: "locks the stored floors that one claimed page replaces. Both reads bind the same exact keys " +
				"(tenant_id, placement_epoch, incarnation), and it returns tenant IDs only",
		},

		// --- tenant-write ---
		{
			Path: "backend/services/command-delivery/model/control_dispatch_worker.go", Func: "Api.saveDispatchVerdict", Count: 1,
			Why: "the dispatch verdict upsert: one INSERT ... SELECT ... WHERE EXISTS ... ON CONFLICT that gorm " +
				"cannot express, run in Journal.WithCapture's transaction for one tenant. Every table it names " +
				"(command_control_verdicts, commands, command_control_floors) is constrained by a bound tenant_id " +
				"equal to the capture's tenant, and the conflict key leads with tenant_id",
		},
	},
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdbguard

const (
	dmMigration = "backend/services/device-management/schema/migration_"
)

var rawAllowDeviceManagement = rawAreaAllowList{
	sql: []siteEntry{
		// Existing migration lock sites. Pin their counts
		// so a second statement cannot inherit a reviewed exception.
		{dmMigration + "device_credential_prior_unit.go", "NewDeviceCredentialPriorUnitSchema", 1, "row wait in the separate three-attempt backfill"},
		{dmMigration + "control_writer_admission.go", "<package-level>", 3, "runtime writer and floor functions"},
		{dmMigration + "control_identity_v20.go", "ownerMigration", 1, "existing owner catalog transaction timeout"},
		{dmMigration + "control_identity_v20.go", "<package-level>", 1, "verify both new owner tables together"},
		{dmMigration + "control_recovery.go", "NewControlRecoverySchema", 1, "verify the new recovery tables together"},
		{dmMigration + "control_route_exclusions.go", "NewControlRouteExclusionSchema", 1, "verify the new route exclusion table"},
		{dmMigration + "alarm_cycles.go", "refuseBusyAlarmOwners", 1, "NOWAIT on the owners table inside the alarms lock, so a purge that holds owners makes this attempt retry instead of deadlock"},

		// --- metering ---
		{
			Path: "backend/services/device-management/internal/usageinventory/usage_inventory.go", Func: "sealUsageInventory", Count: 1,
			Why: "one statement locks registry writers across the UTC cutoff and computes a grouped " +
				"registry balance under that lock. The balance is keyed by tenant_id and skips active erasures.",
		},

		// --- tenant-read ---
		{
			Path: "backend/services/device-management/model/control_route_exclusion.go", Func: "fenceDeviceRoute", Count: 1,
			Why: "locks and reads the state of one route record by its full key, with the caller's tenant bound, and " +
				"restores the transaction's lock timeout in the same statement",
		},
		{
			Path: "backend/services/device-management/model/desired_publish_obligations.go", Func: "recordDesiredPublishObligation", Count: 1,
			Why: "inserts one pending desired-publish attempt for the tenant the caller passes, inside the handoff transaction that already holds the route and capture-fence locks; the statement binds that tenant_id as a parameter and the tenant fence is checked first. The table name is a constant",
		},
		{
			Path: "backend/services/device-management/model/desired_publish_obligations.go", Func: "listPendingDesiredPublishObligations", Count: 1,
			Why: "reads one tenant's pending attempts, bound by tenant_id = ? to the caller's explicit tenant argument, bounded by LIMIT. It runs inside the exclusive route transaction, where the tenant is known from the route binding, not the request context. The table name is a constant",
		},
		{
			Path: "backend/services/device-management/model/desired_publish_obligations.go", Func: "deleteProvenDesiredPublishObligation", Count: 2,
			Why: "marks and then removes exactly one attempt, matched on tenant_id and every identity column bound as parameters, after positive proof; it must work while the tenant is fenced for erasure, so it cannot go through the tenant-scoped model. A rollback leaves the row pending. The table name is a constant",
		},
		{
			Path: "backend/services/device-management/model/api_control_coverage.go", Func: "Api.commandControlCoverageWith", Count: 1,
			Why: "the command coverage snapshot: one SELECT that LEFT JOINs a statement clock to two subqueries, " +
				"the tenant's claim head and its devices by token, so both are read in one snapshot. The raw text " +
				"names no table itself; both subqueries are gorm statements built through Model(&ControlClaimHead{}) " +
				"and Model(&Device{}) on the caller's tenant context, so the tenant-scope callback injects each " +
				"predicate",
		},
		{
			Path: "backend/services/device-management/model/identity/x509_crl_stage.go", Func: "ApplyStagedEntries", Count: 4,
			Why: "the set-based write of one CRL's entries from the transaction's own staging table: two counts, a " +
				"DELETE and an INSERT...SELECT over device_revoked_certificates. Each statement is a constant text " +
				"whose WHERE names tenant_id, trust_anchor_id, revocation_list_id, kind, issuer_key and " +
				"issuer_name, all bound from the caller (the tenant from the request context, the rest from the " +
				"locked anchor and the list row just written), and the INSERT writes only the bound tenant. The " +
				"staging table is a TEMP table private to the transaction. Nothing is formatted into the text " +
				"but package constants. A gorm bulk Create of hundreds of thousands of rows is the cost this " +
				"replaces (see the memory and lock-hold test)",
		},
		{
			Path: "backend/services/device-management/model/identity/x509_crl_stage.go", Func: "KeepNewSerials", Count: 2,
			Why: "copies, into a TEMP table private to the transaction, the staged serials the list does not hold " +
				"yet (the live-session kick's input). The SELECT's NOT EXISTS over device_revoked_certificates is a " +
				"constant text whose WHERE binds tenant_id, trust_anchor_id, revocation_list_id, kind, issuer_key " +
				"and issuer_name from the caller; the two counts are the Postgres and the SQLite spelling of the " +
				"same statement, and only one runs. Only package constants are formatted into the text.",
		},
		{
			Path: "backend/services/device-management/model/api_x509_revocation_kicks.go", Func: "crlRevocationKickTargets", Count: 3,
			Why: "joins a CRL upload's durable set of newly revoked serials (pending_revocation_expansion_serials, one " +
				"generation) to device_credential_chain_links. Three statements, each constant text whose WHERE binds " +
				"tenant_id and trust_anchor_id explicitly on every table (plus the generation, and the issuer name and " +
				"key where it applies): the join of the serials to the links, the count of serials no link accounts " +
				"for, and the legacy depth-0 links of other issuers.",
		},
		{
			Path: "backend/services/device-management/model/api_x509_revocation_markers.go", Func: "stashCrlRevocationSerials", Count: 1,
			Why: "copies the transaction's TEMP table of newly revoked serials into pending_revocation_expansion_serials, " +
				"binding tenant_id and trust_anchor_id from the caller on every row it writes. The only formatted-in " +
				"name is a package constant naming the temp table.",
		},
		{
			Path: "backend/services/device-management/model/api_configuration_report_maintenance.go", Func: "Api.configurationReportTenants", Count: 1,
			Why: "the configuration-report maintenance's tenant listing, which spans tenants on purpose under a system " +
				"context: a loose index scan (recursive CTE) over device_configuration_reports' (tenant_id, created_at) " +
				"index that returns only the distinct tenant_id values and reads no row content. Every row it then " +
				"removes is removed through the model under that tenant's own core.WithTenant. The only formatted-in " +
				"text is the model's quoted table name.",
		},
		{
			Path: "backend/services/device-management/internal/intentseam/seam.go", Func: "Seam.Run", Count: 1,
			Why: "SET LOCAL statement_timeout for the seam statement's own read-only transaction; the only " +
				"formatted-in value is the statement's timeout in milliseconds, a package constant. It reads and writes no table",
		},
		{
			Path: "backend/services/device-management/internal/intentseam/execution.go", Func: "executionRows", Count: 1,
			Why: "Reads the target for the intent execution preview, or one device of it for an acting intent's line. The shared observationSQL builder scopes each live table and the frozen selector to the caller's tenant. The revision subquery and generation LEFT JOIN each bind tenant_id from tenantOf and device_id from that scoped cohort. Scope, key, limit and the one device id are parameters.",
		},
		{
			Path: "backend/services/device-management/internal/intentseam/counts.go", Func: "Seam.Counts", Count: 1,
			Why: "the intent observation seam's hand-written statement (internal/intentseam), read-only (a READ ONLY transaction). Every device-management table it names carries its own tenant_id = ? bound to the caller's tenant (core.TenantFromContext, refused with ErrNoTenant before any SQL); the counts tests check the built text and its binding and the cost fixtures run it on PostgreSQL 16 and 17. The reported/desired state count statement: the observation SQL plus LEFT JOINs to device_configuration_states and device_configuration_revisions, each with its own tenant_id = ? in ON. The member bound is a bound parameter.",
		},
		{
			Path: "backend/services/device-management/internal/intentseam/counts.go", Func: "readCountEvidence", Count: 2,
			Why: "the intent observation seam's hand-written statement (internal/intentseam), read-only (a READ ONLY transaction). Every device-management table it names carries its own tenant_id = ? bound to the caller's tenant (core.TenantFromContext, refused with ErrNoTenant before any SQL); the counts tests check the built text and its binding and the cost fixtures run it on PostgreSQL 16 and 17. The size probe (octet_length, so a TOASTed body is never fetched) and the bounded body read over revision IDs this snapshot already selected, both WHERE tenant_id = ? AND id IN ?; the batch is capped so neither bind parameters nor resident bodies grow with the work budget.",
		},
		{
			Path: "backend/services/device-management/internal/intentseam/target.go", Func: "resolveTarget", Count: 2,
			Why: "the two group lookups (entity_groups by token, entity_group_versions by group and version), package constants whose WHERE names tenant_id = ? and deleted_at IS NULL, bound to the caller's tenant; read-only, inside the seam's READ ONLY transaction",
		},
		{
			Path: "backend/services/device-management/internal/intentseam/target.go", Func: "Seam.digest", Count: 1,
			Why: "the intent observation seam's hand-written statement (internal/intentseam). Every reference to a device-management table in it names its own tenant_id = ? bound to the caller's tenant (core.TenantFromContext, refused with ErrNoTenant before any SQL) and its own deleted_at IS NULL; the outer devices row is scoped in the text and the lowered selector fragment is AND-ed inside it; every other table is a LEFT JOIN with its predicates in ON. TestSeamSQLNamesItsTenantOnEveryTable checks those rules on the built text, binding included, and TestTheSeamSQLCheckCanFail plants each violation. Read-only (a READ ONLY transaction): the configuration-key digest over one frozen group version, reached by both Digest and DigestBounded (the bound is a bound parameter, never SQL text)",
		},
		{
			Path: "backend/services/device-management/internal/intentseam/target.go", Func: "Seam.Page", Count: 1,
			Why: "the intent observation seam's hand-written statement (internal/intentseam). Every reference to a device-management table in it names its own tenant_id = ? bound to the caller's tenant (core.TenantFromContext, refused with ErrNoTenant before any SQL) and its own deleted_at IS NULL; the outer devices row is scoped in the text and the lowered selector fragment is AND-ed inside it; every other table is a LEFT JOIN with its predicates in ON. TestSeamSQLNamesItsTenantOnEveryTable checks those rules on the built text, binding included, and TestTheSeamSQLCheckCanFail plants each violation. Read-only (a READ ONLY transaction): one keyset page of the rows the digest covers, from the same builder",
		},
		{
			Path: "backend/services/device-management/internal/intentseam/target.go", Func: "SoleMember", Count: 1,
			Why: "reads at most two members of one frozen group version, to prove an outcome names exactly one device. The text is membersSQL, the builder the seam's own reads use: the outer devices row names tenant_id = ? bound to the caller's tenant (core.TenantFromContext, refused with ErrNoTenant before any SQL) and deleted_at IS NULL, and the lowered selector fragment is AND-ed inside it; TestSeamSQLNamesItsTenantOnEveryTable checks those rules on the observation text, which embeds this one. Read-only",
		},
		{
			Path: "backend/services/device-management/internal/intentseam/target.go", Func: "intersectTargets", Count: 1,
			Why: "the intent observation seam's hand-written statement (internal/intentseam). Every reference to a device-management table in it names its own tenant_id = ? bound to the caller's tenant (core.TenantFromContext, refused with ErrNoTenant before any SQL) and its own deleted_at IS NULL; the outer devices row is scoped in the text and the lowered selector fragment is AND-ed inside it; every other table is a LEFT JOIN with its predicates in ON. TestSeamSQLNamesItsTenantOnEveryTable checks those rules on the built text, binding included, and TestTheSeamSQLCheckCanFail plants each violation. Read-only (a READ ONLY transaction): whether one live device satisfies two frozen selectors, and how many do up to MaxOverlapCount",
		},
		{
			Path: "backend/services/device-management/model/api_attribute_owner.go", Func: "lockDeviceAttributes", Count: 1,
			Why: "sets the transaction-local device attribute writer protocol marker (attrprotocol.MarkerSQL, " +
				"SELECT set_config('devicechain.attr_protocol', '1', true)). It reads and writes no table; the SQL is " +
				"\"dynamic\" only because the constant lives in core/attrprotocol, its one definition.",
		},
		{
			Path: "backend/services/device-management/model/api_attribute_owner.go", Func: "tryLockDeviceAttributes", Count: 1,
			Why: "sets the transaction-local device attribute writer protocol marker, exactly as lockDeviceAttributes does " +
				"(attrprotocol.MarkerSQL, SELECT set_config('devicechain.attr_protocol', '1', true)). It reads and writes " +
				"no table; the SQL is \"dynamic\" only because the constant lives in core/attrprotocol, its one definition.",
		},
		{
			Path: "backend/services/device-management/model/api_attribute_orphans.go", Func: "Api.attributeOrphanTenants", Count: 1,
			Why: "the attribute orphan sweep's tenant listing, which spans tenants on purpose under a system context: " +
				"a loose index scan (recursive CTE) over entity_attributes' and entity_attribute_generations' tenant_id " +
				"indexes that returns only the distinct tenant_id values and reads no row content. Every row the sweep " +
				"then removes is removed through the model under that tenant's own core.WithTenant. The only " +
				"formatted-in text is the model's quoted table name.",
		},
		{
			Path: "backend/services/device-management/model/api_fleet_operation_drive.go", Func: "Api.acquireFleetPermits", Count: 1,
			Why: "the bulk-change pacer: ONE statement that locks the operation's runtime row, reads the database clock " +
				"after the lock and grants permits from it, so replicas with skewed process clocks share one window. " +
				"The SQL is a constant that binds the tenant explicitly (tenant_id = @tenant, from core.TenantFromContext, " +
				"refusing core.ErrNoTenant before it runs); the UPDATE touches only the row that predicate locked.",
		},
		{
			Path: "backend/services/device-management/model/api_fleet_scale_pacing.go", Func: "Api.acquireFleetScalePermits", Count: 3,
			Why: "the dormant scale pacer's shared windows: it seeds, locks and charges exactly two rows, the caller's own " +
				"tenant window (tenant_id bound from core.TenantFromContext, refusing core.ErrNoTenant first) and the one " +
				"instance window, whose owner is the empty tenant id and which holds only a count and a window start, no " +
				"tenant data. The lock query is a constant with FOR UPDATE appended on PostgreSQL only.",
		},
		{
			Path: "backend/services/device-management/model/api_fleet_settlement.go", Func: "fleetSettlementReadUpTo", Count: 1,
			Why: "the bulk-change settlement candidate read: one statement so the report log, the state row's gap " +
				"marker and the deciding revision's document are read in one snapshot. It binds l.tenant_id (and, on the " +
				"fast path, the report window's tenant_id) from the caller, and every other table is joined on " +
				"tenant_id = the candidate line's tenant_id, including the correlated deciding-report subquery. The only " +
				"formatted-in text is the models' quoted table names and package constants; the optional upper id " +
				"bound is a bound parameter.",
		},
		{
			Path: "backend/services/device-management/model/api_fleet_settlement.go", Func: "fleetDeadlineHighWater", Count: 1,
			Why: "the deadline scan cycle's high-water mark: SELECT max(id) over the line table, answered from the " +
				"primary key. It returns one id and no row content, so it reads no tenant's data; a per-tenant max " +
				"would scan a large tenant's lines once per cycle. Only the model's quoted table name is formatted in.",
		},
		{
			Path: "backend/services/device-management/model/api_fleet_settlement.go", Func: "fleetDueTenants", Count: 1,
			Why: "the bulk-change deadline pass's tenant discovery, under the system context Api.settlementTenants " +
				"declares: a recursive walk of the deadline index that returns tenant ids only, never row content. Each " +
				"due probe and its operation lookup are bound to the walked tenant (d.tenant_id = walk.tenant_id, " +
				"o.tenant_id = d.tenant_id). Only the models' quoted table names and the protocol predicate constant are " +
				"formatted in.",
		},
		{
			Path: "backend/services/device-management/model/api_fleet_settlement.go", Func: "Api.FleetReportCaptureComplete", Count: 1,
			Why: "counts one operation's lines whose target's report capture is incomplete: binds l.tenant_id from the " +
				"request context and joins the configuration state on tenant_id = l.tenant_id. Only the models' quoted " +
				"table names are formatted in.",
		},
		{
			Path: "backend/services/device-management/model/fleet_reconciler_lag.go", Func: "Api.FleetReconcilerLag", Count: 1,
			Why: "the reconciler lag gauge's oldest undecided report, across the instance, under the system context " +
				"it declares: the gauge is an instance-wide aggregate with no tenant label. Each line joins its operation " +
				"on o.tenant_id = l.tenant_id and its reports on r.tenant_id = l.tenant_id; it returns one number (an age), " +
				"never row content. Only the models' quoted table names, the protocol predicate constant and a " +
				"dialect's age expression are formatted in.",
		},
		{
			Path: "backend/services/device-management/model/api_fleet_operation_readiness.go", Func: "fleetOperationEnforcementStates", Count: 1,
			Why: "a catalog read (pg_trigger, pg_class, pg_namespace, pg_proc) that names entity_attributes only as the " +
				"relation whose triggers it inspects, shared by readiness and the posting-time activation check. It reads " +
				"no row of entity_attributes or of any tenant table, so there is no tenant predicate to bypass.",
		},
		{
			Path: "backend/services/device-management/model/fleet_operation_activation.go", Func: "CheckFleetOperationActivation", Count: 2,
			Why: "two statements, neither touching a row of entity_attributes. (1) LOCK TABLE entity_attributes IN ROW " +
				"EXCLUSIVE MODE: a table-level lock taken before the guard's catalog is read, so that DISABLE or DROP " +
				"TRIGGER waits for the transaction. (2) the one facts SELECT over pg_catalog (pg_trigger, pg_class, " +
				"pg_proc, pg_db_role_setting) and current_setting; the name entity_attributes appears only as a " +
				"relname literal compared against pg_class, so it reads no tenant data. Both SQL texts are constants.",
		},
		{
			Path: "backend/services/device-management/model/alarm_cycle_maintenance.go", Func: "Api.backfillAlarmCycles", Count: 1,
			Why: "the bounded SKIP LOCKED selection binds the required context tenant and excludes owners by tenant " +
				"and alarm ID. The seed function copies only the locked row's own tenant and stamps.",
		},
		{
			Path: "backend/services/device-management/model/alarm_cycle_maintenance.go", Func: "Api.expireAlarmCycles", Count: 1,
			Why: "the CLEAR selection and the parent delete both bind the same required context tenant. " +
				"The join, milestone locks and cascading FK pair tenant_id with cycle_id.",
		},
		{
			Path: "backend/services/device-management/model/alarm_cycle_maintenance.go", Func: "Api.removeDetachedCycles", Count: 2,
			Why: "both detached-owner queries and deletes bind the fenced context tenant, joining cycles and milestones by tenant and ID.",
		},
		{
			Path: "backend/services/device-management/model/position_classify.go", Func: "Api.ClassifyUnclassifiedAlarms", Count: 1,
			Why: "classifies one page of alarms in the current tenant: the classifier constant plus a literal " +
				"WHERE binding a.tenant_id and the page's IDs. It only writes NULL verdicts and stamps the " +
				"contributor version it judged. Its rule lookups are tied to a.tenant_id. The base statement " +
				"matches the migration (TestClassifierMatchesTheMigration).",
		},
		{
			Path: "backend/services/device-management/model/position_classify.go", Func: "Api.classifyAlarm", Count: 1,
			Why: "classifies the one alarm the integrator just folded from an edge with no position verdict: the " +
				"classifier constant plus a literal WHERE binding a.tenant_id from the request context and a.id. " +
				"It writes only that row's position_derived and position_classified_version, and its joins equate p.tenant_id with the alarm's " +
				"tenant_id, as for Api.ClassifyUnclassifiedAlarms.",
		},
		{
			Path: "backend/services/device-management/model/api_x509_renewal_revocation.go", Func: "invalidateDeletedX509Successors", Count: 1,
			Why: "a recursive CTE over device_certificate_renewals (the successor chain has no gorm form), used only as " +
				"a subquery of a gorm-built, tenant-scoped credential statement. Both the anchor term and the " +
				"recursive term bind tenant_id and device_id to the deleted credential's own tenant and device, " +
				"and it returns ids only.",
		},
		{
			Path: "backend/services/device-management/model/api_x509_renewal_revocation.go", Func: "x509Successors", Count: 1,
			Why: "a recursive CTE over device_certificate_renewals (the forward renewal chain has no gorm form), used " +
				"only as a subquery of a gorm-built, tenant-scoped credential statement. Both terms bind tenant_id " +
				"and trust_anchor_id to the revoked anchor's own tenant, and it returns ids only.",
		},
		{
			Path: "backend/services/device-management/model/identity/x509_crl_stage.go", Func: "ArchiveCrlSerials", Count: 1,
			Why: "INSERT ... SELECT copying serials from device_revoked_certificates into device_past_revoked_serials. " +
				"The SQL is dynamic only by an optional constant anti-join on the stage table's name; the " +
				"source is filtered by e.tenant_id = ? bound to the caller's tenant and the copied rows carry that " +
				"same tenant_id, so one tenant's list can never archive another's serials. The caller holds the " +
				"CRL-writer lock.",
		},
		{
			Path: "backend/services/device-management/model/building_pictures.go", Func: "releaseBuildingPictures", Count: 1,
			Why: "INSERT ... SELECT copying the object keys of one building's pictures into building_picture_deletions " +
				"before the picture rows are deleted. The source is filtered by tenant_id = ? and building_id = ?, both " +
				"bound from the building row the caller read under the tenant scope and holds locked, and the copied " +
				"rows carry the source row's tenant_id, so no other tenant's picture is read or queued.",
		},
	},
	joins: []siteEntry{
		{
			Path: "backend/services/device-management/model/building_pictures.go", Func: "unnamedPictures", Count: 2,
			Why: "SQLite only: json_each over the draft or document column of the outer row, whose tenant_id is bound " +
				"in the WHERE clause. It is a function of that one row, so there is no second table that could cross tenants.",
		},
		{
			Path: "backend/services/device-management/model/api_delegated_alarm_proposals.go", Func: "visibleDelegatedAlarmChunk", Count: 1,
			Why: "joins a SUBQUERY over devices that the device scope callbacks have already filtered to the " +
				"calling tenant and the selected customer, and the ON clause also carries " +
				"d.tenant_id = alarms.tenant_id; the reader cannot parse a subquery join, so it fails closed here",
		},
		{
			Path: "backend/services/device-management/model/api_credentials.go", Func: "Api.credentialsWithDevice", Count: 1,
			Why: "association join to the credential's device, which the callback does not scope; the " +
				"function itself drops any row outside the calling tenant and clears any device that is " +
				"not the credential's own (id and tenant) before returning, as its comment explains",
		},
		{
			Path: "backend/services/device-management/model/api_group_members.go", Func: "Api.staticGroupMembers", Count: 1,
			Why: "joins entity_relationship_types by the relationship's type id, a key written under a " +
				"tenant-scoped write that resolves the type by token in the same tenant",
		},
		{
			Path: "backend/services/device-management/model/api_group_members.go", Func: "Api.IsGroupMember", Count: 1,
			Why: "joins entity_relationship_types by the relationship's type id, a key written under a " +
				"tenant-scoped write that resolves the type by token in the same tenant",
		},
		{
			Path: "backend/services/device-management/model/api_detect_reconcile.go", Func: "Api.DeviceThresholdAttributePage", Count: 1,
			Why: "joins devices through entity_attributes.entity_id, written by a tenant-scoped attribute " +
				"write that resolves the entity token under the same tenant",
		},
		{
			Path: "backend/services/device-management/model/api_alarm_state.go", Func: "Api.AlarmCountsByDeviceType", Count: 1,
			Why: "joins a DERIVED table built through gorm (Model(&Device{}), alarmDevices), so the tenant " +
				"and scope callbacks filter it as its own statement; the ON clause also equates " +
				"d.tenant_id with alarms.tenant_id, which this guard cannot read through the subquery",
		},
		{
			Path: "backend/services/device-management/model/alarm_assignment.go", Func: "withAlarmAssignment", Count: 2,
			Why: "the joined tables are bound as identifiers, which this guard cannot read; each ON clause equates " +
				"tenant_id with the table before it, starting at alarms, and the inner select repeats it",
		},
		{
			Path: "backend/services/device-management/model/alarm_owner.go", Func: "Api.AlarmAssignmentHistory", Count: 1,
			Why: "the joined table is bound as an identifier, which this guard cannot read; the ON clause equates " +
				"c.tenant_id with alarm_cycles.tenant_id, which the callback filters",
		},
		{
			Path: "backend/services/device-management/model/incident_cycle.go", Func: "Api.readIncidentCycle", Count: 3,
			Why: "alarmDevices applies tenant and device scope to the derived table; both milestone joins bind " +
				"table identifiers. All three ON clauses equate tenant_id with alarm_cycles.tenant_id",
		},
	},
}

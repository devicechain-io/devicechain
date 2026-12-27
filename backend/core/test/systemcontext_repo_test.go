// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"path/filepath"
	"testing"
)

// sanctionedSystemContexts is every production call to core.WithSystemContext in the
// workspace, keyed by file and holding the enclosing function names.
//
// 🔴 WHY THIS LIST EXISTS. core/core/system.go says of WithSystemContext: "this is the
// one sanctioned bypass of the otherwise un-skippable tenant isolation (ADR-015) ...
// Every call site is a security review point." The first half was enforced — the
// callbacks really do skip both the predicate and the fail-closed check. The second
// half was a policy with no instrument behind it. Nothing enumerated the call sites, so
// a new bypass reached main looking like ordinary context plumbing, and the promised
// review happened only when a reviewer already knew to watch for this one identifier.
// A guard that makes the sentence true costs one line per bypass.
//
// 🔴 IT IS ENFORCED IN BOTH DIRECTIONS, which is what keeps it from becoming the usual
// rotting suppression file. A site found but not listed fails, because that is a new
// bypass of tenant isolation and it is supposed to be hard to add. A site listed but
// not found fails too, because the entry is stale and the next reader takes this list
// as an accurate account of where isolation is off.
//
// 🔴 IT IS NOT A LIST OF DEBT. Every entry here is believed CORRECT. That is the
// difference between this and knownUnpacedReadLoops next door, and it changes how a
// failure should be read: finding a new site is not "someone added a known-bad thing",
// it is "someone turned tenant isolation off somewhere, and this is the review". The
// justification belongs at the call site, in a comment a reader meets when they open
// the file — not here, where thirty-two paragraphs would be skimmed as one.
//
// Names, not counts or line numbers. A line number turns every unrelated edit above it
// into a failure here, which teaches people to re-run and paste rather than to read;
// and a bare count cannot say WHICH bypass appeared, which is the only thing worth
// knowing when the number moves. Methods are qualified by receiver, because two types
// in one file routinely carry methods of the same name.
var sanctionedSystemContexts = map[string][]string{
	// Lists only tenant IDs across the model; work remains scoped to each tenant.
	"backend/core/rdb/tenant_sweep.go": {"RdbManager.TenantsWithMatching"},
	// A scrape-time count of closure records across tenants; it returns only a number per route.
	"backend/core/controljournal/routes_left_closed.go": {"RoutesLeftClosed"},
	"backend/core/rdb/audit.go":                         {"RdbManager.RecordAuthEventLabeled"},
	"backend/core/rdb/rdb.go":                           {"RdbManager.ExecuteInitialize"},
	"backend/core/secrets/selftest.go":                  {"SelfTest"},
	"backend/core/secrets/store.go":                     {"gormStore.ctxDB"},
	"backend/services/ai-inference/model/api.go":        {"Api.AIProviders", "Api.sys"},
	// Reads one scalar, the device ID sequence's last value, which is instance-wide and holds no
	// tenant row; the replay fence compares it to bound which device IDs a replay may see.
	"backend/services/device-management/model/api.go": {"Api.ReplayDeviceIDWatermark"},
	// Locks and reads one profile row by the id a type of this tenant already names, because a
	// dangling reference can name another tenant's profile and the review trigger locks it by id.
	"backend/services/device-management/model/api_automation_review_break_glass.go": {"holdDeadProfile"},
	// One fenced registry snapshot groups balances by tenant and records the UTC cutoff.
	"backend/services/device-management/internal/usageinventory/usage_inventory.go": {"SealUsageInventory"},
	// Advances the single instance-wide accepted-command seal row; it reads and writes no tenant
	// row, and the counts are read afterwards under the requesting tenant's own context.
	"backend/services/command-delivery/model/usage_commands.go": {"sealUsageCommands"},
	// The reconciler's candidate read lists (tenant, intent) hints across tenants, one statement,
	// and returns nothing a caller may act on: every acquire, renew and completion after it runs
	// under that tenant's own core.WithTenant.
	//
	// The prune pass reserves a bounded batch of (tenant, intent) hints on the maintenance queue.
	// It deletes nothing; each evidence deletion runs under that tenant's own core.WithTenant
	// and names the tenant in its predicate.
	"backend/services/automation/model/api_tick.go": {"Api.intentTickCandidates", "Api.intentPruneCandidates"},
	// Count refresh discovers only due tenant/intent keys before claiming under each tenant.
	"backend/services/automation/model/configuration_counts.go": {"Api.configurationCountCandidates"},
	"backend/services/command-delivery/processor/CommandDeliveryProcessor.go": {
		"CommandDeliveryProcessor.deliverPendingCommands", "CommandDeliveryProcessor.sweepLocked",
		"CommandDeliveryProcessor.failUnacknowledgedPulls",
	},
	// One bounded read of the gateway dispatches of every tenant that are due to be sent again;
	// each is then claimed, sent and rescheduled under that row's own core.WithTenant.
	// The downlink acknowledgement sweep lists overdue pending downlinks across tenants (one read), then
	// answers, claims and deletes each under that row's own core.WithTenant.
	"backend/services/outbound-connectors/lpwan/pending.go":    {"DBPending.Expired"},
	"backend/services/update-management/model/api_updates.go":  {"Api.SweepDeadlines"},
	"backend/services/update-management/model/api_rollouts.go": {"Api.AdvanceRollouts"},
	// The campaign tick and the campaign pruner each list the tenants that have campaigns (or
	// open claims), then do each tenant's work under core.WithTenant.
	"backend/services/command-delivery/model/api_campaign.go": {"Api.TickCampaigns", "Api.PruneCampaignHistory"},
	// An anonymous share-link viewer carries no tenant until its link names one: this reads only
	// the tenant column of the row matching the credential's keyed digest (unique instance-wide),
	// and every read after it runs under that tenant's own core.WithTenant.
	"backend/services/dashboard-management/model/share_links.go": {"Api.OpenShareLink"},
	// A platform operator must see what one stopped sending process still holds in every tenant.
	// The statement is one read limited to that boot ID, and returns tenant, incarnation, workload
	// and a count, never command content. Its answer names tenants, so who can ask matters:
	// ReviewPublisher is called only by the owner listener, for a request signed with
	// user-management's instance key, and user-management asks for an instance operator, never for a
	// tenant user.
	"backend/services/command-delivery/model/publisher_decision.go": {"publisherScopes"},
	// A process sends for many tenants, so ending its sends must find the next tenant with an open
	// one: a read of one row, limited to that boot ID. Every write goes through endDispatches under
	// that row's own core.WithTenant. endDispatches refuses a system context and nothing below it
	// widens the context again. It has the same signed entry point as publisherScopes.
	"backend/services/command-delivery/model/shadow_observations.go": {"Api.endStoppedSends"},
	// The retirement pass lists gate tenants across the instance, then scopes each bounded cancel.
	"backend/services/command-delivery/processor/HoldReconciler.go":     {"CommandDeliveryProcessor.readHeldPage", "CommandDeliveryProcessor.retireCoveredCommands"},
	"backend/services/command-delivery/processor/StrandedReconciler.go": {"CommandDeliveryProcessor.reconcileStrandedPage"},
	"backend/services/command-delivery/processor/WindowRestamp.go":      {"CommandDeliveryProcessor.restampWindows"},
	"backend/services/device-management/model/ownership_outbox.go":      {"Api.DrainOwnershipFacts"},
	// The entity-deletion drain lists the tenants that have queued deletion facts (no row is read), then publishes and deletes each tenant's rows under core.WithTenant.
	"backend/services/device-management/model/deletion_outbox.go": {"Api.DrainEntityDeletions"},
	// The instance-wide prune confirms broker drain and removes expired token tombstones.
	"backend/services/device-management/model/device_token_quarantine.go": {"Api.PruneDeviceTokenTombstones"},
	// The alarm relay discovers only tenant IDs, and its observer reads only backlog counts and the oldest row's age; every payload read and effect runs under a fresh non-system tenant context.
	"backend/services/device-management/model/alarm_event_outbox.go": {"Api.drainAlarmEvents", "Api.observeAlarmEvents"},
	// The create-enrollment marker healer reads only (tenant, group, version) keys of registered group versions across tenants (no row content), then judges and rebuilds each one under that row's own core.WithTenant.
	"backend/services/device-management/model/api_group_enroll_marker.go": {"CreateEnrollMarkerHealer.Pass"},
	// The startup enrollment reconcile lists the tenants that have groups, facet refs or rule pins (no row is read), then repairs each tenant's groups under core.WithTenant.
	"backend/services/device-management/model/api_group_enroll_reconcile.go": {"Api.reconcileMembershipEnrollment"},
	// The attribute-repair drain lists the tenants that have queued repairs (no row is read), then repairs each tenant's rows under core.WithTenant.
	"backend/services/device-management/model/api_attribute_repairs.go": {"Api.DrainAttributeRepairs"},
	// The desired-publish read-back must cross tenants because an unproven publish attempt belongs to whichever tenant sent it and no request carries that tenant: it lists only the distinct tenant ids that have an uncleared attempt (no row content is used), bounded to the evidence stores of this placement, and then reads back and clears each tenant's attempts under that tenant's own core.WithTenant, in batches of 32, with no broker call holding a database connection.
	"backend/services/device-management/model/desired_publish_readback.go": {"Api.SweepDesiredPublishObligations"},
	// The configuration-report maintenance lists the tenants that have report history (no row is read), then removes orphans and expired rows under each tenant's own core.WithTenant.
	"backend/services/device-management/model/api_configuration_report_maintenance.go": {"Api.configurationReportTenants"},
	// Expiry discovers at most ten tenant IDs (no row is read); every operation read and transition then uses that tenant's own context.
	"backend/services/device-management/model/api_fleet_expiry_sweep.go": {"Api.fleetExpiryTenants"},
	// Discovery returns tenant IDs, command locators and counts. The timer prunes by age.
	// Floor refresh batches only the shard's enforcing tenants, checks each DM answer against
	// its tenant and placement, and upserts by tenant, placement and incarnation under the
	// purge fence. Command details and verdict writes use the owning tenant's context.
	"backend/core/controljournal/journal.go": {
		"Journal.pruneStores", "Journal.ControlFloorTenants", "Journal.DispatchCommandUpperID", "Journal.DispatchCommandLocators", "Journal.StaleDispatchVerdictTenants",
		"Journal.WithFloorRefresh", "Journal.EnforcingDispatchLocators",
	},
	// The claim-floor relay lists at most 64 tenant IDs per shard whose committed head is ahead of
	// its published floor (no row content is read), then reads and publishes each floor under that
	// tenant's own core.WithTenant.
	"backend/services/device-management/model/control_floor.go": {"Api.RelayControlFloors"},
	// The lapsed-claim sweep discovers at most ten tenant IDs (no claim is read); each tenant's claims are then marked under that tenant's own core.WithTenant.
	"backend/services/device-management/model/api_control_claims_sweep.go": {"Api.controlClaimSweepTenants"},
	// Replacement recovery lists the tenants with an owner request still unacknowledged (no row is read); every request is then sent under that tenant's own core.WithTenant. A build without the boundary only counts whether any tenant has a qualified replacement.
	"backend/services/device-management/model/unit_switch_on.go": {"Api.RecoverAllReplacements", "Api.reportUnwiredReplacements"},
	// The target snapshot sweep discovers at most twenty expired snapshots' ids and tenants (no member row is read); every delete then runs under that tenant's own core.WithTenant.
	"backend/services/device-management/model/api_fleet_target_snapshots.go": {"Api.fleetSnapshotsDue"},
	// Bulk-change settlement discovers only tenant IDs (no line, report or document is read); every candidate read, decision and evidence close then runs under that tenant's own core.WithTenant.
	"backend/services/device-management/model/api_fleet_settlement.go": {"Api.settlementTenants", "Api.SweepFleetSettlement"},
	// The bulk-change reconciler lag gauge is an instance-wide aggregate with no tenant label: one statement takes the oldest waiting report's age across every tenant's awaiting lines, each join bound to the line's own tenant, and returns one number, never row content.
	"backend/services/device-management/model/fleet_reconciler_lag.go": {"Api.FleetReconcilerLag"},
	// Create admission counts the instance-wide fleet-operation budgets (counts only, no row of any tenant is read) under the tenant and instance admission locks.
	"backend/services/device-management/model/api_fleet_operation.go": {"Api.fleetAdmit"},
	// Start admission counts the instance-wide dispatching budget (a count only, no row of any tenant is read) under the tenant and instance admission locks.
	"backend/services/device-management/model/api_fleet_operation_control.go": {"Api.fleetAdmitDispatching"},
	// The pass reads the tenant and instance posting-permit caps and the running-operation counts (counts only, no row of any tenant is read).
	"backend/services/device-management/model/api_fleet_operation_drive.go": {"Api.fleetAllowed"},
	// The driver loop discovers RUNNING operations' (tenant, token) hints only (no line, intent or header field is returned); DriveFleetOperation then re-reads each header and does every write under that tenant's own core.WithTenant.
	"backend/services/device-management/model/api_fleet_driver_loop.go": {"Api.fleetDriverCandidates"},
	// The attribute orphan sweep takes its one-replica session lock and lists the tenants that hold device attribute or generation rows (no row content is read), then removes each tenant's orphans under its own core.WithTenant.
	"backend/services/device-management/model/api_attribute_orphans.go": {"Api.attributeOrphanTenants"},
	// The agent-effect relay lists the tenants that have queued effects, then drains each tenant's rows under core.WithTenant.
	"backend/services/device-management/model/agent_effect_outbox.go":        {"Api.DrainAgentEffects"},
	"backend/services/device-management/model/api_profile_decoder_health.go": {"Api.TrimDecoderHealth"},
	"backend/services/device-management/model/api_trust_anchor_expiry.go":    {"Api.CountTrustAnchorsExpiring"},
	"backend/services/device-management/model/session_kick_pending.go": {
		"Api.tenantsOwingKicks", "Api.observeSessionKicks",
	},
	"backend/services/device-management/model/session_kick_revocation.go":     {"Api.tenantsOwingCertificateKicks"},
	"backend/services/device-management/model/api_x509_revocation_markers.go": {"Api.tenantsOwingMarkers"},
	// command-delivery's agent-command-proposal reaper (the same expiry, stop-only) and the ruled
	// 30-day retention purge: one bounded DELETE of proposals decided more than 30 days ago,
	// never a PROPOSED one; neither reads a row back nor writes anything but that.
	"backend/services/command-delivery/model/agent_approval.go": {"Api.ExpireAgentProposals", "Api.PurgeAgentProposals"},
	// The renewal-admission migration adds nullable queue columns (instance-wide DDL) and runs one
	// update that disables every pin a pre-release callout left staged, in all tenants.
	"backend/services/device-management/schema/migration_x509_renewal_admission.go": {"NewX509RenewalAdmissionSchema"},
	"backend/services/device-management/schema/migration_credential_secret_digest.go": {
		"CountForeignCredentialDigests", "DigestPlaintextCredentialSecrets",
	},
	"backend/services/device-management/schema/credential_token_digest.go": {
		"CountForeignAccessTokenDigests", "DigestPlaintextAccessTokens",
	},
	"backend/services/device-management/schema/migration_enrollment_secret_digest.go": {
		"CountForeignClaimSecretDigests", "CountForeignProvisionSecretDigests",
		"DigestPlaintextClaimSecrets", "DigestPlaintextProvisionSecrets",
	},
	"backend/services/device-state/processor/StateProcessor.go": {"StateProcessor.runInactivityMonitor"},
	// The deletion resweep reads due watermark keys of every tenant in one bounded read (no event or anchor data); every cleanup and schedule write runs under that row's own core.WithTenant.
	"backend/services/event-management/model/entity_deletion_watermarks.go": {"Api.DueEntityDeletionWatermarks"},
	// Replay schedules across tenant IDs and removes expired receipt keys in bounded batches.
	// Claims, archive reads and event writes stay tenant scoped.
	"backend/services/event-management/model/failed_replay.go": {"Api.PendingReplayTenants", "Api.PruneReplayReceipts"},
	// Closed quota reservations are pruned across tenants in bounded batches after the retry window.
	"backend/services/event-management/model/replay_quota.go": {"Api.PruneReplayQuotaReservations"},
	// The analytics surface (functions, views, grants and its generation row) is instance-wide DDL with no tenant rows; the reconcile runs under one advisory lock for the whole instance.
	"backend/services/event-management/model/analytics_generation.go": {"withAnalyticsGeneration"},
	"backend/services/event-management/model/lifecycle.go":            {"ApplyDataLifecyclePolicies"},
	"backend/services/event-management/model/usage.go": {"Api.PruneUsageWorkingTables", "Api.RollupUsageHours",
		"Api.RollupUsagePass"},
	// The usage report publisher reads the database clock and no table; each tenant's usage and epoch are read under its own core.WithTenant.
	"backend/services/event-management/usagepublish/publisher.go":    {"New"},
	"backend/services/event-management/processor/backfill/worker.go": {"Worker.pass"},
	"backend/services/event-management/processor/backfill/tail.go":   {"TailSweeper.sweep", "TailSweeper.refreshWithLock"},
	"backend/services/event-management/processor/backfill/hourly.go": {"hourlyDBProgress.scoped"},
	// The DETECT engine is a per-Instance singleton. At startup it holds no tenant and
	// must rebuild its rule set, dead-man arming and dynamic-threshold view from every
	// tenant's rows, so each of these four reads the whole projection. They are the only
	// reads in that service that do; everything else there is scoped from the context
	// like the rest of the tree.
	"backend/services/event-processing/model/detect_rule_store.go":               {"DetectRuleStore.LoadAll"},
	"backend/services/event-processing/model/device_attribute_store.go":          {"DeviceAttributeStore.LoadAll"},
	"backend/services/event-processing/model/device_roster_store.go":             {"DeviceRosterStore.LoadAll", "DeviceRosterStore.WalkMembership"},
	"backend/services/event-processing/model/profile_active_store.go":            {"ProfileActiveStore.LoadAll"},
	"backend/services/event-processing/model/rule_stat_store.go":                 {"RuleStatStore.SweepTenants"},
	"backend/services/notification-management/processor/escalation_scheduler.go": {"EscalationScheduler.runOnce"},
	"backend/services/user-management/deadletters/context.go":                    {"systemCtx"},
	"backend/services/user-management/iam/purge.go":                              {"Store.PurgeRecords"},
	"backend/services/user-management/iam/store.go":                              {"Store.AuditEvents", "Store.sys"},
	"backend/services/user-management/identity/keys.go": {
		"Manager.rotateIfOlderThanLocked", "Manager.loadSigningKeysLocked", "Manager.rotateSigningKeyLocked",
	},
	"backend/services/user-management/identity/keys_follow.go": {"Manager.followSigningKeys"},
	"backend/services/user-management/identity/control_activation.go": {
		"ActivationSigner.Check", "ActivationSigner.Active", "ActivationSigner.Mint", "ActivationSigner.Sign", "ActivationSigner.OwnerKeys", "ActivationSigner.writeKey",
	},
	// Dedicated provider accounts, enrollment and session revocations have no tenant.
	"backend/services/user-management/identity/provider_operator.go":   {"ProviderOperator.transaction"},
	"backend/services/user-management/identity/provider_enrollment.go": {"Manager.providerEnroll"},
	"backend/services/user-management/identity/session.go":             {"Manager.loadSession"},
	"backend/services/user-management/purge/coordinator.go":            {"Coordinator.observeLedger", "Coordinator.purgeTenant", "Coordinator.pass"},
	"backend/services/user-management/purge/relational.go":             {"Relational.handle"},
	"backend/services/user-management/settings/store.go":               {"Store.sys"},
}

// Every bypass of tenant isolation in the workspace is declared.
//
// The scanner's own behaviour — that it follows the import PATH rather than the
// identifier, that it finds a call inside a func literal and at package level, and that
// it stays quiet on a same-named method belonging to anything else — is pinned in
// systemcontext_test.go. That file is the one that shows this check can fail; this one
// only runs it over the repository.
func TestEveryTenantIsolationBypassIsDeclared(t *testing.T) {
	root := workspaceRoot(t)
	found, visited, err := systemContextSitesUnder(root)
	if err != nil {
		t.Fatalf("scanning %s: %v", root, err)
	}
	for _, dir := range workspaceModuleDirs(t, root) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			t.Fatalf("resolving %s: %v", dir, err)
		}
		if !visited[abs] {
			t.Errorf("the scan of %s never descended into %s, so whatever it reports about "+
				"that tree it did not look at. A clean scan and a scan that reached nothing "+
				"are the same answer, which is why this is checked separately", root, abs)
		}
	}

	byFile := map[string]map[string]bool{}
	for _, s := range found {
		rel, err := filepath.Rel(root, s.File)
		if err != nil {
			rel = s.File
		}
		rel = filepath.ToSlash(rel)
		if byFile[rel] == nil {
			byFile[rel] = map[string]bool{}
		}
		byFile[rel][s.Function] = true
	}

	for _, file := range sortedKeys(byFile) {
		declared := map[string]bool{}
		for _, name := range sanctionedSystemContexts[file] {
			declared[name] = true
		}
		for _, fn := range sortedKeys(byFile[file]) {
			if declared[fn] {
				continue
			}
			t.Errorf("%s: %s calls core.WithSystemContext, which turns OFF tenant isolation "+
				"for every statement made with that context — no tenant predicate is "+
				"injected and the fail-closed ErrNoTenant check is skipped. It is not "+
				"declared in sanctionedSystemContexts. If the bypass is right, say why at "+
				"the call site and add the line here, which is the security review the "+
				"doc on WithSystemContext promises. If what you wanted was a statement "+
				"scoped to one tenant, put the tenant in the context with core.WithTenant "+
				"instead and the predicate is injected for you",
				file, fn)
		}
	}

	for _, file := range sortedKeys(sanctionedSystemContexts) {
		for _, name := range sanctionedSystemContexts[file] {
			if byFile[file][name] {
				continue
			}
			t.Errorf("sanctionedSystemContexts lists %s in %s but the scan does not find it. "+
				"The entry is stale: delete the line, and the file's whole entry if that "+
				"empties it. An over-stated list of bypasses is read by the next person as "+
				"where isolation is off, and it is worth nothing if it names places it is not",
				name, file)
		}
		if len(sanctionedSystemContexts[file]) == 0 {
			t.Errorf("sanctionedSystemContexts has an empty entry for %s; delete the line "+
				"rather than leaving a file listed with no bypass in it", file)
		}
	}
}

// A scan that parsed nothing reports no call sites, which reads exactly like a tree
// with no bypasses in it. systemContextSitesUnder refuses rather than returning that
// answer, and this is the test that the refusal works.
func TestASystemContextScanThatParsesNothingRefusesRatherThanReportingClean(t *testing.T) {
	found, _, err := systemContextSitesUnder(t.TempDir())
	if err == nil {
		t.Fatalf("scanning an empty directory returned %d sites and no error; a scan that read "+
			"no files must say so, because silence is this guard's failure mode", len(found))
	}
}

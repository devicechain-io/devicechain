// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// THE THIRD INSTRUMENT, AND THE ONLY ONE THAT LOOKS AT THE DATABASE.
//
// `seed` and `verify` are a round trip: they prove every row this tool wrote reads back
// unchanged. `readsweep` is a breadth pass over the served schema: it proves every door
// the platform serves still answers. Both are clients. Neither can answer the question
// this file exists for, and the question is not subtle:
//
//	IS "ONE OF EVERY ENTITY" TRUE?
//
// entities.go is the coverage CLAIM, written as data so a missing entity is an absent
// row somebody can count. But nobody has ever counted it against the thing it claims to
// cover. A table no entity writes to is invisible from the API side by construction —
// there is no query that returns "the rows you did not create" — so the claim has been
// asserted for as long as the tool has existed and checked exactly never.
//
// 🔴 IT IS DERIVED, NOT LISTED, AND THAT IS THE WHOLE POINT. A hand-written list of
// tables to check answers "what did somebody remember", which is the same failure the
// claim already has, one level down. So the set comes from core/tenantpurge, which
// enumerates tenant-scoped tables FROM THE POSTGRES CATALOG — the identical derivation
// the tenant purge trusts to erase a customer's data, chosen for exactly this reason
// there too. A functional area that lands after this file is written is swept without
// anyone remembering it.
//
// 🔴 AND IT DOES NOT RE-EXPRESS THAT DERIVATION. `tenantpurge.Residue` already counts
// this tenant's rows per table, using the SAME predicate the sweep deletes with —
// including the transitive joins, which are the part a re-implementation would get
// subtly wrong and never be told about. Residue omits tables contributing zero rows,
// so the set this file wants is `Actionable()` minus what Residue reported. Writing
// the counting query here instead would create a second source of truth for "which
// rows belong to this tenant", inside the tool whose arc exists to eliminate exactly
// that pattern.
//
// WHAT IT DOES NOT PROVE. That a table holds a row says nothing about whether the row
// is right — `verify` owns that, for the entities it knows. And a table holding rows
// for the seeded tenant does not mean the SEED wrote them: a service writing its own
// bookkeeping under the tenant counts here too. This measures reach, not authorship.

// tableSweepFloor is the smallest number of tenant-scoped tables a real instance can
// have. Measured: 52 on a bootstrapped instance in August 2026.
//
// 🔴 This exists because EVERY OTHER CHECK IN THIS FILE PASSES VACUOUSLY ON AN EMPTY
// PLAN. Zero actionable tables means zero uncovered tables and zero stale exemptions,
// which reads as a perfect result and is in fact a connection to the wrong database, a
// schema that never migrated, or a classifier that returned nothing. tenantpurge's own
// checkSweepable refuses an empty plan for the same reason; this is the same refusal
// one size up, because a plan with four tables in it is not empty and is just as wrong.
const tableSweepFloor = 30

// tableCoverage is one table's verdict.
type tableCoverage struct {
	Table  string
	Class  string
	Rows   int64
	Reason string
}

// tableSweepReport is the full reconciliation. The four buckets are exhaustive and
// disjoint, so `len` of the four always sums to the actionable count — which is what
// lets the report state a total a reader can check rather than a total it asserts.
type tableSweepReport struct {
	Total int
	// Covered: the seed reached it. The everyday case.
	Covered []tableCoverage
	// Uncovered: no row for this tenant, and no exemption. THE FINDING.
	Uncovered []tableCoverage
	// Exempt: no row, and a written reason why that is expected.
	Exempt []tableCoverage
	// Stale: an exemption on a table that now HAS rows. Also a finding, and the
	// counterweight that makes exemptions safe to grant at all — an exemption nobody
	// is watching is a coverage gap with paperwork.
	Stale []tableCoverage
	// Lifted: conditional exemptions dropped for this scan because rows were expected.
	Lifted []liftedExemption
}

func (r tableSweepReport) ok() bool { return len(r.Uncovered) == 0 && len(r.Stale) == 0 }

// reconcileTableCoverage sorts every actionable table into exactly one bucket.
//
// Split out from the database entirely so it can be tested: Classify and Residue need
// a live PostgreSQL catalog, this needs neither, and the bucket boundaries are where
// the interesting mistakes live.
func reconcileTableCoverage(
	actionable []tenantpurge.Entry,
	rows map[string]int64,
	exempt map[string]string,
) tableSweepReport {
	rep := tableSweepReport{Total: len(actionable)}
	for _, e := range actionable {
		name := e.Table.String()
		tc := tableCoverage{
			Table:  name,
			Class:  e.Class.String(),
			Rows:   rows[name],
			Reason: exempt[name],
		}
		_, isExempt := exempt[name]
		switch {
		case tc.Rows > 0 && isExempt:
			rep.Stale = append(rep.Stale, tc)
		case tc.Rows > 0:
			rep.Covered = append(rep.Covered, tc)
		case isExempt:
			rep.Exempt = append(rep.Exempt, tc)
		default:
			rep.Uncovered = append(rep.Uncovered, tc)
		}
	}
	return rep
}

// tableSweepExemptions names tenant-scoped tables the seed is NOT expected to reach,
// keyed by `schema.table`, with the reason it is acceptable.
//
// 🔴 EVERY ENTRY WAS MEASURED, NOT REASONED. The list was shipped EMPTY on purpose and
// the first live drill produced it — because an exemption asserts that a table SHOULD be
// empty, and CI would agree with a wrong one just as readily as a right one. Each reason
// below names the code that writes the table, found by following the writer rather than
// by reading the seed and guessing what it misses.
//
// It is safe to grant these because the Stale bucket makes a wrong exemption fail just as
// loudly as a missing one, in the opposite direction. There is no way to be quietly wrong.
//
// 🔑 A reason amounting to "the seed does not write it" is the finding restated, not an
// exemption, and TestEveryExemptionExplainsItself rejects it. The question each answers
// is: why is it CORRECT for this table to be empty after a tenant has been fully seeded?
var tableSweepExemptions = map[string]string{
	"dashboard-management.dashboard_share_links": "public share links are off unless the dashboard-management " +
		"pods list the tenant in DC_DASHBOARD_SHARE_LINK_TENANTS, a deployment setting rather than tenant data, so the " +
		"probe's seeded tenant cannot create one through createDashboardShareLink; the table's tenant column is proved " +
		"by the purge coverage gate.",
	"dashboard-management.dashboard_share_link_audits": "written only when a public share link is created or revoked, " +
		"which a seeded tenant cannot reach while share links are off for it (DC_DASHBOARD_SHARE_LINK_TENANTS is a " +
		"deployment setting); the table's tenant column is proved by the purge coverage gate.",
	"automation.intent_actuation_policies": "created only by changing the tenant's opt-in. The probe leaves actuation " +
		"disabled and sweeps the default through intentActuationPolicy. The purge drill seeds the tenant row.",
	"automation.intent_promotions": "requires an opted-in tenant and a published intent with 24 hours of shadow evidence. " +
		"The probe seeds only a draft. The promotion workflow tests cover reviews and the purge drill seeds the tenant row.",
	"automation.intent_runtime": "written only by the reconciler tick (acquire, renew, complete), a background " +
		"pass of the automation pod that no GraphQL operation reaches and the probe does not run; the " +
		"table's tenant column is proved by the purge coverage gate.",
	"automation.intent_configuration_counts": "written only by ReadConfigurationCounts (backend/services/automation/model/configuration_counts.go) when it marks demand for a PUBLISHED, observing intent, and then filled by the reconciler tick; the seed holds only a DRAFT intent and never publishes it, so the row is never created and intentConfigurationCounts answers NOT_OBSERVING from the stored lifecycle alone",
	"automation.intent_plans": "written only by the reconciler's completion transaction, which the probe " +
		"does not run (it records a plan only after an evaluation observes the intent's target through " +
		"device-management); the table's tenant column is proved by the purge coverage gate.",
	"automation.intent_evaluation_events": "written only by the reconciler's completion transaction (CompleteEvaluation, backend/services/automation/model/api_tick.go:627-633), one row per evaluation event of a PUBLISHED intent the tick claimed. The seed creates a draft and never publishes (publishesNotCovered), and a draft is never a tick candidate, so no evaluation happens; the probe does not run the reconciler. The table's tenant column is proved by the purge coverage gate, and the journal by the automation model's evaluate and history suites.",
	"automation.intent_prune_queue":       "written only by schedulePrune (backend/services/automation/model/prune.go:88-93), whose single caller is the reconciler's completion transaction after it records a plan or evaluation event (api_tick.go:636-639), and by the prune pass that reschedules a row it already holds. With no published intent there is no evaluation, hence no plan or event and no queue row. The table's tenant column is proved by the purge coverage gate, and the queue by the automation prune suites.",
	"automation.intent_versions": "written only by publishIntent, which the seed does not exercise: " +
		"a publish asks device-management to observe the intent's target, which a baseline may not serve, " +
		"and the reason is written in publishesNotCovered. The upgrade drill's automation stage publishes " +
		"at the seeded target in another tenant and counts the row it writes; the probe's draft intent " +
		"covers intents and intent_events; the table's tenant column is proved by the purge coverage gate.",
	// Remove this entry when F8 PR 2/3 makes the ota.assign fleet-operation kind executable.
	"update-management.ota_assignment_receipts": "written only by AssignWithOTAReceipt " +
		"(backend/services/update-management/model/api_ota_assignment_receipts.go), the receiver for an ota.assign " +
		"fleet-operation line. No served operation writes it in this release: the ota.assign kind is not executable, so " +
		"nothing calls the receiver. The table's tenant column is proved by the purge coverage gate, and the receipt by " +
		"the update-management receipt suites.",
	"device-management.fleet_operation_counters": "the trigger counts protocol-2 lines here for legacy operations, " +
		"and snapshot verification uses the generation field. The probe posts protocol-1 config.set device lists, " +
		"which have neither protocol-2 accounting nor a snapshot to verify.",
	"device-management.fleet_operation_formats": "only snapshot reservations with striped accounting enabled " +
		"have a selector. The probe uses explicit lists. The Postgres storage suite exercises both formats.",
	"device-management.fleet_operation_stripes": "the snapshot planner allocates these buckets with the first " +
		"copy range of a new striped plan after opt-in and writer convergence. Explicit device lists use no stripes, " +
		"including the probe's config.set operations. The Postgres storage suite checks the line deltas.",
	"device-management.fleet_operation_waves": "the snapshot planner freezes wave membership during copy, " +
		"including an implicit first wave. The probe targets explicit device lists, which have no wave assignment.",
	"device-management.fleet_scale_pace_windows": "the shared tenant and instance permit windows are written " +
		"only by the scale pacer, which runs only on an install that opted in to 100k snapshot bulk changes; the " +
		"probe's instance does not, so its explicit lists use operation runtime pacing. The Postgres scale " +
		"pacing suite exercises the shared windows.",
	"device-management.automation_review_break_glass": "written only by a break-glass rollback, " +
		"device-type re-point or device move on a protected profile, which requires a person's sign-in " +
		"with a second factor verified within the policy's step-up age (15 minutes by default). The " +
		"probe's tenant administrator signs in with a password only, so these actions are refused with " +
		"SECOND_FACTOR_REQUIRED by design, exactly like an agent-policy loosening. The table's tenant " +
		"column is proved by the purge coverage gate, and its reads are swept through automationReviewBreakGlass.",
	"device-management.agent_proposals": "the agent-proposal ledger, written only by proposeAlarmAction, " +
		"which accepts nothing but an AI agent's access token carrying alarm:propose; a person's console " +
		"token, like the tenant administrator this probe runs as, is refused with AGENT_ONLY by design. Such " +
		"a token exists only through an act:* OAuth grant behind three switches that are off on the drill " +
		"instance. The table's tenant column is proved by the purge coverage gate, and its reads are swept " +
		"through agentProposals.",
	"device-management.delegated_alarm_proposals": "the delegated alarm ACK ledger, written only by " +
		"submitDelegatedAlarmAck. Every submit first needs the staged " +
		"alarm:propose-delegated-ack grant, which no role, service token or mint can carry in this build, so the " +
		"ledger is never touched. The table's tenant column is proved by the purge coverage gate.",
	"device-management.delegated_alarm_decisions": "the terminal decisions for delegated alarm ACK receipts. " +
		"Both approveDelegatedAlarmAck and rejectDelegatedAlarmAck require a receipt and the staged " +
		"alarm:review-delegated-ack grant, neither available to the probe. The purge coverage gate " +
		"proves the table's tenant column.",
	// ---- the device plane, which the load harness owns ------------------------
	//
	// Presence alone can populate device_states even without measurements. The rig
	// round-trips one short STRING reading on a fresh profile with no rules, so both
	// device_states and latest_measurements must now be covered on every run.
	"device-management.integration_unregistered_devices": "sightings of sender-named devices, written " +
		"only by the ingest path's service-plane lookup (resolveIntegrationDevice). That call needs a " +
		"service token and the integration's bearer token, which is shown once at creation, so a " +
		"tenant user's session cannot make it; the reading uses direct HTTP ingest. The table " +
		"is an observation list (capped, clearable), and its foreign key and tenant column are " +
		"proved by the purge coverage gate.",
	"device-state.latest_locations": "the sweep sends only a measurement. The load harness " +
		"exercises location projection.",
	"device-state.latest_measurement_texts": "the short STRING reading fits inline in latest_measurements. " +
		"Device-state projection tests cover long values.",
	"device-state.projection_affinity_source_dedup": "the device-state affinity applied-member ledger, which " +
		"only the fenced affinity bucket writers write: they are not in this build, and an affinity instance " +
		"refuses to serve without them. It is also off on the drill instance (projection.deviceAffinity defaults " +
		"to off), where the migration creates the table empty. Its tenant column is proved by the purge " +
		"coverage gate and the affinity purge integration test.",
	"device-state.projection_affinity_source_dispositions": "the affinity relay's poison-member record " +
		"(backend/services/device-state/affinity/relay_store.go, sqlRelayTx.dispose), written only by the " +
		"relay, which runs only with projection.deviceAffinity on, on an instance provisioned for it by the " +
		"affinity bootstrap Job. The drill instance runs with it off (the default), where the migration " +
		"creates the table empty. Its tenant column is proved by the purge coverage gate and the affinity " +
		"purge integration test.",
	"device-state.dropped_measurements": "the record of measurement keys the platform discarded at resolution, " +
		"written from device traffic (a key the profile does not declare, with a value that is not a number). " +
		"The reading uses a declared STRING key, so nothing is discarded.",
	// 🔑 event-processing.device_attributes IS NOT HERE, AND IT WAS. The exemption said it
	// is "fed from the event pipeline rather than from the tenant API", and that was simply
	// wrong: setEntityAttribute in device-management PROJECTS into it, so seeding a tenant
	// attribute covers it. The Stale bucket caught the mistake on the next run, which is
	// the entire argument for having that bucket — a wrong exemption failed exactly as
	// loudly as a missing one. event-processing.device_attribute_deletions left the same way:
	// the seed now deletes a throwaway device, and its attributes' removal lands there.
	"device-management.device_revoked_certificates": "a revoked certificate, from a manual revocation or a stored " +
		"CA revocation list. The drill's seed does not revoke anything yet: a revocation changes what the seeded " +
		"devices may do, so seeding one belongs with the slice that gives the drill a certificate device to " +
		"revoke and to prove the refusal on. Correctly empty until then; the purge coverage gate proves the " +
		"table's tenant column.",
	"device-management.device_certificate_renewals": "a certificate replacement pinned beside a device's current " +
		"credential, written when a device that presents a certificate the trust anchor verifies asks to renew. " +
		"The drill's trust anchor is a fixed certificate whose private key is not, and must not be, in this tool, " +
		"so the drill cannot mint a device certificate for it to present. Correctly empty until the rig's simulator " +
		"(the x509 rig) gives the drill a certificate device; renewal is proved end to end by device-management's " +
		"own wire, REST and Postgres tests and by that rig. The purge coverage gate proves the table's tenant column.",
	"device-management.device_past_revoked_serials": "the serials of certificates a renewal retired under a trust " +
		"anchor, written only by a renewal that retires a predecessor. Empty for the same reason as " +
		"device_certificate_renewals: the drill has no device that holds a certificate the drill's keyless anchor could renew.",
	"device-management.pending_certificate_retirement_kicks": "the queue of broker sessions owed an end after a " +
		"certificate renewal retires a credential or an admission is left uncertain. It is written only inside a " +
		"renewal or a certificate admission, so it is empty for the same reason as device_certificate_renewals, " +
		"and drained rows are deleted, so a populated queue would not be a stable thing to watch across an upgrade.",
	"device-management.device_revocation_lists": "the current CA revocation list per issuer under a trust " +
		"anchor, written by putDeviceRevocationList. The door exists, but a list is accepted only if it is " +
		"SIGNED by the anchor's CA (or a CA below it), and the drill's trust anchor is a fixed certificate " +
		"whose private key is not, and must not be, in this tool. Seeding a list means seeding a second " +
		"anchor from a CA the tool mints and signs for; that belongs with the rig's simulator, which gains " +
		"CRL and intermediate minting for exactly this (the x509 rig's revocation steps). The upload itself " +
		"is proved end to end by device-management's own wire, REST and Postgres tests.",
	"device-management.device_revocation_issuers": "one row per issuer a list was ever stored for, carrying " +
		"its CRL-number high-water mark. Written with the first list upload, so it is empty for the same " +
		"reason as device_revocation_lists: the drill cannot sign a list for its keyless anchor.",
	"device-management.device_credential_chain_links": "the path a certificate credential was created " +
		"through, written alongside the credential. The drill's seed pins no X.509 credential (it registers " +
		"no CA), so there is no credential to hang a link off.",
	"device-management.device_configuration_states": "the configuration state a device last REPORTED or synced. " +
		"The only writer is device-management's consumer of the device-reports channel, which acts on " +
		"messages published by a device under its own broker grant; no GraphQL mutation reaches the " +
		"table, so seeding it would mean a device session this drill deliberately does not open. " +
		"Delivery and reporting are proven end to end by the device-management delivery tests. The " +
		"revision a report would answer is covered: entity-attribute-configuration mints " +
		"device_configuration_revisions through the real API.",
	"device-management.device_configuration_reports": "the accepted APPLIED/REJECTED verdict history, " +
		"written in the same transaction as device_configuration_states by the device-reports consumer and " +
		"by nothing else, so it is empty for exactly the reason that table is: no GraphQL mutation reaches " +
		"it and the drill opens no device session. Capture, the previous-release gap rule and the " +
		"maintenance pass are proven by device-management's own unit and Postgres tests.",
	"update-management.device_installed_components": "the versions a device reported running, written by update-management's consumer of the device-reports channel (an inventory report, or an update attempt reaching UPDATED) and by nothing else, so it is empty for the reason update_attempts are: no GraphQL mutation reaches it and the drill opens no device session. The write, its newer-wins rule, the incarnation key and the deletion cascade are proven by update-management's own tests.",
	"update-management.secrets": "the per-tenant download-capability signing key, created on first " +
		"use by GrantDownload -- and the only caller is update-management's consumer of the " +
		"device-reports channel, answering a DEVICE's request to download its current assignment. " +
		"No GraphQL mutation mints a capability, so seeding a key would mean a device session this " +
		"drill deliberately does not open. The assignment and attempt that a grant would answer are " +
		"covered: update-assignment writes both through the real API.",
	"outbound-connectors.lpwan_pending_acks": "a CONFIRMED LoRaWAN downlink waiting for the device's " +
		"acknowledgement. The only writer is the downlink adapter, after a network server accepted the " +
		"downlink, and a row is deleted when the network server's report (or the row's deadline) answers " +
		"the command. The drill runs no network server and the adapter is off by default, so the table " +
		"is empty by construction; seeding a row would assert it rather than the path that writes it. Its " +
		"tenant column is proved by the purge coverage gate, and the matching, settling and deadline " +
		"paths by the lpwan package's store, feed and adapter tests.",
	"device-management.alarms": "alarm objects are RAISED by the REACT pipeline when a rule fires. " +
		"The reading's profile has no rules, and creating an alarm by hand would assert " +
		"the row rather than the engine that produces it.",
	"device-management.alarm_cycle_suppressions": "the suppression stamp on one alarm cycle, written only by " +
		"the alarm cycle-start transaction when an alarm is raised while a window matches. No alarm is raised " +
		"by the reading (see device-management.alarms), so there is no cycle to stamp, " +
		"and stamping a hand-made alarm would assert the row rather than the path that writes it. The window " +
		"itself is seeded (alarm-suppression-window); the stamp's transaction, reads and withholding are " +
		"proved by device-management's model and Postgres tests.",
	"device-management.alarm_cycle_owners": "the companion of one alarm row, holding its current cycle. " +
		"Triggers on alarms are its only writer, and the reading raises no alarm (see " +
		"device-management.alarms). TestAlarmCyclesPreserveSameTimestampReraises and " +
		"TestAlarmCyclesResumeUnderLiveWriter cover it on Postgres, and migrationdiff's purge drill seeds it.",
	"device-management.alarm_cycles": "the history of alarm cycles, written by the same triggers when an " +
		"alarm is raised. The reading raises none (see device-management.alarms). " +
		"TestAlarmCyclesPreserveSameTimestampReraises, TestAlarmCyclesInterruptedCutoverAndReplay and " +
		"TestAlarmCyclesRetentionAndLateACK cover it on Postgres, and migrationdiff's purge drill seeds it.",
	"device-management.alarm_cycle_milestones": "the acknowledge and clear of one alarm cycle, written by " +
		"the same triggers. The reading raises no alarm to acknowledge or clear (see " +
		"device-management.alarms). TestAlarmCyclesPreserveSameTimestampReraises and " +
		"TestAlarmCyclesACKDuringExpiry cover it on Postgres, and migrationdiff's purge drill seeds it.",
	"device-management.alarm_dispositions": "an operator's label on one alarm cycle, written by " +
		"setAlarmDisposition on an alarm that exists. The reading raises no alarm " +
		"(see device-management.alarms), so there is nothing to label, and labelling a hand-made " +
		"alarm would assert the row rather than the path that produces it. The label's write, reads, " +
		"scope and alarm cascade are proved by device-management's own model, wire and Postgres tests.",
	"notification-management.notification_deferrals": "a page HELD by a policy's quiet hours. The only " +
		"writer is DeferNotifications, called by the policy notifier when an ALARM state change arrives " +
		"inside a quiet stretch, and the row is deleted when it is released. No alarm is raised in a " +
		"profile without rules (see device-management.alarms), so nothing is held. The policy's " +
		"quiet-hours configuration itself lives on notification_policies, which the seed covers.",
	"notification-management.notification_attempts": "the delivery ledger: one row per attempt to send " +
		"an ALARM's notification through a channel. The only writer is the policy notifier's " +
		"AttemptLedger, after it tries a channel for an alarm state change, an escalation or a quiet-hours " +
		"release. The reading raises no alarm (see device-management.alarms), " +
		"so nothing is attempted and nothing is recorded.",
	"event-processing.rule_stats": "written only by RuleStatStore.RecordFire, i.e. when a rule actually " +
		"FIRES. The reading's profile has no rules to fire.",
	"event-processing.rule_stat_sweeps": "written only by the hourly stranded rule-stat sweep, in the " +
		"transaction that deletes a superseded version's rule_stats rows after a week without a fire. " +
		"No fire means no rule_stats row to sweep (see event-processing.rule_stats), so no record. The " +
		"record and its delete are proved by event-processing's Postgres sweep tests.",

	// ---- everything downstream of a rule that RUNS ---------------------------
	//
	// 🔴 ONE REASON, FOUR TABLES, and it is worth stating once rather than four times.
	// Both seeded detection rules are authored DISABLED, deliberately: the probe asserts
	// that a rule document and its scope survive an upgrade, not that the engine runs.
	// Everything below follows from that, through a chain that is not obvious and was
	// measured rather than assumed —
	//
	//   scopedRulesInSnapshot() skips `!r.Enabled`, so a disabled rule contributes no
	//   DetectionRuleScopeRef; syncProfileScopeRefsAndEnroll() is what ENROLLS a group,
	//   and it is called at profile publish with exactly that set; and group membership
	//   is materialised LAZILY by that enrollment, not by publishing the group.
	//
	// Measured proof of the last step: the dynamic group IS published on every run —
	// entity_group_versions is covered — and its memberships are still empty. Publishing
	// a group freezes its selector; it does not resolve it.
	"device-management.detection_rule_scope_refs": "written only for a profile's ENABLED group-scoped " +
		"rules, at profile publish. Both seeded rules are disabled by design (see above), so the " +
		"desired scope-ref set is correctly empty.",
	"device-management.entity_group_facet_refs": "written when a group is ENROLLED, which happens via a " +
		"profile's enabled scoped rules. No enabled scoped rule, no enrollment, no facet refs — even " +
		"though the group is published and its selector does name a facet.",
	"device-management.entity_group_memberships": "materialised lazily by the same enrollment, not by " +
		"publishing the group. Measured: the group publishes successfully on every run and this stays " +
		"empty, which is what shows membership follows enrollment rather than publication.",
	"event-processing.detect_rules": "projected from a DetectionRulesPublishedEvent, and the publish gate " +
		"submits only a profile's ENABLED draft rules. Both seeded detection rules are authored " +
		"DISABLED on purpose: the probe asserts that the rule document and its scope survive an " +
		"upgrade, not that the engine runs. Enabling one to fill this table would change what the " +
		"drill claims, so it is a decision rather than an omission.",

	// ---- queues that are empty once they have caught up -----------------------
	"device-management.pending_session_kicks": "the provisioning session-kick queue: a row is written in the " +
		"transaction of a profile revoke or a device reset, and deleted once the broker's responder confirmed " +
		"the device's sessions ended. A seed that revokes or resets with a healthy responder leaves it empty; " +
		"a row that stays means the kick is still owed, which the repeat of that operation retries.",
	"device-management.pending_revocation_kicks": "the certificate-revocation kick queue: a row is written in the " +
		"transaction of a revocation (a manual revoke or a CRL upload) for each device whose live sessions it " +
		"ends, rescheduled when the first sweep is confirmed and deleted when the re-sweep about ten seconds " +
		"later is. The seed revokes nothing, so it is empty; a row that stays means the kick is still owed, " +
		"which a repeat of the revocation retries.",
	"device-management.pending_revocation_expansions": "the marker of a certificate revocation whose per-device " +
		"kick rows are not written yet: a revocation writes one in the transaction that holds the trust anchor, " +
		"and the expansion that follows it (or the background drain) writes the device rows and deletes it. " +
		"The seed revokes nothing, so it is empty; a row that stays means the expansion is owed.",
	"device-management.pending_revocation_expansion_serials": "the serials a CRL upload newly revoked, kept with " +
		"their marker until it is expanded. Empty whenever no marker is pending.",
	"device-management.pending_ownership_facts": "the ownership outbox: a row lives from the commit of " +
		"a write that may move a device's owners until device-management's drain, which runs every " +
		"second, has published the device's anchors to device-state. Every edge the seed writes queues " +
		"one, so the writer is exercised; empty afterwards is the drain having caught up. A row still " +
		"here a few seconds after the seed means ownership facts are not reaching the broker, which is " +
		"a finding this bucket should report.",
	"device-management.pending_alarm_events": "alarm transitions awaiting broker acknowledgement or retained in quarantine; inspect relay health and alarm_events_quarantined if rows remain on a healthy instance.",
	"device-management.pending_entity_deletions": "the deletion outbox: a row is written in the transaction " +
		"of an entity delete and removed once device-management's drain, which runs every second, has had " +
		"the deletion fact acknowledged by the broker. No API call leaves a row behind on a healthy instance: " +
		"the seed deletes nothing (it seeds one of every entity so the drill can watch them survive), and a " +
		"seeded delete would still be drained to empty before the sweep reads. A row that stays here means " +
		"deletion facts are not reaching the broker, which is a finding this bucket should report.",
	"device-management.pending_attribute_repairs": "the queue of attribute keys whose duplicate live rows " +
		"the one-live-row-per-key migration collapsed: only that migration writes a row, and only for a key " +
		"that already had two live rows when it ran; the unique index it builds keeps any later write from " +
		"making another. The seed leaves no key with two live rows, so there is nothing to collapse and it is empty; " +
		"device-management's drain removes each row once the key's group membership and configuration are " +
		"repaired, so a row that stays means that repair is failing, which is a finding this bucket should report.",
	"device-management.effect_permits": "the automation-to-device effect permit receipts. Nothing in the served " +
		"path reserves a permit yet: automation delivery is gated off and only tests call the primitive, so no " +
		"API request can write a row and empty is the only state an instance can be in. A row here means " +
		"something reserved a device permit, which this release has no caller to do.",
	"device-management.agent_effect_outboxes": "the agent-execution outbox: a row lives from the commit of an " +
		"approved agent proposal's execution until the effect relay has published its event and the broker " +
		"has acknowledged it. Only an executed agent proposal writes one and the seed proposes nothing " +
		"(actuation is off by default), so empty is the normal state; a row that stays here means executed " +
		"effects are not reaching the broker, which is a finding this bucket should report.",
	"command-delivery.agent_proposals": "the agent command-proposal ledger. Only an AI agent's access token " +
		"carrying command:propose may write it, and only while infrastructure.mcp.commandProposals is on " +
		"(off by default and on no drill instance); a person's console token, like the tenant administrator " +
		"this probe runs as, is refused by design. The table's tenant column is proved by the purge " +
		"coverage gate.",
	"command-delivery.agent_actuation_fences": "command-delivery's per-tenant local kill fence: a row " +
		"appears when the first agent command execution of a tenant seeds it or when a kill event for the " +
		"tenant is applied. The seed neither executes an agent proposal nor kills one, so no row is " +
		"expected; an absent row means \"never killed\".",
	"device-management.agent_actuation_fences": "the per-tenant local kill fence: a row appears when the " +
		"first agent execution of a tenant seeds it or when a kill event for the tenant is applied. Agent " +
		"actuation is off by default and the seed neither executes an agent proposal nor kills one, so no " +
		"row is expected; an absent row means \"never killed\".",

	"device-management.device_replacements": "The sweep tenant seeds against the build under test, which refuses replaceDevice until physical " +
		"replacement can close and drain the outgoing unit's work (the device-replacement row is Withheld). The upgrade drill still " +
		"writes one against the baseline and reads it back. Remove this entry with the Withheld.",
	"device-management.unit_replacements":    "Only a qualified replacement can prepare a unit transition. The baseline journal is historical and cannot establish owner acknowledgements. The purge drill covers the outbox.",
	"command-delivery.unit_admission_gates":  "The command owner creates this gate during physical unit admission or closure. Neither path is enabled for the baseline seed. The purge drill exercises both tenants.",
	"update-management.unit_admission_gates": "The update owner creates this gate during physical unit admission or closure. Neither path is enabled for the baseline seed. The purge drill exercises both tenants.",

	"command-delivery.control_budget_scopes":  "Command effect reservations are dormant. Only isolated fixtures supply an interlock policy.",
	"device-management.control_budget_scopes": "Bulk line reservations are dormant. Only isolated fixtures supply an interlock policy.",

	"command-delivery.control_activation_identities":  "command activation is not served. The owner migration and purge drill cover this private tenant fence.",
	"command-delivery.command_dispatch_gates":         "Private dispatch coordination is dormant. Covered by the owner migration and purge drill.",
	"command-delivery.command_dispatch_reservations":  "Private dispatch coordination is dormant. Covered by the owner migration and purge drill.",
	"command-delivery.control_handoff_receipts":       "Private dispatch coordination is dormant. Covered by the owner migration and purge drill.",
	"command-delivery.control_activation_undo":        "PREPARE captures a private before-image. Activation is dormant and the purge drill seeds this table.",
	"command-delivery.control_activation_aborts":      "Only a signed ABORT writes a tombstone. Activation is dormant and the purge drill seeds this table.",
	"command-delivery.control_delivery_holds":         "The owner requires a signed delivery operation. Activation is dormant and the purge drill seeds this table.",
	"command-delivery.control_external_route_history": "External grant history is dormant while enforcement is compiled off. The purge drill seeds this table.",
	"command-delivery.control_route_exclusions":       "Only the owner's route closure writes it, and nothing serves that operation yet. The purge drill seeds this table.",
	"command-delivery.control_activation_releases":    "command activation is not served. The owner migration and purge drill cover this private release history.",
	"command-delivery.control_writer_admission":       "the instance-wide writer floor singleton, with an enforced NULL tenant marker. The purge drill checks that it survives.",
	"command-delivery.control_writer_generations":     "instance-wide writer login registrations with an enforced NULL tenant marker. Nothing registers one yet; the purge drill seeds one and checks that it survives.",
	"device-management.control_writer_admission":      "the instance-wide writer floor singleton, with an enforced NULL tenant marker. The purge drill checks that it survives.",
	"device-management.control_writer_generations":    "instance-wide writer login registrations with an enforced NULL tenant marker. Nothing registers one yet; the purge drill seeds one and checks that it survives.",

	"command-delivery.control_activation_stages": "a tenant's prepared activation stamp in command-delivery. " +
		"A row exists only while the coordinator has an epoch prepared, and only isolated fixtures drive the " +
		"coordinator: no served policy change can prepare an epoch.",
	"device-management.control_activation_identities": "DM activation identity is written only by the unserved signed coordinator. Ordinary configuration writes cannot stage a tenant.",
	"device-management.control_activation_undo":       "PREPARE captures a private before-image. Activation is dormant and the purge drill seeds this table.",
	"device-management.control_activation_aborts":     "Only a signed ABORT writes a tombstone. Activation is dormant and the purge drill seeds this table.",
	"device-management.control_delivery_holds":        "The owner requires a signed delivery operation. Activation is dormant and the purge drill seeds this table.",
	"device-management.control_route_exclusions":      "Only the owner's route closure writes it, and nothing serves that operation yet. The purge drill seeds this table.",
	"device-management.control_activation_releases":   "DM release proofs require signed coordinator authorization. Ordinary configuration writes cannot release a tenant.",
	"device-management.control_hold_intents": "a control hold waiting for commands already being sent to finish. " +
		"A row exists only while a tenant is enforced, and this release enforces nothing.",
	"device-management.control_activation_stages": "a tenant's prepared activation stamp in device-management. " +
		"A row exists only while the coordinator has an epoch prepared, and only isolated fixtures drive the " +
		"coordinator: no served policy change can prepare an epoch.",

	"user-management.iam_control_activation_events":       "operator-only activation audit trail. The enforcement build gate prevents a live PREPARE.",
	"user-management.iam_control_activation_requests":     "operator-only activation and return requests. The purge drill covers both tenants.",
	"user-management.iam_control_activation_returns":      "operator-only SHADOW return queued behind an unfinished activation. The purge drill seeds both tenants.",
	"user-management.iam_control_activation_signing_keys": "instance-wide public keys with an enforced NULL tenant marker. The purge drill checks that they survive.",
	"user-management.iam_control_delivery_recovery":       "operator-only recovery decisions after ENFORCE commits. Enforcement is compiled off. The purge drill seeds both tenants.",
	"user-management.iam_control_placement_intervals":     "operator-only routes that owner-assisted activations rely on. The enforcement build gate prevents a live PREPARE; the purge drill seeds both tenants.",
	"user-management.iam_control_policy_epoch_version":    "instance-wide marker with an enforced NULL tenant column, written only when an activation opens. The enforcement build gate prevents a live PREPARE.",
	"user-management.iam_control_activation_receipts":     "operator-only owner proofs and release decisions. The purge drill exercises a release for each tenant.",
	"user-management.iam_control_shadow_receipts":         "operator-only receipts for explicit SHADOW no-ops. The purge drill seeds both tenants.",

	// ---- written only by the instance operator ----------------------------------
	"user-management.iam_control_admission_policy_revisions": "the revision history of a tenant's " +
		"control admission policy. Only setTenantControlAdmissionPolicy on the admin plane writes it, " +
		"and that requires the instance-level tenant:write a tenant administrator, the principal this " +
		"probe runs as, does not hold; a tenant with no row reads the instance default (SHADOW), which " +
		"is every tenant's state on an instance nobody has changed. The table's tenant column is " +
		"proved by the purge coverage gate.",

	// ---- written only by a decode that runs --------------------------------------
	"device-management.profile_decoder_healths": "per-replica decode tallies, written by the resolver's " +
		"accounting flusher when an integration uplink is decoded by a profile's published decoder. The " +
		"seed ingests no uplink through an integration, so no decode runs and no tally exists.",
	"device-management.profile_decoder_samples": "stored failing uplinks, kept for the decoder test panel. " +
		"The only writer is the decode accounting flusher (processor/decode_accounting.go, through " +
		"StoreDecoderSample), when a profile's published decoder FAILS an uplink an integration posted. " +
		"The seed ingests no uplink through an integration, so no decode runs, none fails, and no sample " +
		"exists. The write, its per-profile cap and its trim are proved by device-management's model and " +
		"Postgres tests, and hack/decoder-rig.sh drives a real failing decode end to end.",

	// ---- per-area journals, correctly empty ----------------------------------
	//
	// 🔑 Confirmed rather than assumed: device-management.audit_events is NOT among the
	// uncovered tables, which is what shows the mechanism is per-area rather than broken.
	"device-state.audit_events": "the audit journal is written by the core mutation callbacks in the " +
		"area that handled the write, and device-state serves no tenant create/update/delete at all " +
		"(its only mutation is demoteAssertedPresence). An empty journal there is the correct state.",
	"event-processing.audit_events": "same mechanism: event-processing's tenant-plane mutations are " +
		"draftDetectionRuleFromText and a stream subscription, neither of which is an entity write.",

	// ---- the record of things that did NOT happen -----------------------------
	"user-management.dead_letters": "a row here means a consumer accepted a message and then " +
		"failed to complete it after every delivery attempt. The drill exercises the platform " +
		"WORKING, so an empty table is the correct outcome — and a drill that produced one would " +
		"be reporting a defect in something else, not coverage of this. It carries tenant_id and " +
		"is swept by the ordinary tenant purge like any other tenant-bearing table.",

	// ---- instance-only secrets ------------------------------------------------
	"user-management.secrets": "user-management's secret store holds only INSTANCE-scoped rows — " +
		"the sealed private half of the active JWT signing key, whose tenant_id is the empty " +
		"instance sentinel. Nothing in user-management writes a tenant-scoped secret, so no " +
		"tenant can own a row here. The table carries tenant_id only because it is core's shared " +
		"secret-store table, which the other secret-store areas do fill per tenant.",
	"device-management.secrets": "device-management's secret store holds only INSTANCE-scoped rows — " +
		"the sealed bulk-change evidence registry and signing-key seeds, whose tenant_id is the empty " +
		"instance sentinel. Nothing in device-management writes a tenant-scoped secret, so no tenant " +
		"can own a row here. The table carries tenant_id only because it is core's shared " +
		"secret-store table.",
	"ai-inference.secrets": "ai-inference's secret store holds only INSTANCE-scoped rows — an AI " +
		"provider's write-only API key, keyed by AIProviderSecretRef (scope instance, tenant_id the " +
		"empty instance sentinel). Providers are instance-wide, operator-managed records; nothing in " +
		"ai-inference writes a tenant-scoped secret, so no tenant can own a row here. The table " +
		"carries tenant_id only because it is core's shared secret-store table.",

	// ---- runtime state of a delivery mechanism -------------------------------
	"notification-management.notification_states": "escalation state for a notification the policy has " +
		"actually dispatched. It follows an ALARM, which follows a rule firing, which the drill does " +
		"not do — so it is downstream of two things that are exempt above for their own reasons.",

	// ---- usage receipts of actions the drill does not take -------------------
	"outbound-connectors.tenant_usage_connector_receipts": "one row per REACT connector dispatch handed " +
		"to a sender, written only by the dispatch executor. A dispatch follows a rule firing a connector " +
		"action, and both seeded detection rules are authored disabled (detect_rules above), so no dispatch " +
		"exists to record. The connector itself is seeded and read back; the purge coverage gate proves " +
		"the table's tenant column.",
	"ai-inference.tenant_usage_ai_receipts": "one row per tenant inference that resolved a provider and " +
		"was about to call it. Providers are instance-wide records the drill does not register " +
		"(ai-inference.secrets above), so no tenant inference reaches a provider and none is recorded. " +
		"The purge coverage gate proves the table's tenant column.",
	"device-management.tenant_usage_inventory": "one row per tenant per SEALED UTC day: the registry " +
		"balance at day-end, written only by sealUsageInventory " +
		"(backend/services/device-management/internal/usageinventory/usage_inventory.go), and only by a " +
		"pass that runs within three seconds of UTC midnight while it holds SHARE on devices; a missed " +
		"midnight writes neither the seal nor any row. A day still in progress has no balance yet, so a " +
		"tenant seeded and swept inside one UTC day correctly holds none. This exemption holds only while " +
		"no sealed day covers the tenant's devices: tableSweepExemptUnless lifts it automatically once a " +
		"sealed day's cutoff falls after the tenant's earliest live device, and the table must then hold a " +
		"row. The seeded devices themselves are covered, and the purge coverage gate proves the table's " +
		"tenant column.",
	"command-delivery.tenant_usage_commands": "the daily totals can be empty until the first covered " +
		"admission is sealed. Batches can already have moved some counts here during a drain.",
	"command-delivery.tenant_usage_command_stripes": "the admission trigger writes per-writer counts " +
		"that the daily seal consumes. No stripe remains when all admissions have been folded.",

	// ---- instance-level role grants --------------------------------------------
	"user-management.iam_identity_system_roles": "joins an identity to a SYSTEM role, and only the " +
		"operator's catalogue can be one: every path that assigns system roles resolves them through " +
		"CatalogueRolesByScopeTokens (scope system, tenant_id IS NULL), and a tenant can define only " +
		"tenant-scope roles. The table reaches a tenant solely through role_id -> iam_roles.tenant_id, " +
		"the edge tenant-owned roles added, and no system-role row can point at a tenant's role, so it " +
		"is empty for every tenant by construction. The tenant-owned role itself is covered: " +
		"tenant-role writes iam_roles through the real API.",

	// ---- single sign-on is NOT here, and it used to be --------------------------
	//
	// iam_idp_connection_tenants and iam_idp_role_mappings were exempt while the drill had no
	// identity provider the instance could create a connection against. It has one now (a
	// stub the rig installs and the instance is configured to trust, hack/lib/
	// sso-stub-idp.sh), and `apiprobe seed --idp-issuer` writes a connection that serves the
	// probe tenant and maps a group to a role (sso.go). Both tables therefore hold rows, and
	// an exemption on either would be reported STALE. A run with no provider named leaves
	// them UNCOVERED, which is the intended signal: a drill that can no longer create a
	// connection has stopped covering them.

	// ---- campaign execution state -------------------------------------------
	//
	// The seeded campaign is created SWITCHED OFF (entities.go, "campaign"), because an
	// enabled one fires commands at the seeded group's devices and a drill row must be inert.
	// The stored definition is what an upgrade must keep, and it is read back through
	// campaign; these two tables are the execution it would have produced.
	"command-delivery.campaign_cycles": "one row per planned firing of a campaign, written only by the " +
		"scheduler's planCampaign -> materializeCycle, which skips a campaign that is not enabled. The drill's " +
		"campaign is created switched off so that it never commands a device, so it has no cycle to plan; " +
		"the campaign definition itself is seeded and read back. The purge coverage gate proves the table's " +
		"tenant column.",
	"command-delivery.campaign_elements": "one row per device per step of a planned cycle, written " +
		"alongside the cycle by materializeCycle. Empty for the same reason as campaign_cycles: the seeded " +
		"campaign is switched off, so no cycle exists to expand into elements.",
}

// tableSweepExemptUnless makes an exemption conditional. The condition reports whether
// rows ARE expected for the tenant right now; when it does, the exemption is lifted for
// that scan and the table must be Covered (zero rows is then UNCOVERED, a real finding).
// When it does not, the static exemption stands in both directions. A condition that
// errors fails the sweep: it never defaults to exempt.
var tableSweepExemptUnless = map[string]func(ctx context.Context, db *gorm.DB, tenant string) (rowsExpected bool, why string, err error){
	"device-management.tenant_usage_inventory":      usageInventoryRowsExpected,
	"command-delivery.tenant_usage_commands":        usageCommandsRowsExpected,
	"command-delivery.tenant_usage_command_stripes": usageStripesRowsExpected,
}

// usageInventoryRowsExpected: sealUsageInventory inserts a seal for day D and, in the same
// transaction, a row for every tenant with a live device that is not mid-purge at cutoff
// D+1 00:00 UTC. So the tenant must hold a row iff some sealed day's cutoff falls after
// the earliest created_at among its live devices.
func usageInventoryRowsExpected(ctx context.Context, db *gorm.DB, tenant string) (bool, string, error) {
	var day *string
	err := db.WithContext(ctx).Raw(`SELECT to_char(min(s.day), 'YYYY-MM-DD')
		FROM "device-management".usage_inventory_seals s
		WHERE (s.day + 1)::timestamp AT TIME ZONE 'UTC' > (
			SELECT min(d.created_at) FROM "device-management".devices d
			WHERE d.tenant_id = ? AND d.deleted_at IS NULL
		)
		AND NOT EXISTS (
			SELECT 1 FROM "device-management".purged_tenants p
			WHERE p.token = ? AND p.completed_at IS NULL
		)`, tenant, tenant).Scan(&day).Error
	if err != nil {
		return false, "", err
	}
	if day == nil {
		return false, "", nil
	}
	return true, "sealed day " + *day + " covers the tenant's live devices", nil
}

// The admission clock can cross midnight after created_at. A stripe on
// the following day can therefore explain a missing boundary-day total.
// The partial installation day and batches committed during a drain can
// have totals before the first published day. Neither proves coverage.
// The trigger counts from the migration itself, which runs the day before
// first_day, so admissions from that installation day on are in scope: a
// broken trigger must not hide behind first_day being tomorrow.
type commandUsageWindow struct {
	SealedThrough, DrainedThrough *time.Time
	FirstAdmission, LastAdmission *time.Time
	FirstTotal, LastStripe        *time.Time
}

func (w commandUsageWindow) expected() (totals, stripes bool) {
	sealed := w.SealedThrough
	closed := sealed
	if w.DrainedThrough != nil && (closed == nil || closed.Before(*w.DrainedThrough)) {
		closed = w.DrainedThrough
	}
	totals = w.FirstTotal != nil && closed != nil && !w.FirstTotal.After(*closed)
	stripes = w.LastStripe != nil && (sealed == nil || w.LastStripe.After(*sealed))
	if sealed != nil && w.FirstAdmission != nil {
		// created_at is read before the INSERT executes and the trigger reads its own
		// clock, so an admission stamped on the boundary day may have been counted on
		// the next one. A later admission therefore proves nothing about the boundary
		// day; it is expected only when no stripe is outstanding to explain its absence.
		totals = totals || w.FirstAdmission.Before(*sealed) || (w.FirstAdmission.Equal(*sealed) && !stripes)
	}
	// Even during a drain a covered admission cannot disappear from both tables.
	if w.LastAdmission != nil && (!totals || closed == nil || w.LastAdmission.After(*closed)) {
		stripes = true
	}
	return totals, stripes
}

// Read the optional drain via the row's JSON representation so the probe
// also works against a baseline whose coverage row predates that column.
func commandUsage(ctx context.Context, db *gorm.DB, tenant string) (commandUsageWindow, error) {
	var w commandUsageWindow
	err := db.WithContext(ctx).Raw(`SELECT c.sealed_through, (to_jsonb(c)->>'drained_through')::date AS drained_through,
		a.first_admission, a.last_admission,
		(SELECT min(day) FROM "command-delivery".tenant_usage_commands WHERE tenant_id = ?) AS first_total,
		(SELECT max(day) FROM "command-delivery".tenant_usage_command_stripes WHERE tenant_id = ?) AS last_stripe
		FROM "command-delivery".usage_command_coverage c
		CROSS JOIN LATERAL (
			SELECT (min(created_at) AT TIME ZONE 'UTC')::date AS first_admission,
				(max(created_at) AT TIME ZONE 'UTC')::date AS last_admission
			FROM "command-delivery".commands
			WHERE tenant_id = ? AND created_at >= ((c.first_day - 1)::timestamp AT TIME ZONE 'UTC')
		) a`, tenant, tenant, tenant).Take(&w).Error
	return w, err
}

func usageCommandsRowsExpected(ctx context.Context, db *gorm.DB, tenant string) (bool, string, error) {
	w, err := commandUsage(ctx, db, tenant)
	totals, _ := w.expected()
	return totals, "a closed UTC day covers accepted commands", err
}

func usageStripesRowsExpected(ctx context.Context, db *gorm.DB, tenant string) (bool, string, error) {
	w, err := commandUsage(ctx, db, tenant)
	_, stripes := w.expected()
	return stripes, "the tenant has admissions awaiting a daily fold", err
}

// liftedExemption records a conditional exemption that was dropped for this scan.
type liftedExemption struct {
	Table string
	Why   string
}

// effectiveExemptions returns the exemptions in force for this scan: the static map minus
// every entry whose condition (for a table actually present in the plan) reports rows
// expected. The static map is never mutated.
func effectiveExemptions(
	ctx context.Context,
	db *gorm.DB,
	tenant string,
	present map[string]bool,
	static map[string]string,
	conds map[string]func(context.Context, *gorm.DB, string) (bool, string, error),
) (map[string]string, []liftedExemption, error) {
	eff := make(map[string]string, len(static))
	for k, v := range static {
		eff[k] = v
	}
	var lifted []liftedExemption
	for table, cond := range conds {
		if !present[table] {
			continue
		}
		if _, ok := eff[table]; !ok {
			continue
		}
		expected, why, err := cond(ctx, db, tenant)
		if err != nil {
			return nil, nil, failWith(exitSetup, "could not evaluate the exemption condition for %s: %w", table, err)
		}
		if expected {
			delete(eff, table)
			lifted = append(lifted, liftedExemption{Table: table, Why: why})
		}
	}
	sort.Slice(lifted, func(i, j int) bool { return lifted[i].Table < lifted[j].Table })
	return eff, lifted, nil
}

func runTableSweep(ctx context.Context, argv []string) error {
	fs := flagSetFor("tablesweep")
	var dsn, tenant string
	fs.StringVar(&dsn, "dsn", "",
		"PostgreSQL connection `string` for the instance database, WITHOUT a password (use PGPASSWORD)")
	fs.StringVar(&tenant, "tenant", "apiprobe", "tenant `token` the seed wrote under")
	deployedFn := bindDeployedAreas(fs)
	if err := fs.Parse(argv); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	deployed, err := deployedFn()
	if err != nil {
		return err
	}
	if dsn == "" {
		return failWith(exitSetup, "--dsn is required")
	}
	if err := checkDSNCarriesNoPassword(dsn); err != nil {
		return err
	}
	if tenant == "" {
		return failWith(exitSetup, "--tenant may not be empty")
	}

	// Silent logger: gorm's default prints every statement it runs, and the statements
	// here are catalog queries nobody wants and row counts the report states better.
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		return failWith(exitSetup, "could not open the instance database: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return failWith(exitSetup, "could not reach the instance database: %w", err)
	}
	defer func() { _ = sqlDB.Close() }()
	if err := sqlDB.PingContext(ctx); err != nil {
		return failWith(exitSetup, "could not reach the instance database: %w", err)
	}

	rep, err := awaitTableCoverage(ctx, func(opts *sql.TxOptions) (tableSweepReport, error) {
		var report tableSweepReport
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var err error
			report, err = scanTableCoverage(ctx, tx, tenant, deployed)
			return err
		}, opts)
		return report, err
	})
	if err != nil {
		return err
	}
	for _, a := range deployed.undeployed() {
		fmt.Printf("    not measured: %s - %s; no table of its exists in this database\n", a, notDeployedReason(a))
	}
	printTableSweep(rep, tenant)
	if !rep.ok() {
		return failWith(exitCoverage, "%s", tableSweepFailure(rep))
	}
	return nil
}

// Keep the rig's three-minute budget for the control observer's 30s flush
// and event-processing's partition handover (~50s). Only a complete scan
// can pass. Never pool rows across attempts or retry a failed query.
func awaitTableCoverage(ctx context.Context, scan func(*sql.TxOptions) (tableSweepReport, error)) (tableSweepReport, error) {
	deadline := time.Now().Add(3 * time.Minute)
	for {
		// Residue issues one SELECT per table. Take one snapshot per attempt,
		// closing it before waiting so the next attempt sees new commits.
		rep, err := scan(&sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if err != nil || rep.ok() || !time.Now().Before(deadline) {
			return rep, err
		}
		select {
		case <-ctx.Done():
			return tableSweepReport{}, ctx.Err()
		case <-time.After(10 * time.Second):
		}
	}
}

func scanTableCoverage(ctx context.Context, db *gorm.DB, tenant string, deployed deployedAreas) (tableSweepReport, error) {
	plan, err := tenantpurge.Classify(ctx, db)
	if err != nil {
		return tableSweepReport{}, failWith(exitSetup, "could not classify the instance database: %w", err)
	}
	actionable := plan.Actionable()
	if len(actionable) < tableSweepFloor {
		return tableSweepReport{}, failWith(exitSetup,
			"the classifier found only %d tenant-scoped table(s), and a real instance has at least %d.\n"+
				"    Every check below would pass vacuously on a set this small, so this refuses to\n"+
				"    report a result. The usual causes are a connection to the wrong database on the\n"+
				"    right server, or an instance whose migrations have not run.",
			len(actionable), tableSweepFloor)
	}

	// Residue counts THIS tenant's rows per table with the sweep's own predicate, and
	// omits the tables contributing none — so its result is the covered set, and the
	// gap is everything in Actionable() it did not mention.
	//
	// The tenant is live and no purge is running, so the epoch is a stand-in: it locates the
	// rows a purge at this moment would have retained, which is none, and only the retained
	// half of the result reads it. Tables, the only half read here, does not.
	res, err := tenantpurge.Residue(ctx, db, plan, tenant, time.Now().UTC())
	if err != nil {
		return tableSweepReport{}, failWith(exitSetup, "could not count rows for tenant %q: %w", tenant, err)
	}
	rows := make(map[string]int64, len(res.Tables))
	for _, t := range res.Tables {
		rows[t.Table.String()] = t.Rows
	}

	// An area declared undeployed must have no tables: a schema is proof it ran. This is
	// what keeps --deployed-areas from being a way to measure less and call it the same.
	names := make([]string, 0, len(actionable))
	for _, e := range actionable {
		names = append(names, e.Table.String())
	}
	if err := checkUndeployedAreasHaveNoTables(names, deployed); err != nil {
		return tableSweepReport{}, err
	}
	present := make(map[string]bool, len(names))
	for _, n := range names {
		present[n] = true
	}
	eff, lifted, err := effectiveExemptions(ctx, db, tenant, present, tableSweepExemptions, tableSweepExemptUnless)
	if err != nil {
		return tableSweepReport{}, err
	}
	rep := reconcileTableCoverage(actionable, rows, eff)
	rep.Lifted = lifted
	return rep, nil
}

func printTableSweep(rep tableSweepReport, tenant string) {
	fmt.Printf("TABLE SWEEP — tenant %q, %d tenant-scoped table(s)\n", tenant, rep.Total)
	fmt.Printf("    %d covered, %d exempt, %d UNCOVERED, %d STALE exemption(s)\n",
		len(rep.Covered), len(rep.Exempt), len(rep.Uncovered), len(rep.Stale))
	for _, l := range rep.Lifted {
		fmt.Printf("    exemption lifted: %s - %s, so it must hold a row\n", l.Table, l.Why)
	}
}

func tableSweepFailure(rep tableSweepReport) string {
	var b strings.Builder
	if n := len(rep.Uncovered); n > 0 {
		fmt.Fprintf(&b, "%d of %d tenant-scoped table(s) hold no row for the seeded tenant:\n",
			n, rep.Total)
		for _, tc := range sorted(rep.Uncovered) {
			fmt.Fprintf(&b, "    %-56s %s\n", tc.Table, tc.Class)
		}
		b.WriteString(
			"\n  \"One of every entity\" is not true of this instance. Two ways to make it true,\n" +
				"  and they are not interchangeable:\n\n" +
				"    1. EXTEND THE SEED in entities.go so the table gets a row. This is the answer\n" +
				"       whenever the table belongs to something a tenant can create through the API,\n" +
				"       and it is the answer that widens what the upgrade drill can see.\n" +
				"    2. ADD AN EXEMPTION to tableSweepExemptions, WITH THE REASON the table is\n" +
				"       legitimately empty. A reason amounting to \"the seed does not write it\" is the\n" +
				"       finding restated, not an exemption.\n")
	}
	if n := len(rep.Stale); n > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%d exemption(s) name a table that now HOLDS rows:\n", n)
		for _, tc := range sorted(rep.Stale) {
			fmt.Fprintf(&b, "    %-56s %d row(s)\n        exempted because: %s\n",
				tc.Table, tc.Rows, tc.Reason)
		}
		b.WriteString(
			"\n  Delete those entries. An exemption is a standing statement that a table SHOULD be\n" +
				"  empty; once it is not, the statement is false and nobody is watching it. This is\n" +
				"  the counterweight that makes granting exemptions safe, so it is a failure rather\n" +
				"  than a note.\n")
	}
	return b.String()
}

func sorted(in []tableCoverage) []tableCoverage {
	out := append([]tableCoverage(nil), in...)
	sort.Slice(out, func(i, j int) bool { return out[i].Table < out[j].Table })
	return out
}

// checkDSNCarriesNoPassword refuses a connection string with the password in it.
//
// 🔴 REFUSED RATHER THAN REDACTED, and the difference is the whole point. A password on
// argv is readable by any process on the machine through /proc/<pid>/cmdline for as long
// as this runs, and it is one `set -x` away from a CI step log that anyone with
// repository read can fetch for ninety days. Redacting it from THIS tool's error
// messages would address neither, while looking like it had.
//
// There is no cost to refusing, which is why it can be a hard rule: the driver reads
// PGPASSWORD. Measured against a real PostgreSQL 17, three ways, because "the library
// probably supports the libpq variables" is exactly the assumption that would leave the
// tool silently connecting as a passwordless user if it were wrong — no password at all
// FAILS, the correct PGPASSWORD with a bare DSN CONNECTS, and a wrong PGPASSWORD FAILS.
// The middle case alone would have passed with the variable being ignored and trust
// authentication doing the work.
func checkDSNCarriesNoPassword(dsn string) error {
	const guidance = "Pass it in PGPASSWORD instead: a password on the command line is readable " +
		"by\n    any local process through /proc, and survives in whatever log captured the command."

	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, err := url.Parse(dsn)
		if err != nil {
			return failWith(exitSetup, "--dsn is not a valid connection URL: %w", err)
		}
		if _, set := u.User.Password(); set {
			return failWith(exitSetup, "--dsn carries a password.\n    %s", guidance)
		}
		return nil
	}
	// The key=value form. `password=` is the only spelling libpq accepts for it.
	for _, field := range strings.Fields(dsn) {
		if strings.HasPrefix(field, "password=") {
			return failWith(exitSetup, "--dsn carries a password.\n    %s", guidance)
		}
	}
	return nil
}

// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

const (
	buildingsPreviewOff = "every building door answers FORBIDDEN until an operator sets DC_BUILDINGS_PREVIEW, and the probe's " +
		"instance does not. The GraphQL wire tests use them with the switch on."
	buildingStorageOnly = "written only while the buildings Preview is on, which it is not on the probe's instance. The buildings " +
		"tests write it with the switch on."
)
const packagesPreviewOff = "The probe leaves DC_AUTOMATION_PACKAGES_PREVIEW off, so export, plan and apply are forbidden and no package receipt is written."

const diagnosticsStorageOnly = "The probe leaves both diagnostics Previews off, so no consent, request or file is written. The purge drill seeds both tenants directly."

var tableSweepExemptionsDeviceManagement = tableSweepArea{
	exemptions: map[string]string{
		"device-management.diagnostic_requests":  diagnosticsStorageOnly,
		"device-management.diagnostic_attempts":  diagnosticsStorageOnly,
		"device-management.diagnostic_quotas":    diagnosticsStorageOnly,
		"device-management.diagnostic_deletions": diagnosticsStorageOnly,
		"device-management.diagnostic_consents":  diagnosticsStorageOnly,

		"device-management.buildings":         buildingStorageOnly,
		"device-management.building_versions": buildingStorageOnly,
		"device-management.building_spaces":   buildingStorageOnly,
		"device-management.room_fences":       buildingStorageOnly,
		"device-management.placements":        buildingStorageOnly,
		"device-management.building_pictures": buildingStorageOnly,

		"device-management.building_picture_deletions": "The probe leaves Buildings Preview off, so it has no floor pictures " +
			"to release and no pending object deletions.",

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
		"device-management.agent_proposals": "the agent-proposal ledger, written only by proposeAlarmAction and proposeBulkChange, " +
			"which accept nothing but an AI agent's access token carrying the matching proposal authority; a person's console " +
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

		"device-management.desired_publish_obligations": "a pending record of one desired-configuration publish, which " +
			"exists only between the commit that stores it and the moment the attempt's outcome is known, and is " +
			"deleted then, so a sweep after the probe's configuration sets finds the table empty, correctly. TestDesiredPublishObligationStorage " +
			"writes, lists and clears a row, and TestDesiredPublishObligationPurge proves that a pending row " +
			"blocks the tenant purge until it is cleared; the purge coverage gate proves the tenant column.",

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
		"device-management.device_revocation_list_sources": "the addresses revocation lists are fetched from, " +
			"written by setDeviceRevocationListSource only after a list fetched from the address was accepted. " +
			"Empty for the same reason as device_revocation_lists: no list can be signed for the drill's keyless anchor.",
		"device-management.device_revocation_issuers": "one row per issuer a list was ever stored for, carrying " +
			"its CRL-number high-water mark. Written with the first list upload, so it is empty for the same " +
			"reason as device_revocation_lists: the drill cannot sign a list for its keyless anchor.",
		"device-management.device_credential_chain_links": "the path a certificate credential was created " +
			"through, written alongside the credential. The drill's seed pins no X.509 credential (it registers " +
			"no CA), so there is no credential to hang a link off.",
		"device-management.gateway_bindings": "the probe never changes a child's gateway or sends a gateway sync. " +
			"TestGatewayBindingGeneration exercises both writers and the purge drill seeds the tenant key.",
		"device-management.edge_agents": "what an edge agent last reported about itself. The only writer is the consumer of the " +
			"device-reports channel, which needs a device session this drill does not open; no GraphQL mutation reaches " +
			"the table. Its tenant column is proved by the purge coverage gate and its reads by the edgeAgents query.",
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
		"device-management.alarm_assignment_changes": "assignment history has no writer while the Preview is dormant. " +
			"Cycle expiry cascades to the history and tenant purge sweeps it directly. " +
			"TestAlarmAssignmentOldWriterAndExpiry and migrationdiff's purge drill exercise both paths.",
		"device-management.alarm_cycle_milestones": "the acknowledge and clear of one alarm cycle, written by " +
			"the same triggers. The reading raises no alarm to acknowledge or clear (see " +
			"device-management.alarms). TestAlarmCyclesPreserveSameTimestampReraises and " +
			"TestAlarmCyclesACKDuringExpiry cover it on Postgres, and migrationdiff's purge drill seeds it.",
		"device-management.alarm_dispositions": "an operator's label on one alarm cycle, written by " +
			"setAlarmDisposition on an alarm that exists. The reading raises no alarm " +
			"(see device-management.alarms), so there is nothing to label, and labelling a hand-made " +
			"alarm would assert the row rather than the path that produces it. The label's write, reads, " +
			"scope and alarm cascade are proved by device-management's own model, wire and Postgres tests.",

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
		"device-management.agent_actuation_fences": "the per-tenant local kill fence: a row appears when the " +
			"first agent execution of a tenant seeds it or when a kill event for the tenant is applied. Agent " +
			"actuation is off by default and the seed neither executes an agent proposal nor kills one, so no " +
			"row is expected; an absent row means \"never killed\".",
		"device-management.device_replacements": "The sweep tenant seeds against the build under test, which refuses replaceDevice without " +
			"a confirmation, and the probe sends none (the device-replacement row is Withheld). The upgrade drill " +
			"writes one only against a baseline older than v2.0, which does not refuse it. Remove this entry with the Withheld.",
		"device-management.unit_replacements":             "Only a qualified replacement can prepare a unit transition. The baseline journal is historical and cannot establish owner acknowledgements. The purge drill covers the outbox.",
		"device-management.control_budget_scopes":         "Bulk line reservations are dormant. Only isolated fixtures supply an interlock policy.",
		"device-management.control_writer_admission":      "the instance-wide writer floor singleton, with an enforced NULL tenant marker. The purge drill checks that it survives.",
		"device-management.control_writer_generations":    "instance-wide writer login registrations with an enforced NULL tenant marker. Nothing registers one yet; the purge drill seeds one and checks that it survives.",
		"device-management.control_activation_identities": "DM activation identity is written only by the unserved signed coordinator. Ordinary configuration writes cannot stage a tenant.",
		"device-management.control_activation_rounds":     "STAGED records the manifest an activation was opened with. Activation is dormant and the purge drill seeds this table.",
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
		"device-management.secrets": "on the probe's instance device-management's secret store holds only INSTANCE-scoped rows — " +
			"the sealed bulk-change evidence registry and signing-key seeds, whose tenant_id is the empty " +
			"instance sentinel. The one tenant-scoped secret is the key of a device log or crash file, " +
			"written only while a diagnostics Preview is on, which it is not here. " +
			"The table carries tenant_id only because it is core's shared " +
			"secret-store table.",
		"device-management.intent_execution_policies": "the tenant's switch for acting intents, written only by " +
			"setIntentExecutionPolicy, which refuses to turn it on while the operator has not enabled acting intents on the " +
			"instance. That is off by default and off on the drill, so there is no row and no row reads as off.",
		"device-management.outcome_posts":  "Only the outcome driver records a step. The purge drill seeds both tenants.",
		"device-management.outcome_offers": "Only automation can offer a reviewed outcome in Preview. The purge drill seeds both tenants.",
		"device-management.intent_offers": "terms that wait for a person, written only when the automation service hands " +
			"over an approved review while acting intents are on. They are off on the drill, and the probe's intent is a " +
			"draft that nobody reviewed.",
		"device-management.intent_permits": "written only when a person with a recent second factor starts offered terms. " +
			"The probe signs in with a password only and nothing is offered. The Postgres permit tests write and close them.",
		"device-management.intent_permit_devices": "the reviewed devices of an open permit, written with intent_permits and " +
			"deleted when it closes. The drill opens no permit.",
		"device-management.package_receipts": packagesPreviewOff,
		"device-management.solution_receipts": "one row per solution setup, written only by stageSolutionDevices " +
			"with the profile and device type it creates. The seed creates its profiles and types through their own " +
			"mutations and sets up no solution. The model tests prove the write, the replay and the rollback, and " +
			"the purge coverage gate proves the table's tenant column.",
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
	},
	conditions: map[string]tableSweepCondition{
		"device-management.tenant_usage_inventory": usageInventoryRowsExpected,
	},
}

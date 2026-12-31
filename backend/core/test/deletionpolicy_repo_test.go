// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import "testing"

// A decision is mandatory even when deletion handling has not landed: bounded
// records that gap honestly. Run with -count=1: Go's cache cannot track models
// read from other service modules. These decisions must describe THIS branch.
var repositoryDeletionPolicies = map[string]deletionPolicy{
	"backend/services/user-management/iam/favourites.go:Favourite": {
		deletionBounded, "At most ten pins per membership. A deleted device or dashboard leaves an opaque record ID until unpinned, membership cascade or tenant purge."},
	"backend/services/command-delivery/model/model.go:Command": {
		deletionTerminate, "DeletionConsumer calls CancelDeletedDeviceCommands: unsent commands created through DeletedTime become CANCELLED/NOT_DELIVERED. Late inserts remain an incarnation gap; sent/terminal rows retain their recorded outcome."},
	"backend/services/command-delivery/model/bulk_command_receipts.go:bulkCommandReceipt": {
		deletionHistory, "The receipt keeps the original decision so a late retry after device deletion cannot send a second command. The command itself is cancelled by CancelDeletedDeviceCommands. The tenant purge erases receipts by tenant_id."},
	"backend/services/command-delivery/model/model_campaign.go:CampaignElement": {
		deletionBounded, "No device-deletion hook for planned elements. PruneCampaignHistory removes finished elements of cycles older than 30 days; pending/claimed work is excluded, so that retention is not a bound on live work."},
	"backend/services/command-delivery/model/model_device_gate.go:DeviceGate": {
		deletionHistory, "CancelDeletedDeviceCommands retains a monotone DeletedThrough timestamp. Claims compare command creation against that floor; later device facts can update Disabled without erasing the floor."},
	"backend/services/dashboard-management/model/model_notes.go:DashboardNote": {
		deletionHistory, "A person's text about a time on a dashboard's charts; it records what happened and stays with the dashboard, which deletes it. DeviceID pins the device incarnation it is about, so a device created later under the token does not show it."},
	"backend/services/dashboard-management/model/model_shares.go:DashboardShare": {
		deletionPurge, "share_reconciler calls DeleteSharesOfEntity on entity-deleted. This branch has no share-incarnation fence for a share created concurrently with deletion."},
	"backend/services/device-management/model/api_package_apply.go:PackageReceipt": {
		deletionHistory, "A receipt pins the staged rule and profile by ID until tenant purge so a retry cannot recreate deleted work."},
	"backend/services/device-management/model/gateway_reports.go:gatewayBinding": {
		deletionPurge, "The devices delete trigger removes the child's binding, including on old writers. A gateway with children cannot be deleted until each move or clear has invalidated its generation."},
	"backend/services/device-management/model/desired_publish_obligations.go:desiredPublishObligation": {
		deletionHistory, "A pending row pins the device token, revision and binding of one desired publish and has no foreign key to devices, on purpose: deleting a device must not erase evidence of a publish that may still arrive. It is removed only by the attempt's own proof (PubAck or a proven refusal); until then it vetoes the tenant's relational purge sweep, so the purge can remove a row only after that proof has cleared it."},
	"backend/services/device-management/model/effect_permit.go:effectPermit": {
		deletionHistory, "A permit receipt records the device id, token and token generation it was decided for, and has no foreign key to devices, on purpose: withdrawing a device must not erase a possible exposure. Acquire, consume and recover lock the live device and refuse a changed token or generation, so a receipt never applies to replacement hardware. Release still resolves a withdrawn device's receipt. The tenant purge erases the rows."},
	"backend/services/device-management/model/model_buildings.go:Placement": {
		deletionPurge, "DeleteDevice removes the placement by tenant and device ID in the deletion transaction. Published reads require the live device ID and token. Tenant purge erases leftovers."},
	"backend/services/device-management/model/model_detection_rule_scope_ref.go:DetectionRuleScopeRef": {
		deletionPurge, "DeleteEntityGroup refuses a group pinned by live rules; syncProfileScopeRefsAndEnroll hard-deletes refs on profile publish/rollback/delete before group deletion can proceed."},
	"backend/services/device-management/model/model_fleet_target_snapshots.go:FleetTargetSnapshot": {
		deletionBounded, "No group-deletion hook: a snapshot is a group's membership as walked and keeps the token of the group it was walked from. It expires 24 hours after creation (FleetTargetSnapshotTTL), reads as absent from then, and SweepExpiredFleetTargetSnapshots deletes it. A group deleted mid-walk stops the walk (SNAPSHOT_SOURCE_GONE), so that snapshot never completes. A deleted group's token is retired, so the retained token names no other group."},
	"backend/services/device-management/model/model_fleet_target_snapshots.go:FleetTargetSnapshotMember": {
		deletionBounded, "No device-deletion hook, on purpose: a member keeps the id, incarnation and token its device had when walked, which is what lets a reader joining on id and incarnation tell that device from replacement hardware registered under its token. Members are deleted with their header by SweepExpiredFleetTargetSnapshots once the snapshot expires, 24 hours after creation. A scoped caller's member read joins the live device rows, so a deleted device's member is never returned to it."},
	"backend/services/device-management/model/model_group_scoping.go:EntityGroupFacetRef": {
		deletionPurge, "DeleteEntityGroup calls purgeGroupScopingRows in its transaction, removing facet references with the deleted group's ID."},
	"backend/services/device-management/model/model_group_scoping.go:EntityGroupMembership": {
		deletionPurge, "DeleteEntityGroup calls purgeGroupScopingRows in its transaction, removing membership rows with the deleted group's ID."},
	"backend/services/device-management/model/outcome.go:OutcomePost": {
		deletionHistory, "Movement charges survive device deletion by incarnation and setting. Tenant purge erases the history."},
	"backend/services/device-management/model/outcome.go:OutcomeOffer": {
		deletionHistory, "Inert evidence pins device identity and physical generation. A replacement cannot reuse it. Tenant purge erases the review and reviewer bindings."},
	"backend/services/device-management/model/model_profile_decoder.go:ProfileDecoderSample": {
		deletionHistory, "Failing uplink input is frozen with CreatedAt and profile/version for decoder replay, not used as current device state. StoreDecoderSample keeps only 20 samples per profile; profile deletion cascades them."},
	"backend/services/device-state/model/dropped_measurements.go:DroppedMeasurement": {
		deletionPurge, "processor/deletion_processor.go -> ApplyDeviceDeleted deletes the device's drop rows with its live view; a higher-incarnation update resets them (projection_merge foldIncarnations); the orphan sweep removes rows of devices that no longer exist."},
	"backend/services/device-state/model/latest_text_storage.go:LatestMeasurementText": {
		deletionPurge, "The long-text sibling of LatestMeasurement is deleted with it: ApplyDeviceDeleted, a higher-incarnation reset in the merge and the orphan sweep all delete the device's sibling rows beside its readings. A parentless deletion keeps a sibling a retained reading still names by digest; the tenant purge erases the rest."},
	"backend/services/device-state/model/pending_ownership.go:PendingOwnership": {
		deletionPurge, "ApplyDeviceDeleted deletes the device's pending fact of the deleted incarnation; the first report takes the fact over and deletes it; the orphan sweep deletes a fact whose device no longer exists or is another incarnation, and settles one a previous-release writer left beside a row. The tenant purge erases the rest."},
	"backend/services/device-state/model/model.go:DeviceState": {
		deletionPurge, "ApplyDeviceDeleted (entity-deleted consumer) hard-deletes the row when its incarnation or creation time belongs to the deleted device; the merge drops lower-incarnation updates and resets on a higher one; the orphan sweep deletes rows of missing or different devices."},
	"backend/services/device-state/model/model.go:LatestLocation": {
		deletionPurge, "Deleted with the device's live view by ApplyDeviceDeleted, on a higher-incarnation reset in the merge, and by the orphan sweep; a lower-incarnation update writes no position."},
	"backend/services/device-state/model/model.go:LatestMeasurement": {
		deletionPurge, "Deleted with the device's live view by ApplyDeviceDeleted, on a higher-incarnation reset in the merge, and by the orphan sweep; a lower-incarnation update writes no reading."},
	"backend/services/event-management/model/device_incarnation.go:deletedDeviceBound": {
		deletionHistory, "Read shape of entity_deletion_watermarks: the token's deletion time that bounds a read by device token to its current incarnation. Never written through; the tenant purge erases the rows."},
	"backend/services/event-management/model/device_incarnation.go:heldDeviceToken": {
		deletionHistory, "Read shape of device_token_holders: when a live device last held a token, read only to decide whether a deleted token was created again. Never written through; the tenant purge erases the rows."},
	"backend/services/event-management/model/device_token_holders.go:DeviceTokenHolder": {
		deletionHistory, "A monotone HeldSince per (tenant, device token), recorded from device-roster facts and the anchor sweep. Deleting the holder moves the token's deletion watermark past it, which is what turns the read bound off; the row itself stays so a late or replayed fact cannot move it back. The tenant purge erases the rows."},
	"backend/services/event-management/model/device_incarnation.go:eventReceiptKey": {
		deletionHistory, "Read shape of the events table, the inside of the incarnation bound's key subquery; the rows are Event's and follow its retention."},
	"backend/services/event-management/model/entity_deletion_watermarks.go:EntityDeletionWatermark": {
		deletionHistory, "The deletion fact itself: a monotone DeletedTime per (tenant, entity type, token), retained so an anchor of an event received before it and stored late is dropped on insert and swept by the resweep. A re-created same-token entity's anchors (received after DeletedTime) pass; the tenant purge erases the rows."},
	"backend/services/event-management/model/events.go:AlertEvent": {
		deletionHistory, "Write-time alert payload records OccurredTime and event/payload identity; retained as historical telemetry under DataLifecyclePolicy retention, not a live device projection. Token queries can include old history."},
	"backend/services/event-management/model/events.go:Event": {
		deletionHistory, "Immutable event identity and OccurredTime record what happened; DataLifecyclePolicy retention bounds history when enabled. A read by a reused token returns only events received at or after its latest recorded deletion (deviceIncarnationBound)."},
	"backend/services/event-management/model/events.go:EventAnchor": {
		deletionPurge, "EntityAnchorReconciler calls DeleteAnchorsForEntity with DeletedTime, removing source-device or target-entity anchors strictly before that occurrence-time bound; the orphan sweep also reconciles missing entities."},
	"backend/services/event-management/model/events.go:LocationEvent": {
		deletionHistory, "Write-time location payload records OccurredTime and event/payload identity; DataLifecyclePolicy location retention bounds historical queries when enabled. A read by a reused token returns only rows whose stored parent was received at or after its latest recorded deletion."},
	"backend/services/event-management/model/events.go:MeasurementEvent": {
		deletionHistory, "Write-time measurement payload records OccurredTime and event/payload identity; DataLifecyclePolicy retention bounds historical queries when enabled. A read by a reused token returns only rows whose stored parent was received at or after its latest recorded deletion."},
	"backend/services/event-management/model/events.go:MeasurementRollup": {
		deletionHistory, "Continuous aggregate records measurement history in time buckets, read over historical ranges rather than as live device state. There is no entity-deletion hook and its buckets can span incarnations, so a read by a token with a recorded deletion is served from the raw rows instead."},
	"backend/services/event-management/model/events.go:StateChangeEvent": {
		deletionHistory, "Write-time state-change payload records OccurredTime and event/payload identity; DataLifecyclePolicy retention bounds history when enabled. A read by a reused token returns only rows whose stored parent was received at or after its latest recorded deletion."},
	"backend/services/event-management/model/failed_events.go:FailedEventRecord": {
		deletionHistory, "Failure index records occurrence-time diagnostics rather than current device state; DataLifecyclePolicy.FailedEventRetentionDays always ages these out, including history for a reused token."},
	"backend/services/event-management/model/parquet_read.go:ParquetMeasurement": {
		deletionHistory, "Parquet reads historical MeasurementEvent rows under their retention policy even after device deletion. Balance stores only marker counts and time bounds in parquet_gaps. Tenant purge erases those rows directly by tenant_id."},
	"backend/services/event-management/model/scope_rules.go:eventAnchorKey": {
		deletionPurge, "Read shape of the event_anchors table; EntityAnchorReconciler and DeleteAnchorsForEntity remove the underlying EventAnchor rows strictly before DeletedTime, with an orphan sweep for missing entities."},
	"backend/services/event-management/model/usage.go:tenantUsageDeviceRow": {
		deletionHistory, "Day-stamped tenant_usage_devices entries deduplicate active-device billing counts within a UTC day. Keeping a deleted device's usage is intentional; this is tenant accounting, not device state."},
	"backend/services/event-management/model/usage_coverage.go:tenantUsageCoverageReceipt": {
		deletionHistory, "The receipt keeps a stored event's device token to deduplicate historical device counts within its UTC day. Device deletion and raw-event expiry leave the evidence readable. The tenant purge erases the receipts."},
	"backend/services/event-processing/model/gate_crossing_store.go:GateCrossing": {
		deletionHistory, "A passage records CrossedAt and what happened there, not live device state, so deleting the device or the gate must not erase it. The hourly sweep deletes rows older than 90 days (GateCrossingRetention). A query by a reused device or gate token can include the earlier holder's passages until then; the tenant purge erases the rows."},
	"backend/services/event-processing/model/model.go:DeviceAttribute": {
		deletionPurge, "handleEntityDeletedFact calls DeviceAttributeStore.PurgeDevice, deleting attributes through DeletedTime and retaining a separate fence against stale facts."},
	"backend/services/event-processing/model/model.go:DeviceAttributeDeletion": {
		deletionHistory, "PurgeDevice retains the monotone DeletedAt fence; deletionFence rejects attributes stamped at or before it while genuinely newer incarnation facts may pass."},
	"backend/services/event-processing/model/model.go:DeviceRoster": {
		deletionTerminate, "handleEntityDeletedFact calls DeviceRosterStore.Delete: Deleted=true tombstone is excluded from LoadAll and disarmed. LastEventAt fences stale facts; newer lifecycle facts can replace it."},
	"backend/services/notification-management/model/model_state.go:NotificationState": {
		deletionTerminate, "The deletion outbox publishes a CLEARED alarm event (clear_reason ORIGINATOR_DELETED) for each active alarm, which ends the lifecycle; the escalation backstop and the orphan sweep end states whose alarm device-management no longer has. A failed lookup pages anyway (deliberate fail-open), so this row may page once more before it ends."},
	"backend/services/outbound-connectors/lpwan/pending.go:LpwanPendingAck": {
		deletionBounded, "No entity-deletion consumer; LPWAN report settlement or the deadline sweep claims and deletes pending acknowledgements at DeadlineAt. Responses carry command token and dispatch nonce."},
	"backend/services/update-management/model/deletion_work.go:deviceDeletionWork": {
		deletionPurge, "The receipt keeps the original deletion identity until cleanup completes, then the owned claim deletes it. Tenant purge erases outstanding receipts by tenant_id."},
	"backend/services/update-management/model/api_installed_components.go:DeviceInstalledComponent": {
		deletionPurge, "DeviceDeleted (entity-deleted consumer) calls forgetInstalled, hard-deleting the device's rows for every incarnation up to the deleted one; a row recorded late for a deleted incarnation is never read (queries use the current incarnation) and the tenant purge erases it."},
	"backend/services/update-management/model/api_ota_assignment_receipts.go:OTAAssignmentRequest": {
		deletionHistory, "The receipt keeps the frozen device incarnation and original decision so a late retry after device deletion cannot create another assignment. New decisions recheck the live incarnation. The tenant purge erases receipts by tenant_id."},
	"backend/services/update-management/model/model_rollouts.go:UpdateRolloutTarget": {
		deletionTerminate, "DeviceDeleted (entity-deleted consumer) marks the dispatched targets of the deleted device's ended assignments CANCELLED."},
	"backend/services/update-management/model/model_updates.go:UpdateAssignment": {
		deletionTerminate, "DeviceDeleted ends the deleted incarnation's non-terminal assignments through the cancel path or superseded_at; every device-facing path serves an assignment only to the device incarnation it was made for (assignmentIsForDevice)."},
	"backend/services/update-management/model/model_updates.go:UpdateAttempt": {
		deletionTerminate, "The deleted device's attempts are cancelled through the existing cancel reducer when it allows, otherwise their assignment is superseded; the device-facing gate refuses reports and downloads against them."},
}

func TestDeletionPolicyRepository(t *testing.T) {
	root := workspaceRoot(t)
	holders, err := deletionHoldersUnder(root)
	if err != nil {
		t.Fatalf("scanning deletion holders: %v", err)
	}
	if len(holders) == 0 {
		t.Fatal("no deletion holders recognized; the scanner asserts nothing")
	}
	t.Logf("scanned %d deletion holders", len(holders))
	for _, problem := range deletionPolicyProblems(holders, repositoryDeletionPolicies) {
		t.Error(problem)
	}
}

---
sidebar_position: 10
title: Metrics Reference
---

# Metrics Reference

Every service exports Prometheus metrics on its metrics port, and the monitoring stack scrapes them
without per-service setup (see [Observability & Metrics](./observability.md)). This page lists the
service-specific metrics that are not described with a feature elsewhere. The ones that belong to a
feature are on that feature's page: [ingest backpressure](./observability.md#ingest-backpressure),
[maintenance passes](./observability.md#maintenance-passes), [caches](./observability.md#kv-caches),
[the detection loop](./detection-engine.md#loop-phases) and the
[edge services](./edge-services.md#what-to-watch).

Names are `devicechain_`, then the service's name with its dashes removed, then the name in the first
column, so `batch_refusals_total` in command delivery is `devicechain_commanddelivery_batch_refusals_total`.
A name in braces after a metric lists its labels. No metric on this page is labelled by tenant or by
device, so none of them is a cardinality risk to scrape. Counters end in `_total` and only ever rise, so read them as a rate. Gauges are read as they
are.

Most of what follows is diagnostic: it lets you tell what a service did without reading its log.
Where a metric is one an operator should act on, its row says what to do, and the alert that watches
it, if there is one, is named.


## Command delivery {#command-delivery}

Prefix: `devicechain_commanddelivery_`.

The three [command delivery alerts](./observability.md#command-delivery-alerts) read
`command_delivery_claims_stranded_total`, `command_delivery_presence_read_errors_total` and
`batch_refusals_total{bound="reserve"}`. The Command Delivery dashboard charts the fleet-write counters and the main claim, hold and presence counters; the remaining series are there for ad-hoc queries and your own panels. Several of
these are expected to be busy and are not faults: a steady `not_sole` share of declined nudges, claims
lost to the sweep racing a nudge, and holds placed while devices are offline. `command_delivery_responses_refused_total` is expected to read zero. A rising
rate on `command_delivery_stranded_observed_total` or `command_response_lost_unsettled_total` means
commands are timing out against devices that did nothing wrong.
(The doubled `command_delivery_` in the older names is historical and stays, because renaming a series
breaks every dashboard that reads it.)

| Metric | Means |
| --- | --- |
| `batch_cancel_commands_total{disposition}` | Commands examined by a batch cancel, by what the cancel was able to do with each. A standing already_sent share is a brake that keeps arriving late. |
| `batch_devices_total{disposition}` | Devices a command batch resolved to, by whether the batch enqueued to them. |
| `batch_enqueues_total{target_kind, outcome}` | Command batches decided, by how the target was named and the outcome. |
| `batch_refusals_total{code, bound}` | Per-device batch refusals, by code and — for a ceiling refusal — which bound caused it. bound=reserve means the device would have fitted against the tenant's own ceiling and was refused only by the delivery reserve. |
| `command_dead_letters_not_ours_total` | Dead letters read from the shared stream that describe some other kind of work. Acked and ignored — every producer writes to one stream. |
| `command_dead_letters_unreadable_total` | Dead letters this consumer could not act on — no parseable tenant, a body that is not an envelope, or an envelope naming no command. Acked and counted rather than retried, because no redelivery makes a malformed message parse. |
| `command_delivery_claims_lost_total{path}` | Dispatches abandoned because another dispatcher claimed the command first, by the dispatch path that lost. "sweep" is the periodic pass, "nudge" is the dispatch issued when a command is enqueued; the two racing for one row is expected and safe (the claim is a compare-and-set), so read a rate on one path with none on the other rather than the total. |
| `command_delivery_claims_stranded_total` | Failed attempts to release or defer a dispatch claim. Commands can stay `SENT` even if publication failed. The stranded reconciler can recover eligible LwM2M commands. On MQTT, `TIMEOUT` can wrongly blame the device. |
| `command_delivery_dispatches_exhausted_total` | Commands failed because the platform could not publish them to their device as many times as the configured bound allows, so it stopped retrying. Each row records FAILED with the platform named as the cause, rather than retrying until its TTL and then recording TIMEOUT against a device it never reached. |
| `command_delivery_dispatch_deferred_total` | Commands left queued because their command channel could not be resolved; counts each deferred dispatch attempt. |
| `command_delivery_holds_placed_total` | Commands withheld from dispatch because the device is authoritatively absent. |
| `command_delivery_holds_released_total` | Withheld commands returned to the dispatch queue because their device came back. |
| `command_delivery_nudges_applied_total` | Dispatch nudges that found exactly one queued command and put it through the delivery gates. NOT a count of publishes: the presence gate may still hold or fail the command, exactly as it would on a sweep tick. |
| `command_delivery_nudges_declined_total{reason}` | Dispatch nudges the drain refused to act on, by reason. A high and steady reason="not_sole" rate is expected — the nudge stands down whenever a device has more than one queued command — and is not a fault. |
| `command_delivery_nudges_dropped_total` | Dispatch nudges discarded because the queue was full. A LATENCY signal, not an error rate: the command still goes out on the delivery sweep, which is the net under every nudge. |
| `command_delivery_nudges_requested_total` | Dispatch nudges accepted onto the enqueue-time dispatch queue, one per command created through createCommand (a fleet batch issues none). |
| `command_delivery_presence_read_errors_total` | Presence read errors during dispatch, hold reconciliation and stranded recovery. Sustained errors risk unchecked dispatch. Both reconcilers skip unresolved devices. |
| `command_delivery_presence_gate_off_dispatches_total` | Dispatch attempts before the claim, with no presence check because the service secret or device-state endpoint is missing. Zero with the presence gate wired. Without it, the broker can drop published commands to offline devices. The [`SafetyGateDisabled`](./observability.md#safety-gates) alert is firing for the same cause, and command-delivery repeats a WARN naming the missing keys at most once an hour. |
| `command_delivery_disabled_gate_errors_total` | Times the record of disabled devices could not be read for a dispatch batch (that batch is not dispatched) or could not be synced from device-management. A standing rate means commands are delayed, not lost. |
| `command_delivery_disabled_gate_ready` | Gauge. `1` once this process has listed the tenants and read the disabled devices of every one, `0` until then. A tenant whose record was never filled anywhere is not dispatched to while it is `0`, so a value stuck at `0` with a rising `command_delivery_disabled_gate_errors_total` is a restart during an outage of user-management or device-management. |
| `command_delivery_disabled_gate_pending_tenants` | Gauge. Tenants whose disabled-device record this process has not yet read; their commands wait. A tenant that is deleted, or no longer listed, stops counting. |
| `command_delivery_window_commands_undefined_total` | Commands that were waiting for a maintenance window and were failed, never sent, because the profile version their device type is on now no longer defines them. Each ends `FAILED` with outcome `NOT_DELIVERED`. |
| `command_delivery_claims_refused_disabled_total` | Dispatches the claim refused because the command's device was disabled after the dispatch read the disabled-device record. Nothing is sent, the next sweep holds the command, and these are not counted in `command_delivery_claims_lost_total`. |
| `command_delivery_responses_dead_lettered_total` | Device command responses written to the dead-letter stream after every attempt to record them failed, so an answer the device did give can be seen rather than leaving its command looking unanswered. |
| `command_delivery_gateway_commands_total` | Commands for devices behind an edge agent, by `result`: `sent` to the agent, `repeated` because no answer had come, `not_listening` (the agent is offline or its command downlink is off; the command waits), `unconfirmed` (the broker did not confirm the publish; it is sent again and the agent never delivers it twice). |
| `command_delivery_gateway_responses_total` | Answers that agents sent for the devices behind them, by `result`: `recorded`, `refused` (the command had already ended, or this agent did not carry it) and `failed` (not stored; the agent is asked again). |
| `command_delivery_responses_refused_total` | Device responses rejected because the publishing device does not own the command they name. Expected to be zero: either a device is answering for another device, or dispatch addressed a command to the wrong one. |
| `command_delivery_stranded_observed_total` | Commands found sitting in SENT with no outcome for longer than the platform could still have been retrying them. |
| `command_delivery_stranded_recovered_total{disposition}` | Stranded commands spared a possible `TIMEOUT`, by status after recovery. `PARKED` allows a retry on wake. `CANCELLED` ends retries for a cancelled batch. The device may already have acted. |
| `command_response_lost_not_actionable_total` | Dead-lettered command responses this consumer left alone because their reason says the platform declined to write the answer rather than tried and failed. Nothing is settled: there is no lost outcome to record, and the command named may still be live. A rising rate on a reason nobody expected is worth looking at, because this gate is deliberately closed by default. |
| `command_response_lost_not_answerable_total` | Command delivery left the command unchanged. It was outside SENT or PARKED, the device or dispatch did not match, or an older dead letter lacked a dispatch nonce. The response remains in dead letters. |
| `command_response_lost_settled_total` | Commands driven to a terminal state because the device's answer to them was dead-lettered, so a command whose response the platform lost stops reading as though it were still in flight. |
| `command_response_lost_unsettled_total` | Command delivery exhausted its write attempts or could not verify the dispatch because an older dead letter had a truncated response. Check the dead letter before treating a timeout as device silence. |
| `control_evidence_devices_total{path, outcome}` | Devices a command enqueue sought control-admission evidence for, by the enqueue path (`single`, `batch`, `retry`, `campaign`, `proposal`) and what came back: `recorded` (the answer is kept with the command), `unavailable` (no answer could be read, so the command was enqueued without one), `not_found`, or `shortcircuit` (not asked: an answer in the last two seconds showed the tenant holds no claim, so the command keeps `ADMITTED` at generation `0`). For a tenant in `SHADOW` this is evidence only: no answer refuses or delays a command. `unavailable` is expected while device management is still on the earlier release during a rolling upgrade; a standing share after that means command delivery cannot read its answers. See [control holds](../guides/control-holds.md#command-evidence). |

## Device management {#device-management}

Prefix: `devicechain_devicemanagement_`.

`geofence_set_publish_failures_total` feeds the [`GeoFenceSetPublishFailing`](./detection-engine.md#what-to-watch)
alert. A rise in `credential_misconfigured_total` means a database was restored next to a root key
other than the one that sealed it, or a device credential was never stored; wrong passwords are not
counted here. The three dead-letter counters mean a state change reached the database but not the
bus: read them with `dcctl dead-letters`.

| Metric | Means |
| --- | --- |
| `suppression_invalid_windows_total` | Counter. Invalid stored alarm suppression windows skipped during evaluation; alarms continue to page. |
| `suppression_evaluation_failures_total{phase}` | Counter. Alarm suppression evaluations that failed, by `phase`: `cycle_start` (cycle-start stamp evaluation) or `live` (current suppression evaluation). A failed live evaluation allows paging. `status` (per-alarm status evaluation) also fails toward paging for that alarm while preserving the rest of the batch. |
| `suppression_refresh_total{outcome}` | Counter. Refreshes of an alarm suppression window's visibility after a target device's ownership changed: `refreshed` (the stored scope was rewritten), `unchanged` (it was already current) or `failed`. A failure never delays the ownership change itself; the window may stay hidden from the new owner's scoped members until the device's ownership changes again or the window's targets are edited. All three outcomes are seeded at zero. |
| `device_configuration_reports_pruned_total{reason}` | Counter. Device configuration verdict history rows removed by the maintenance pass that runs on every replica every ten minutes, by `reason`: `orphan` (the report's device no longer exists, left behind by a pod that deleted the device without its history) or `retention` (older than 200 days; the row matching the device's current revision and status is kept however old). Both are seeded at zero. This is the full metric name, not prefixed with `devicechain_devicemanagement_`. A steady `retention` rate is normal in a fleet older than 200 days. An `orphan` rate that persists after every pod runs the same release means something is still deleting devices without their history. A pass that fails is not counted here: it shows in the `configuration_report_maintenance` series described under [maintenance passes](./observability.md#maintenance-passes). |
| `device_control_claims_swept_total{result}` | Counter. Preview (control holds). Work committed by the control-claims pass that runs on every replica every minute, by `result`: `expired` (holds whose expiry had passed, marked `EXPIRED`) or `membership_restored` (a held group version whose resolved membership a pod of the earlier release had removed during a rolling upgrade, put back). Both are seeded at zero. This is the full metric name, not prefixed with `devicechain_devicemanagement_`. A `membership_restored` rate that persists after every pod runs the same release means something is still removing the membership of held group versions. The pass itself is counted by the `control_claim_sweep` series described under [maintenance passes](./observability.md#maintenance-passes). |
| `agent_proposals_total{kind, outcome}` | Preview (agent actions). Non-dry-run proposal calls by kind (`ALARM_ACK`, `ALARM_CLEAR`, `unknown`) and outcome (`created`, `existing`, `refused`); errors count as `refused`. |
| `agent_approvals_total{outcome}` | Preview (agent actions). Approval calls by final outcome (`recorded`, `executed`, `refused`, `concurrent`, `step_up_required`, `forbidden`, `fence_closed`), counted once across internal retries. Errors without a more specific outcome count as `refused`. |
| `agent_executions_total{kind, result}` | Preview (agent actions). Final-approval executions by kind (`ALARM_ACK`, `ALARM_CLEAR`, `unknown`) and result (`executed`, `dependency_changed`, `policy_refused`, `fence_closed`, `refused`, `failed`), counted once per execution including a fence re-enable retry. `failed` means the transaction could not complete (database or statement timeout, policy service or kill feed unavailable); a lock conflict is `refused` as a concurrent approval. |
| `agent_execution_seconds` | Histogram. Preview (agent actions). Time spent executing final approvals, including refusals, failures and a fence re-enable retry. |
| `agent_proposals_expired_total` | Preview (agent actions). Proposals moved to `EXPIRED` by the reaper. |
| `agent_effects_exhausted_total` | Preview (agent actions). Agent effect outbox rows that used up all 100 publication attempts. An approved agent action has already changed the alarm; the outbox row is the notification that tells the rest of the platform. A row that fails 100 times is kept, with the error that stopped it, and is not retried, so that alarm change is never announced. Each row is counted once, and the service logs `Agent effect exhausted its attempts` with the tenant and the effect id. No shipped alert watches it: any increase means the broker refused these publishes for a long time, so check it, then look at the pending rows. |
| `alarm_event_dead_lettered_total` | Retained, but no longer incremented since alarm events are relayed from an outbox. See `alarm_events_quarantined`. |
| `alarm_events_pending` | Gauge. Committed alarm transitions awaiting broker acknowledgement; excludes quarantined rows. |
| `alarm_event_oldest_age_seconds` | Gauge. Age in seconds of the oldest ready transition by id. Zero for an empty queue; shows how late its notification is. |
| `alarm_events_quarantined` | Gauge. Stored events that cannot be decoded or encoded. Retained with their error and not retried until an operator repairs them. |
| `callout_in_flight` | Device auth-callout requests being authorized right now. |
| `callout_refused_busy_total` | Device auth-callout requests refused with the generic denial because the in-flight bound was reached. |
| `config_reports_rejected_total{reason}` | Messages on the [device-reports topic](../guides/connecting-a-device.md#reserved-device-topics) that device-management refused: `malformed` (did not decode), `throttled` (a sync inside the per-device cooldown), `unattributable` (no tenant or device in the topic), `unknown_device`, `unknown_revision`, `digest_mismatch`, `stale` (older than what is recorded) `device_disabled` (the device is [disabled](../guides/device-credentials.md#disabling-a-device)) and `replaced_unit` (an [eSIM report](../reference/device-protocol.md#esim-inventory) after a hardware replacement that does not show it came from the unit now in the field; each is also dead-lettered under the device). A steady rate from one fleet is a device-side bug. |
| `credential_misconfigured_total{path}` | Device credential checks refused because the stored secret can never match: none is stored, or its digest was made under a different key than this instance's root key derives (most likely a database restored next to the wrong root key). path="connect" is the MQTT auth callout, path="event" the per-event check. Wrong passwords are not counted here. |
| `device_reports_dead_lettered_total` | Device messages written to the dead-letter stream because they could not be understood or named a configuration revision the device does not have. Read them with `dcctl dead-letters`. |
| `live_subscription_dropped_total{suffix}` | Counter. Live values dropped because a subscriber could not keep up, by the stream the subscription follows. Here `suffix` is `alarm-events`, for the `alarmStream` subscription. A slow viewer loses the live values it was too slow to take; nothing stored is affected, and an ordinary query still returns the same history. A steady rate from one viewer usually means a console tab or client that is stuck or on a poor link. A rate across many viewers means the pod is overloaded. `event-management` exports the same metric for its measurement subscription (`suffix` is `resolved-events`) and `event-processing` for detections (`derived-events`), each under its own prefix. |
| `geofence_set_publish_failures_total` | Geofence-set manifests that could not be published — a marshal error, a broker refusal, or a transport fault. Each one means event-processing was not told about a fence edit, so containment for that tenant holds its previous fence set until a reconcile sweep repairs it. A sustained non-zero rate means fence edits are not reaching the detection engine. |
| `fact_publish_failures_total{fact}` | Counter. A committed change whose notification could not be published, by `fact`: `detection_rules`, `device_roster`, `device_attribute`, `device_desired` and `device_ownership`. All five are seeded at zero. The change itself is saved; what is late is the news of it. A detection rule, roster or attribute miss is repaired when event-processing next compares itself with device-management, within a few minutes. A `device_desired` miss is repaired by the device's next sync, and a `device_ownership` miss stays queued and is published again by the next pass, about a second later. A sustained rate means changes are taking minutes to take effect, so look at the broker. The [`DeviceFactPublishFailing`](./alert-runbook.md#devicefactpublishfailing) alert fires on any rate held for ten minutes. |
| `provisioning_in_flight` | Gauge. Device self-registrations this replica is working on right now, after the request body was read and before the answer. A request still sending its body is not counted. A value pinned at `provisioning.maxInFlight` means new requests are being answered `503`. |
| `provisioning_request_duration_seconds{result}` | Histogram. Time to answer a self-registration request, by result, from the moment the handler starts (a slow body is included). |
| `provisioning_requests_total{result}` | Device self-registration requests by result: `created`, `adopted`, `replayed`, `auth_failed` (every way the provision key or secret can be refused, counted together on purpose), `invalid`, `read_timeout`, `rate_limited_source`, `rate_limited_tenant`, `busy`, `not_registered`, `not_earmarked`, `disabled`, `type_mismatch`, `token_collision`, `already_provisioned`, `limit_exceeded`, `unavailable`, `misconfigured`, `unsupported_type` and `error`. Every result exists from startup. There is no tenant label, because a request has no trustworthy tenant before it is authenticated. |
| `raise_alarm_dead_lettered_total` | Raise-alarm edges written to the dead-letter stream after every attempt to apply them failed, so an alarm that should have been raised or cleared is visible rather than only logged. |
| `resolve_device_disabled_total` | Events refused because their device is [disabled](../guides/device-credentials.md#disabling-a-device). They are discarded, not dead-lettered. |
| `resolve_relationship_refused_total` | Device-authored tracked or containment relationships refused on their first delivery. Each is recorded on `failed-events` with its payload and reason `Invalid`, without retries. No tenant or device labels; the Warn log names the tenant and correlation. |
| `resolve_event_time_bounded_total` | Reported event times refused for leading the server clock by more than the configured tolerance, and replaced with the latest time the tolerance allows. |
| `resolve_measurement_dropped_total{reason}` | Measurement entries dropped at resolution while the rest of the event was stored: `undeclared_non_numeric` (a text value, or a boolean literal, for a key the profile does not declare), `undeclared_unstorable` (`NaN`, infinite or out-of-range number for an undeclared key) and `declared_not_storable` (a declared key whose data type cannot be stored, or a `STRING` value over 4,096 bytes, not valid UTF-8 or holding a NUL byte). The device is acknowledged normally and nothing is dead-lettered, so this is the signal that a device's payload is losing data. Not labelled by tenant, device or metric; the log line, once per device and metric, names them, and so does the device's page in the console. Declare the metric on the profile to store it. |
| `resolve_not_gateway_child_total` | Events refused because a [gateway](./edge-services.md#gateway-identity) published for a device that is not assigned to it, that does not exist, or because the gateway is disabled. Each is recorded on the `failed-events` stream with its payload (reason `NotGatewayChild`), is not retried, and is reported to the gateway on its notices topic. It is not labelled by tenant or gateway; the log line, at most one a minute per gateway and device, names them. A rise usually means a device was never assigned to its gateway, or was assigned to another. |

### Bulk changes {#bulk-changes}

These series belong to [bulk changes](../guides/bulk-changes.md) and are registered only by a build
that serves them. Every one exists from start-up at zero, except `bulk_change_reconciler_lag_seconds`,
which starts as NaN (not measured) because zero is its healthy reading, and
`bulk_change_reconciler_lag_measurable`, which starts at 1. The gauges are instance-wide
and read the same on every replica, so the alerts read them with `max()`. The alerts are described in
the [alert runbook](./alert-runbook.md#bulkchangesnotadvancing).

| Metric | Means |
| --- | --- |
| `bulk_change_post_attempts_total{kind, result}` | Counter. Attempts to apply one bulk change line, by kind and result: `posted`, `refused`, `skipped`, `busy` (another writer held the device), `lost_race`, `fence_refused`, `fence_busy`, `lease_expired`, `not_activated` or `retryable` (failed in a way that is tried again). |
| `bulk_change_post_duration_seconds{kind}` | Histogram. How long one attempt to apply a line took. |
| `bulk_change_pacer_permits_total{result}` | Counter. Posting permits asked of the shared per-second pacer, `granted` or `denied`. |
| `bulk_change_lines_settled_total{settlement, basis}` | Counter. Lines given a settlement, by settlement and the evidence that decided it (`REPORT_LOG`, `LATEST_STATE`, or `NONE` for a deadline or a person's verdict). |
| `bulk_change_transitions_total{to, reason}` | Counter. Control transitions that committed, by the dispatch state entered and the reason (`none` when there is no reason). |
| `bulk_change_operations{dispatch}` | Gauge. Bulk changes this release can drive, by dispatch state. |
| `bulk_change_holds{code}` | Gauge. Running bulk changes whose hold was reported in the last 60 seconds, by hold code. `AUTHORITY_UNAVAILABLE` above zero raises `BulkChangesAuthorityUnavailable`. |
| `bulk_change_oldest_runnable_line_age_seconds` | Gauge. Across running bulk changes that still have lines to apply and no blocking hold, the longest time one has gone without applying a line, on the database clock; 0 when none is waiting. Read by `BulkChangesNotAdvancing` and `BulkChangesStalled`. |
| `bulk_change_deadline_lag_seconds` | Gauge. How far past its settlement deadline the oldest unsettled applied line is; 0 when none is. Read by `BulkChangesSettlementLagging`. |
| `bulk_change_reconciler_lag_seconds` | Gauge. Age of the oldest device report that could settle an applied line and has not yet, measured once a minute. NaN until this pod has measured it, when its last measurement failed, and while another pod measures it. Read by `BulkChangesSettlementLagging`. |
| `bulk_change_reconciler_lag_measurable` | Gauge. 1 when this pod can measure `bulk_change_reconciler_lag_seconds`, 0 when its last pass found tenant sharding on, where the measurement is not taken across shard groups. While every pod reads 0, `BulkChangesSettlementLagging` watches only the settlement deadline. |
| `bulk_change_driver_last_pass_timestamp_seconds` | Gauge. Unix time of this pod's last completed bulk change driver pass; 0 until the first. Read by `BulkChangesDriverSilent`. |
| `bulk_change_authority_decisions_total{result}` | Counter. Fresh authority answers asked for a bulk change's grantee: `qualified`, `revoked` (a definite no) or `unavailable` (no answer, which holds the operation). |
| `bulk_change_fence_wait_seconds{action}` | Histogram. How long a bulk change transaction waited for its operation's fence, by action. |
| `bulk_change_fence_pending_total{action}` | Counter. Control requests answered `FENCE_PENDING` because in-flight posting did not drain in time, by action. Read by `BulkChangesFencePending`. |
| `bulk_change_admission_refusals_total{reason}` | Counter. Creates, starts and resumes refused at admission: `quota` (`QUOTA_EXCEEDED`) or `busy` (`ADMISSION_BUSY`). |
| `bulk_change_redaction_repairs_total{table}` | Counter. Bulk change rows redacted by the repair pass for devices deleted without it, by table. |
| `bulk_change_retention_rows_deleted_total{table}` | Counter. Bulk change rows removed by retention, by table. |
| `bulk_change_activated` | Gauge. 1 when the database enforces the device attribute writer protocol that bulk changes post under, 0 when it does not or cannot be read. Read by `BulkChangesNotActivated`. |

## Event processing: detection {#event-processing-detect}

Prefix: `devicechain_eventprocessing_`.

The metrics that alerts read are `detect_is_leader`, `detect_live`, `detect_checkpoints_total` (the
`DetectLeaderIsNotConsuming` alert reads all three) and the `detect_fence_*` counters that back the
[geofence alerts](./detection-engine.md#what-to-watch). `detect_consumer_pending` is the lag signal
that `DetectConsumerBacklogHigh` watches, and `detect_watermark_lag_seconds` is the one behind
`DetectWatermarkLagHigh`. `detect_loop_heartbeat_timestamp_seconds` is the engine's own liveness: if
it is stale while `detect_is_leader` and `detect_live` both read 1, the loop is hung inside a call.

| Metric | Means |
| --- | --- |
| `detect_applied_stream_seq` | Highest JetStream stream sequence captured in the committed snapshot. |
| `detect_checkpoint_failures_total{stage}` | Scheduled DETECT checkpoints that did not commit, by stage (publish, serialize, save). A checkpoint call that outlives its deadline counts against the stage it was stuck in. A stale-writer refusal is not counted here: that ends the process. |
| `detect_checkpoint_min_spacing_seconds` | Gauge. The shortest time the engine lets pass between two count-triggered checkpoints: four times the cost of the last committed snapshot, never more than `checkpointIntervalSeconds`. It tracks `detect_checkpoint_seconds`, so it grows as the engine's state, and its snapshot, grows. When it sits at `checkpointIntervalSeconds`, count-triggered checkpoints are as rare as the setting allows, so a rising `detect_consumer_ack_pending` and a growing `detect_consumer_pending` alongside it mean checkpoints are slowing the consumer: look at `detect_snapshot_bytes` and the serialize and save times. |
| `detect_checkpoint_save_seconds` | Time each committed snapshot spent being written to the database, as a distribution: the second part of a checkpoint's cost, after serialization. |
| `detect_checkpoint_serialize_seconds` | Time each committed snapshot spent serializing the engine's state, as a distribution: the first part of a checkpoint's cost. |
| `detect_checkpoints_total` | Committed DETECT snapshot checkpoints. |
| `detect_consumer_ack_pending` | Delivered-but-unacked messages on the resolved-events durable consumer (in-flight work). |
| `detect_consumer_pending` | Undelivered messages waiting on the resolved-events durable consumer (the primary DETECT lag signal). |
| `detect_derived_publish_ack_seconds` | Time each published derived event waited for the broker to acknowledge it, as a distribution. Successful publishes only. It is not detection latency: a detection of a replay-deterministic rule is published within about a second of firing, ahead of the checkpoint that commits it, and every other detection waits for its checkpoint. |
| `detect_derived_publish_pass_seconds` | Time each publish pass (a tick or a checkpoint) spent publishing its detections, from the first send to the last acknowledgement, as a distribution. It does not include the time detections waited for a pass. |
| `detect_derived_publish_outstanding` | Derived events sent and waiting for the broker's acknowledgement right now (bounded by `derivedPublishing.maxInFlight`). |
| `detect_derived_publish_outstanding_bytes` | Payload bytes of those events (bounded by `derivedPublishing.maxBufferedBytes`, except that a single larger event is sent on its own). |
| `detect_derived_publish_window_full_seconds_total` | Seconds checkpoints spent waiting for an acknowledgement while another detection was ready to send but the in-flight limit or byte budget had no room. |
| `detect_derived_publish_lane_waits_total` | Detections that waited for an earlier detection of the same device (or correlation anchor) to be acknowledged before they could be sent, with `derivedPublishing.maxInFlight` above 1. |
| `detect_derived_publish_failures_total{outcome}` | Derived-event publishes without a positive acknowledgement, by `outcome`: `unknown` (a timeout: the event may have been stored) or `failed` (the broker refused it). Each defers its checkpoint and is retried with the same event and identity, so a stored one is not stored twice. |
| `detect_derived_publish_stale_outcomes_total` | Publish outcomes refused because they did not belong to a publish the current checkpoint was waiting for. Always zero unless something is wrong. |
| `detect_derived_events_published_total` | Derived signal events published. |
| `detect_derived_events_rejected_total{reason}` | Detections dropped before publish, by reason (bounded enum). |
| `detect_calculated_averages_total{outcome}` | Events whose time window averages were `published` for history and live state, or dropped: `no_stream` because the calculated averages stream does not exist, `unreadable` because they could not be encoded. Rules use the averages in every case. |
| `detect_calculated_averages_early_checkpoints_total` | Checkpoints made early because the averages waiting to be published reached their size limit. |
| `detect_events_applied_total` | Resolved events fed into the DETECT engine. |
| `detect_fact_persist_retries_total` | Retries of a fact projection write (rules, roster, attributes, deletions) that failed with a non-terminal error. The fact stays unacked and this consumer is blocked behind it until a retry commits. |
| `detect_fall_floors` | Retained times of last clears: one per rule and device that has cleared, kept without expiry so that a reading older than the clear can never leave a rule raised over a cleared alarm. Not counted as live keys. |
| `detect_fanout_events_total` | Per-rule core events produced by the resolved-event fan-out. |
| `detect_fence_archive_skew_total` | Geofence archive reads that failed because device-management does not serve the manifest doors — it is running a build from before manifest delivery. Repairs itself when that service rolls forward. |
| `detect_fence_geometry_cache_evictions_total` | Compiled-geometry cache entries dropped to stay inside the cache's vertex bound. |
| `detect_fence_geometry_cache_hits_total` | Compiled-geometry cache lookups served from cache, avoiding both a cross-service read and a recompile. |
| `detect_fence_geometry_cache_misses_total` | Compiled-geometry cache lookups that had to fetch and compile the document. |
| `detect_fence_geometry_cache_vertices` | Total vertices held in the compiled-geometry cache — the quantity its bound is counted in. |
| `detect_fence_geometry_hash_mismatch_total` | Geofence geometry documents that did not hash to the content address they were requested under. Always a bug, never transient: the peer served the wrong row, something re-encoded the document in transit, or the archive is corrupt. |
| `detect_fence_geometry_unresolved_total` | Geofence manifest entries whose geometry could not be obtained from device-management's archive. Each one leaves that fence reporting unresolvable rather than answering, repaired by the next reconcile sweep if the cause was transient. |
| `detect_group_shard_busy_seconds_total{group, shard}` | Seconds each detection shard of each shard group has spent applying operations. Read it as a rate: it is the shard's utilisation, so a rate of 0.5 is a shard half busy. Healthy is every shard well under 0.9 with similar values. One shard far above the rest in its group is a hot key (one device or correlation anchor sending far more than the others); every shard near 1 means `detectShards` is the limit and the group is falling behind, which shows as a growing `detect_consumer_pending`. |
| `detect_group_shard_live_keys{group, shard}` | Gauge. Live windows, timers and latches held by each detection shard of each shard group. Healthy is a roughly even spread across the shards of a group. One shard holding far more than the others is key skew: its queue and busy time will be the ones that climb. |
| `detect_group_shard_queue_depth{group, shard}` | Gauge. Operations queued for each detection shard of each shard group, sampled on the loop's tick. Healthy stays near zero. A shard whose queue stays high is the slowest, and the group's loop waits on it at every checkpoint, rule change and query, which shows as a lagging group (`detect_group_consumer_pending` and `detect_group_watermark_lag_seconds`). |
| `detect_idle_advances_total` | Wall-clock idle advances that produced at least one detection. |
| `detect_idle_detections_total` | Detections produced by wall-clock idle advance (absence/duration/session firing on silence). |
| `detect_is_leader` | 1 while this replica holds the DETECT partition lease, from acquisition rather than from the end of the term build. |
| `detect_live` | 1 while this replica is consuming inside a held leadership term; 0 while standing by OR while building a term it has already acquired. |
| `detect_live_gap_fills_total{outcome}` | Times live consumption met a message whose stream sequence was more than one past the engine's and read the missing range from the stream, by outcome: filled (the range was read and held messages), absent_only (the stream held none of it: purged or evicted), failed (an attempt to read the range did not complete; live consumption parks and the attempt repeats every tick, so a sustained outage counts every attempt, not once). |
| `detect_live_gap_sequences_total{outcome}` | Stream sequences inside live gap fills, by outcome: applied (a message the broker had counted as delivered that never reached the loop, now applied), absent (not in the stream: purged or evicted), skipped (read back unprocessable, and recorded as handled without applying anything). A non-zero applied rate means deliveries are being lost between the broker and this loop. |
| `detect_loop_heartbeat_timestamp_seconds` | Unix time of the last pass of the DETECT single-writer loop, refreshed at least once per tick while a term is live. Stale while detect_is_leader and detect_live read 1 means the loop is hung inside a call. |
| `detect_restore_seconds` | Time to restore engine state from the snapshot store at startup. |
| `detect_rule_stat_write_failures_total` | Rule-health fire counter writes (one tenant's transaction) that failed or timed out and were dropped, not retried. Detection is unaffected (the counters are written in the background), but the console's rule-health counts fall short while this rises; the fires lost are in `detect_rule_stat_updates_discarded_total` with reason `write_failed`, and the cause is in the service log. |
| `detect_rule_stat_write_seconds` | Time each rule-health fire counter write (one tenant's transaction, including the tenant-deletion check it makes first) took on the background writer, as a distribution. It is not time the detection loop spent. Failed writes are included. |
| `detect_rule_stat_updates_admitted_total` | Published detections added to the rule-health fire counters, to be written in the background. |
| `detect_rule_stat_updates_coalesced_total` | Of those, the ones added to a rule already waiting to be written, so they cost no extra row. |
| `detect_rule_stat_updates_written_total` | Rule-health fire updates committed to the database. |
| `detect_rule_stat_updates_discarded_total` | Rule-health fire updates that will never be written, by `reason`: `full` (the waiting budget was exhausted), `overflow` (a rule's waiting count reached its ceiling), `closed` (arrived after the engine's leadership term ended), `write_failed` (its write failed or timed out), `purged` (its tenant was deleted first), `shutdown` (still waiting when the term ended). Detection is unaffected. |
| `detect_rule_stat_admission_contended_total` | Rule-health additions that waited for the background writer to finish a short bookkeeping step. Each wait is bounded and never includes a database call. |
| `detect_rule_stat_pending_keys` | Rules with fire updates not yet written (bounded by `ruleHealth.maxPendingKeys`). |
| `detect_rule_stat_pending_bytes` | Accounted memory of the fire updates not yet written (bounded by `ruleHealth.maxPendingBytes`). |
| `detect_rule_stat_oldest_pending_seconds` | Age of the oldest fire update not yet written: how stale the console's fire counts may be. |
| `detect_rule_stat_batch_rows` | Rules in each rule-health write, as a distribution. |
| `detect_rule_stat_batch_updates` | Fire updates in each rule-health write, as a distribution: how many single-row writes it stands in for. |
| `detect_rules_active` | Rules loaded into the DETECT engine. |
| `detect_stale_absence_dropped_total` | Absence **raises** dropped at publish because the device left the rule's scope: it was deleted, disabled, re-typed, or the rule version was superseded. It also counts a raise's paired clear when that raise was dropped in the same pass, and the clear a republish withholds because the new version keeps the rule. The clear for a device that has left scope is not dropped, so the alarm it raised is cleared. |
| `detect_superseded_frontier_dropped_total` | Detections of the duration, session and aggregate kinds that fire from the passage of time, dropped at publish because their profile version has been superseded. |
| `detect_tenants_over_keyed_state_budget` | Tenants whose live keys plus retained times of last clears (`detect_fall_floors`) exceed the per-tenant live-key budget. Never below `detect_tenants_over_live_key_budget`; the difference is the tenants that are within the budget on live keys alone. Reported only: nothing is suppressed and no retained time is dropped. |
| `detect_tenants_over_live_key_budget` | Tenants currently exceeding the per-tenant live-key budget. |
| `detect_tenants_over_retained_sample_budget` | Tenants currently exceeding the per-tenant retained-sample budget. |
| `detect_tenants_over_rule_budget` | Tenants currently exceeding the per-tenant rule-count budget. |
| `detect_watermark_lag_seconds` | Wall-clock time minus the engine watermark at the last checkpoint. |

## Event processing: reactions {#event-processing-react}

Prefix: `devicechain_eventprocessing_`.

`react_events_poison_dropped_total` is the series the `ReactPoisonDropping` alert fires on.
`react_actions_dropped_total{reason="unknown_kind"}` should always be zero: a non-zero value is a
defect to investigate, not load. `react_actions_not_enabled_total` should never show `raiseAlarm` or
`clearAlarm`, because that sink is always wired.

| Metric | Means |
| --- | --- |
| `react_actions_dispatched_total{action}` | REACT actions handed to their sink, by action type (includes idempotent replays). |
| `react_command_cause_omitted_total{reason}` | Commands a rule sent that command-delivery accepted only when resent without the record of why they were sent, by reason. `peer_lacks_cause`: command-delivery runs a version that does not accept it, which is expected only while an upgrade rolls out. `cause_invalid`: command-delivery refused the record, which is a defect. A resend can be answered with a command that already existed, so this counts accepted resends, not stored commands. |
| `react_actions_dropped_total{reason}` | REACT actions skipped without being attempted, by reason. unknown_kind: the rule definition carried an action type this build cannot dispatch (a forged or hand-edited definition; unreachable through the supported authoring path), so a non-zero value is a defect to investigate, not load. |
| `react_actions_not_enabled_total{action}` | REACT actions recognized but dropped because this deployment has no sink for them, by action type: sendCommand without command-delivery configured, or httpCall/publish without outbound connectors enabled. The alarm sink is always wired, so raiseAlarm/clearAlarm should never appear here. |
| `react_connector_egress_shed_total{action}` | Connector dispatch attempts (`httpCall`, `publish`) shed at the source for being over the tenant's outbound rate, by action type. Counted per attempt: a redelivery may shed and later admit the same action, so this is not a count of permanently dropped actions. |
| `react_command_refused_total{reason,result}` | Commands a rule tried to send that were refused before reaching command-delivery, by reason, always with `result="unwanted"`. `command_rate_limited`: the tenant was over its outbound rate. `command_loop`: the rule had already sent 120 commands to that device within a minute. `command_guard_full`: the loop guard was already tracking its maximum number of rule and device pairs. Each refusal is also recorded as a dead letter with reason `shed`, up to the dead-letter budget. |
| `react_command_governance_unresolved_admissions_total{cause}` | Commands a rule sent that were admitted at the platform default because the tenant's own ceiling was not known, by cause (`pending`, `unreachable`, `unknown-tenant`). Counted apart from the connector actions' `governance_unresolved_admissions_total`. No alert reads it: `TenantsMeteredAtPlatformDefault` watches only the `<area>_governance_unresolved_admissions_total` series. |
| `react_connector_shed_dead_lettered_total{action}` | Actions refused at the source (connector actions over the tenant's outbound rate, and commands refused for any reason on `react_command_refused_total`) and recorded as an individual dead letter with reason shed, by action type (`httpCall`, `publish`, `sendCommand`). |
| `react_derived_in_flight` | Derived events REACT has taken from the stream and not yet finished with: waiting for their device's worker or being dispatched. Normally at most `react_workers`; more while deliveries wait past their ack deadline. |
| `react_dispatch_lag_seconds` | How far behind the derived-event stream REACT dispatches: each event's age, from the broker storing it to its dispatch starting. This is the time a detection's alarm, commands and connector calls wait on REACT. |
| `react_events_dead_lettered_total` | Derived events written to the dead-letter stream after the redelivery cap, so their actions can be inspected rather than vanishing. |
| `react_events_orphaned_total` | Derived events whose rule was gone from the projection (nothing dispatched). |
| `react_events_poison_dropped_total` | Derived events dropped after the redelivery cap, because their dispatch kept failing. They are also written to the dead-letter stream, so this counts the same events as `react_events_dead_lettered_total`; it is kept because the `ReactPoisonDropping` alert fires on it. |
| `react_workers` | How many derived events REACT may dispatch at once (`react.workers`). Events of one device are dispatched one after another, in stream order, except that an event left for redelivery is dispatched again after the events behind it. |

## Device state {#device-state}

Prefix: `devicechain_devicestate_`.

Every ten minutes one replica at a time sweeps each tenant's last-known-state rows against device-management and corrects the ones that no longer match a device.

| Metric | Means |
| --- | --- |
| `orphan_sweep_deleted_total` | Counter. Device state rows the sweep removed, because their device no longer exists or was recreated under the same token. A burst right after devices are purged or deleted is expected, and a steady non-zero rate while you are deleting devices is normal. A rate that keeps climbing when no device has been deleted is a fault: something is removing devices without telling device-state. Look at the sweep's log lines (`Orphan sweep reconciled device states`) for the counts per pass. |
| `orphan_sweep_stamped_total` | Counter. Device state rows the sweep stamped with the incarnation of the device they belong to, so a later device recreated under the same token is recognised as a different one. Each row is stamped once, so a burst on the first passes after an upgrade, while rows written before the incarnation was recorded catch up, is expected and then falls to zero. A rate that does not settle is worth a look. |

A pass that cannot reach device-management skips that tenant's remaining pages and is retried at the next pass; it is not counted in either metric. The pass itself shows in the `orphan_sweep` series described under [maintenance passes](./observability.md#maintenance-passes).

## Event management {#event-management}

Prefix: `devicechain_eventmanagement_`.

| Metric | What it counts and what to do |
| --- | --- |
| `rollup_hour_backfill_complete_from_timestamp_seconds` | Gauge. Earliest fully refreshed hour boundary (Unix seconds). Older hours remain on minute rollups until filled. Exported only after this replica first acquires the backfill lock and reads progress. |
| `rollup_hour_backfill_remaining_windows` | Gauge. Hour windows still owed down to the earliest source chunk/minute bucket or rollup retention floor. Zero means caught up. Exported only after the first locked progress read. |
| `rollup_hour_backfill_windows_total` | Counter. Hour windows refreshed and recorded complete by this replica. Policy lock conflicts leave the window owed for the next pass. |
| `analytics_reconcile_newer_surface_skips_total` | Counter. Reconcile passes in which this pod found the analytics (SQL/BI) views already at a newer generation than its own release and left them untouched. Expected only while an upgrade rolls; a steady rate after every pod runs the same release means an older pod is still running. |
| `average_parent_missing_total` | Calculated averages that were dropped because the reading they belong to was never stored, although event persistence had passed it. An average whose reading is only late waits and is not counted. |
| `failed_events_recorded_total{source,reason}` | Records of events the platform refused or could not store that the [failed-events index](../guides/why-isnt-my-data-showing-up.md) read, by the area that wrote them and the reason. Every record counts, including those the flood bound folded into an existing row, so this is the platform's true rate of refusing events. `FailedEventsSustained` fires on it. |
| `failed_events_suppressed_total{reason}` | Records folded into an existing row's count instead of adding a row, because the device or the reason reached its hourly bound. A sustained rate here means one device, or one cause, is refusing events in volume. |
| `failed_events_unindexed_total{cause}` | Records the index did not store at all: `no_tenant` (the subject named no tenant), `undecodable` (the record would not decode), `erased` (the tenant's data has been erased) or `gave_up` (the store refused the record on every delivery). Only `gave_up` is a fault worth looking at; the record stays on the failure stream until it rolls off. |

## Event sources {#event-sources}

Prefix: `devicechain_eventsources_`.

The presence metrics belong to the broker-asserted MQTT presence that this service reads from the
broker. `presence_tap_off` is the one to alert on: it is 1 when that presence is not running on a
replica, labelled by why, and a long-lived MQTT fleet emits no advisories to show it. The canary pair
tells you whether presence is being read at all: `presence_canary_missed_total` rising means it is not.
`presence_reconcile_regressed_sessions` standing above zero means the repairs are not converging. The
`total_msg_*` counters are per source.

| Metric | Means |
| --- | --- |
| `command_wake_dropped_total` | Command wakes discarded because the queue was full; their commands are released later by command-delivery's reconcile pass, so this is a latency signal rather than a loss. |
| `command_wake_failed_total` | Command wakes that could not reach command-delivery; the reconcile pass covers them. |
| `command_wake_released_total` | Withheld commands returned to the delivery queue because their device reconnected. |
| `command_wake_requested_total` | Returning devices queued for a command wake. |
| `presence_advisories_skipped_total{reason}` | Broker connection advisories that produced no presence event, by reason. |
| `presence_canary_missed_total` | Canary probes whose own broker connection was NOT observed — presence is not being read. |
| `presence_canary_observed_total` | Canary probes whose own broker connection was observed end to end. |
| `presence_events_failed_total` | Presence transitions that could not be written to the inbound stream. |
| `presence_events_refused_total` | Presence transitions refused by the ingest admission gate (deleted tenant or tenant ceiling). |
| `presence_reconcile_regressed_sessions` | Devices found LIVE on a session id lower than the one the projection holds, as of the last reconciliation pass. A standing non-zero value means the repairs are not converging. |
| `presence_reconcile_repaired_total{direction}` | Presence repairs that reconciliation emitted because an advisory was missed, and that the device's status was then seen to take, by direction. A repair is counted on the pass after it is emitted. |
| `presence_reconcile_unapplied_total{direction}` | Presence repairs that the device's status had not taken by the next reconciliation pass, by direction. They were refused or lost, and are emitted again. A standing rate means repairs are not landing; a device deleted while it still showed as connected is one cause, since its repair is refused on every pass. |
| `presence_reconcile_runs_total{outcome}` | Presence reconciliation passes, by outcome. |
| `presence_reconcile_withheld_disconnects_total` | Devices that would have been marked offline had the broker inventory been provably complete. |
| `presence_released_total` | Devices handed back from asserted to inferred presence because this source stopped reading the broker. |
| `presence_sessions_regressed_total` | Presence transitions observed with a session id lower than this replica's high-water mark (a broker node's clock may be trailing its peers). Diagnostic only: whether such a transition is applied is decided downstream by the projection. |
| `presence_still_asserted` | Devices this source still had asserted at the start of the last release pass. The work empties itself, so a healthy drain walks this to zero and stays there. |
| `total_http_connections_closed_before_request{source}` | Count of connections to an HTTP ingest listener that closed before delivering a request — a header-timeout close, but equally a port scan, a TCP health check or a client that hung up. |
| `total_msg_decode_successful{source}` | Count of total messages successfully decoded. |
| `total_msg_failed_decode{source}` | Count of total messages that failed to decode. |
| `total_msg_tenant_deleted{source}` | Count of inbound messages refused because their tenant has been deleted and its data is being reclaimed. |

## LwM2M ingest {#lwm2m-ingest}

Prefix: `devicechain_lwm2mingest_`.

The leader and serving gauges are described with the [edge services](./edge-services.md#lwm2m-ingestion-metrics),
as are the metrics that page. The ones below are the rest. The command counters tell the story of a
command through the adapter: attempted, then succeeded or failed, with the offline, parked and drained
counters showing commands that waited for a device to wake. `command_park_errors_total` and
`command_response_publish_failures_total` are the two that mean a command can end as a `TIMEOUT`
although the device was not at fault.

| Metric | Means |
| --- | --- |
| `bad_requests_total` | Malformed /rd requests (e.g. a registration-item request with no location). |
| `coap_requests_total{code}` | Transport-level CoAP requests handled by the L0 health probe, by response code. The /rd registration outcomes are metered by the registrations/updates/deregistrations/expiries counters. |
| `command_drain_claim_errors_total` | Backlogged commands NOT dispatched because ownership could not be established with command-delivery (fail-closed; retried shortly). |
| `command_drain_claims_lost_total` | Backlogged commands another dispatcher or the delivery sweep claimed first, so this drain did not dispatch them — a duplicate actuation avoided, not a fault. |
| `command_drain_errors_total` | Drain fetches that failed; retried after a short delay while the device stays live. |
| `command_park_errors_total` | Undeliverable commands that could NOT be handed back to command-delivery; left unacked to retry on redelivery, and stuck in SENT until one succeeds. |
| `command_park_settled_total` | Hand-backs that moved no row because the command had already been answered, cancelled, expired or re-claimed — a settled outcome, not a fault. |
| `command_park_skipped_total` | Undeliverable commands NOT handed back because no parker is wired or the delivery envelope carried no dispatch nonce; they stay SENT and ride their TTL. |
| `command_response_publish_failures_total` | Command outcomes that could not be published to command-responses after local retries (the op already ran, so the command is not redelivered; it will TIMEOUT). |
| `commands_attempted_total{op}` | LwM2M commands dispatched to a live device (= succeeded + failed), by operation. |
| `commands_drained_total` | Backlogged (held or parked) commands dispatched to a live device by a drain. |
| `commands_poison_total` | Commands dropped as unprocessable (no parseable tenant in the subject, or an undecodable envelope). |
| `commands_served_offline_total` | Commands for a device this adapter serves that had no live connection — parked in command-delivery and drained on the device's next wake, or EXPIRED at their TTL if it never wakes. |
| `commands_succeeded_total{op}` | LwM2M commands the device acknowledged with a 2.xx, by operation. |
| `commands_tenant_deleted_total` | Commands ack-dropped because their tenant has been deleted and its data is being reclaimed — the platform declining to actuate an offboarded customer's hardware. |
| `deregistrations_total` | LwM2M explicit deregistrations (`DELETE /rd/{id}`). |
| `device_info_attribute_write_errors_total` | Harvested device-information attributes that could not be written to device-management; written again at the device's next harvest. |
| `device_info_attribute_writes_shed_total` | Harvested attribute batches dropped because the attribute-write pool was busy; written at the device's next harvest. A steady rate means device-management is slow to answer. |
| `device_info_harvest_retries_total` | Device-information harvests retried once because the device did not answer. |
| `device_info_harvest_skipped_total` | Device-information harvest requests not run: the device was harvested within the last hour, its shard's queue was full, it was no longer reachable, or it is disabled (or whether it is could not be checked). |
| `device_info_harvests_total{outcome}` | Device-information reads run when a device became reachable, by outcome: `complete` (every resource read), `partial` (some missing), `empty` (answered, but gave none), `unanswered` (did not respond). |
| `devices_registered_total` | Devices auto-created on their first LwM2M registration. |
| `handshakes_total` | Completed DTLS handshakes (each is a new authenticated LwM2M session). |
| `measurements_emitted_total` | Individual measurement samples durably written from LwM2M Observe/Notify. |
| `notifies_received_total` | LwM2M Notify messages received on an observed object instance. |
| `observe_terminal_notifications_total` | Notifications that terminated an observation (RFC 7641, e.g. 4.04 after the observed instance was deleted). |
| `presence_dropped_total` | Presence transitions dropped: an unregistered device on a no-auto-register credential, or a durable-emit budget exhausted. |
| `registrations_disabled_refused_total` | Registrations refused (`4.03`), and registrations ended at the next update (`4.04`), because an operator has disabled the device. |
| `sessions_rejected_total` | New sessions refused because the live-session ceiling (maxSessions) was reached. |
| `telemetry_devices_registered_total` | Devices auto-created on a first telemetry sample (rare: LwM2M devices are created at /rd registration). |
| `telemetry_tenant_deleted_dropped_total` | Telemetry samples dropped because the tenant has been deleted and its data is being reclaimed. |
| `telemetry_unknown_dropped_total` | Telemetry samples dropped for an unregistered device (auto-registration off for the credential). |

## Sparkplug ingest {#sparkplug-ingest}

Prefix: `devicechain_sparkplugingest_`.

The rest of the Sparkplug metrics, including the leader gauge, are described with the
[edge services](./edge-services.md#sparkplug-ingestion-metrics). `samples_skipped_total` exists
because a node that publishes only values with no numeric sample otherwise looks identical to an idle one.

| Metric | Means |
| --- | --- |
| `devices_registered_total` | Devices auto-registered on first sight of their Sparkplug identity. |
| `samples_skipped_total{reason}` | Metrics of accepted Sparkplug messages that produced no sample, by reason: non_numeric (a boolean, string, bytes, dataset or template value), null (is_null), unnamed (no name and no resolvable alias), untyped (an integer whose datatype neither the message nor its birth declared, and whose value reads differently as signed and unsigned, so it is not guessed; the service logs a rate-limited warning naming the topic and metric) or oversize (the message carried more than 16,384 metrics, so none of its readings were stored; the service logs a warning naming the topic). A node publishing only such metrics otherwise looks identical to an idle one. |

## Outbound connectors {#outbound-connectors}

Prefix: `devicechain_outboundconnectors_`. The service runs the [outbound connectors](../concepts/outbound-connectors.md) that REACT actions dispatch through.

| Metric | Means |
| --- | --- |
| `connector_dispatch_unlettered_total{action, outcome}` | Counter. Dispatches that ended in a terminal outcome and were not given an individual dead letter, because the dead-letter budget was used up (a tenant may write one a second, with a burst of 60, and the whole service ten a second, with a burst of 100). The dispatch is finished and acknowledged, so it cannot be replayed from the dead-letter list. `action` is `httpCall`, `publish` or `unknown`, and `outcome` is the dispatch's terminal outcome (`rate_limited`, `invalid`, `blocked`, `unsupported` and so on). Once a minute each affected tenant gets one summary dead letter with the counts per action and outcome, readable with `dcctl dead-letters`. A rise means something is failing in bulk: read the outcome. `rate_limited` means the tenant's connector traffic is over its egress ceiling, `blocked` means a connector points at an address a tenant may not reach, and `invalid` means a connector's stored configuration cannot be run. Fix the cause; the [`ConnectorDispatchRateLimited`](./alert-runbook.md#connectordispatchratelimited) alert watches the first. |

## Notification management {#notification-management}

Prefix: `devicechain_notificationmanagement_`.

Notifications that fail every delivery attempt are written to the dead-letter stream, where
`dcctl dead-letters` lists them. This counter tells you that pages were never sent.

`quiet_hours_total` and `suppression_total` partition held-row outcomes by the persisted `held_by_window` audit: rows held by a suppression window count under `suppression_total`, including when they later wait for quiet hours; other held rows count under `quiet_hours_total`. Window releases drain within a few scheduler passes, depending on the backlog.

| Metric | Means |
| --- | --- |
| `notifications_dead_lettered_total` | Alarms written to the dead-letter stream after every delivery attempt failed, so an operator can see which pages were never sent. |
| `quiet_hours_total{outcome}` | What quiet hours did to a notification, by outcome: held (held instead of sent), released (sent when the quiet stretch ended), dropped_resolved (dropped because the alarm was acknowledged or cleared), dropped_policy (dropped because the policy was disabled or deleted), dropped_exhausted (dropped and dead-lettered after 5 releases reached no channel) or superseded (dropped because the policy paged a newer event for the same alarm). |
| `suppression_total{outcome}` | Counter. Alarm suppression outcomes: `held` (page held), `rechecked` (live window still holds it), `escalation_skipped` (suppressed escalation skipped before claiming a tier), `released` (page sent), `superseded` (a newer page answered the hold), `dropped_resolved` (alarm acknowledged, cleared or on a newer cycle), `dropped_policy` (policy missing, disabled or no longer routing), `dropped_exhausted` (release attempts exhausted or permanently refused), `lookup_failed` (status lookup failed; paging continues). All nine outcomes are seeded at zero. |
| `deferral_oldest_due_seconds` | Gauge. Age in seconds since `release_at` of the oldest due notification deferral across tenants visited in the scheduler pass; zero when no visited tenant has a due row. Includes both quiet-hours and window holds; this measures overdue work, not total time held. |
| `ledger_writes_total{outcome}` | Delivery-ledger records by outcome: written, failed (the database refused or timed out, so the record is lost), dropped (too many writes already waiting; never attempted) or purged (the tenant has been deleted). The ledger never delays a notification, so a failed or dropped record is a missing record, not a missing notification. |

## User management {#user-management}

Prefix: `devicechain_usermanagement_`.

These count the dead-letter consumer, which stores a failure a service gave up on in a queryable store so it outlives the
stream's own seven-day window. `dead_letters_unstored_total` is the one that matters: a failure
the store could not take is recorded nowhere, and `DeadLetterStoreLosing` fires on it.

| Metric | Means |
| --- | --- |
| `dead_letters_stored_total` | Dead letters written to the queryable store, so a failure a consumer gave up on outlives the stream's own seven-day window. |
| `dead_letters_unstorable_total` | Dead-letter messages this consumer could not make sense of — no parseable tenant, or a body that is not an envelope. They are ACKED and counted rather than retried, because no redelivery makes a malformed message parse. |
| `dead_letters_unstored_total` | Dead letters that exhausted every delivery attempt without being stored — the store was unreachable for longer than the retries last. The failure they described is now recorded nowhere, which is the one thing this consumer exists to prevent. |

These count the tenant-deletion coordinator, which erases a deleted tenant's data from every storage system and then records completion. None carries a tenant label. See [Tenant deletion](./tenant-deletion.md#blocked-store) for how to read them.

| Metric | Means |
| --- | --- |
| `tenant_purge_in_flight` | Tenant deletions currently open. |
| `tenant_purge_oldest_age_seconds` | Age of the oldest open tenant deletion, from its cut; 0 when none are open. `TenantPurgeStalled` watches it. |
| `tenant_purge_store_blocked{store,reason}` | Open deletions each storage system is holding back, by store (`rdb`, `tsdb`, `broker`, `kv`, `detect`, `blob`, `other`) and reason (`deferred`: data still present or arriving; `error`: the store could not be asked). `TenantPurgeStoreFailing` and `TenantPurgeStoreHolding` watch it. |
| `tenant_purge_store_rows_erased_total{store}` | Rows, objects, messages or keys each store has erased for tenant deletions: the progress signal for a store that is blocked. |
| `tenant_purge_store_erase_duration_seconds{store}` | Histogram of how long one store's erase call took. |
| `tenant_purge_completed_total` | Counts completed tenant deletions. Every store is clean, both waiting windows have elapsed, and the retired token stays blocked for database writes. |
| `tenant_purge_erased_total` | Tenant erasure claims established: every storage system clean and settled, before the token hold elapses. A claim withdrawn because a store reported data again, and later re-established, counts again. |
| `tenant_purge_failures_total` | Times the coordinator could not carry one tenant's deletion through a pass. It retries on the next pass, so this counts attempts. `TenantPurgeCoordinatorFailing` watches it. |
| `tenant_purge_duration_seconds` | Histogram of seconds from a tenant's deletion to completion. Includes the quarantine period. |
| `tenant_purge_clean_duration_seconds` | Histogram of seconds from a tenant's deletion to the last store reporting clean. Excludes the settle and token-hold waits that follow: the time the erasure itself took. |

These count [two-factor authentication](../guides/two-factor-authentication.md). The first and last are what the `MfaVerificationFailuresSustained` and `MfaIdentityLocked` alerts watch. None carries an account or a tenant label.

| Metric | Means |
| --- | --- |
| `mfa_verifications_total{method,result}` | Codes checked, by method (`totp`, `recovery`) and result: `ok`, `invalid` (wrong), `replay` (a correct code already used), `locked` (refused by a lock), `expired` (a challenge that could not be used), `budget` (a request with more checks than its allowance), `rate_limited` and `unavailable` (the check could not be made). |
| `mfa_challenges_total` | Password sign-ins held for a code. |
| `mfa_enrollments_total{result}` | Setup events: `begun`, `confirmed`, `disabled` by the person, `reset` by an operator. |
| `mfa_identity_locks_total` | Attempts that locked the account's authenticator at sign-in or session step-up. Check for password or session misuse. `MfaIdentityLocked` watches it. |

These count how each replica follows the instance signing keys, which every user-management pod does every thirty seconds so that tokens signed by one pod verify on the others.

| Metric | Means |
| --- | --- |
| `signing_key_follow_failures_total` | Counter. Passes in which a pod could not read or install the instance's signing keys. The pod keeps the keys it last had, so a miss alone changes nothing. A failure that coincides with a key rotation is usually the pod racing the rotation, and the next pass clears it. A rate that continues means that pod's keys are going stale: after the next rotation, tokens signed with the new key may fail to verify on it. Look for `Signing-key follow failed` in its log, which names the cause (usually the database). |

## Update management {#update-management}

Prefix: `devicechain_updatemanagement_`. The service runs in the `default` and `full` profiles; see [Over-the-air updates](../concepts/over-the-air-updates.md).

`update_download_grants_total{result="not_configured"}` rising means no download base is set and no device can download: `updates.downloadBaseUrl` was set to an empty string, or the instance has no ingress to derive it from. `update_attempts_expired_total` counts devices that went quiet during an update; an `UNKNOWN` one waits for the device's inventory or an operator's `abandonUnknownUpdate`. `UpdateDownloadsNotConfigured`, `UpdateReportsMostlyRefused`, `UpdateRolloutStepsFailing` and `UpdateAttemptsGoingUnknown` watch these; see [over-the-air update alerts](./observability.md#update-alerts).

| Metric | Means |
| --- | --- |
| `update_attempts_expired_total{state}` | Update attempts the deadline sweep moved because the device went quiet: `TIMED_OUT` before installation was reported started, `UNKNOWN` during installation or reboot. |
| `update_desired_publish_failures_total` | Update assignments, download grants and cancels that could not be put on a device's desired topic. The device picks the state up at its next sync. |
| `update_download_bytes_total` | Artifact bytes streamed to devices. |
| `update_download_grants_total{result}` | Download grants devices asked for, by outcome: `granted`, or why not (`unknown_assignment`, `superseded`, `finished`, `cancel_requested`, `artifact_unavailable`, `not_configured`, `error`). |
| `update_downloads_total{result}` | Artifact download requests, by outcome: `served`, `aborted` (the client went away or the object could not be read mid-stream), or why it was refused before any byte was served (`capability_malformed`, `capability_invalid`, `capability_expired`, `stale`, `gone`, `range_not_satisfiable`, `busy`, `device_disabled`, `error`). A rise in `capability_invalid` may indicate guessing or use of a valid capability for the wrong artifact. |
| `update_reports_rejected_total{reason}` | Device messages update-management refused before applying them: `malformed`, `unattributable`, `throttled` (a sync during its per-device cooldown or a download request over its per-device limit) and `device_disabled` (the device is disabled). |
| `update_rollout_dispatches_total{result}` | Devices a group rollout decided: `dispatched` (assigned the update, or counted with an assignment of the same artifact it already had), or `skipped` (refused by the assignment rules: not found, disabled, incompatible, busy with another update). |
| `update_rollout_step_failures_total{stage}` | Rollout driver failures left for the next pass: `step` (one rollout's step failed: a database error, an unreadable compatible-profiles document on the artifact, or every device lookup failed because device-management is unreachable or not configured for update-management) or `list` (the query for the running rollouts failed, so no rollout was stepped). A steady rise means rollouts are not advancing. |
| `update_rollout_transitions_total{to}` | Rollouts the service moved on its own: `completed`, `paused_failure_threshold`, or `paused_artifact_not_assignable` (the artifact was retired or lost its required signature). |
| `update_reports_total{verdict,kind}` | Update progress and inventory reports, by `kind` (`progress`, `inventory`) and the verdict the update state machine gave: `APPLIED`, or why not (`DUPLICATE`, `STALE_ATTEMPT`, `DIGEST_MISMATCH`, `WRONG_COMPONENT`, `REGRESSION`, `UNCONFIRMED`, `NOT_CANCELLABLE`, `LATE`, `CONFLICT`, `INVALID_ATTEMPT`, `WRONG_KIND`, `UNKNOWN_ASSIGNMENT`). `DUPLICATE` is a harmless retry. Check which other verdicts are rising in a fleet for signs of a device-side bug. Judge the fleet on `kind="progress"`, since an inventory report from a device with nothing assigned is answered `UNKNOWN_ASSIGNMENT` or `UNCONFIRMED` by design. |

## Automation {#automation}

Prefix: `devicechain_automation_`. The service runs in the `full` profile or with `--enable-area automation`. The [versioning policy](./versioning-policy.md#preview-interfaces) covers enabling the automation area, the `automationInfo` query, and intent management and observation, including plans, shadow reports, and events. Intent promotion review and activation remain in Preview. Intent activation is unavailable in v2.0. These metrics describe observation and service health.

Every 15 seconds each automation pod makes a pass: it claims the published intents that are due and evaluates each one, at most two at a time per pod. `intent_evaluations_total` counts every evaluation by how it ended; all its series exist at zero from the pod's start. `AutomationBrokerAcceptedAnonymousClient`, `IntentReconcilerBoundaryNotHeld`, `IntentEvaluationClaimsLost` and `IntentEvaluationsStalled` watch these; each is described in the [alert runbook](./alert-runbook.md). An automation pod that finds the broker accepting an anonymous client when it starts refuses to start, but first serves its metrics, not ready, for 90 seconds, so the admission is scraped and the alert is raised; it then exits and keeps restarting, with the reason in its log. The reconciler's passes are the [maintenance task](./observability.md#maintenance-passes) `intent_reconciler`. The task `intent_permits` confirms once a minute the approvals of [acting intents](../guides/intents.md#acting-intents). Another, `intent_plan_prune`, deletes recorded evaluations past their retention once an hour.

| Metric | Means |
| --- | --- |
| `broker_probe_total{result}` | Connections the pod opened to the message broker presenting no credential, by what the broker did: `refused` or `unreachable` (the boundary is held), `open` (the broker let it in) or `inconclusive` (the probe could not tell). One probe at start and one every 60 seconds. A value above zero for `open` means the broker admitted an anonymous client. At start, the pod then refuses to start, after serving this value for 90 seconds; later, the pod is not ready and skips every pass until a probe is refused again. Read the value over a window, not its rate: each start of a pod that keeps refusing is first seen already at 1. |
| `intent_evaluations_total{outcome,code}` | Evaluations the reconciler started, by how each ended. `recorded` (a plan was written) and `unchanged` (nothing moved since the last plan) are completions. `dependency_failure` is an evaluation device-management did not answer, and `code` says why: `NO_SEAM`, `SEAM_UNSERVED`, `SEAM_PAGE_TOO_LARGE`, `SEAM_NO_ANSWER`, `SEAM_ANSWER_INCONSISTENT`, `SEAM_TARGET_CODE_UNKNOWN`, `READINESS_UNKNOWN`, `EVALUATION_DEADLINE`, `SEAM_BUSY`, `SEAM_TIMEOUT`. `discarded` is an observation that did not hold still while it was read, retried later, with `code` `OBSERVATION_MOVED`, `MEMBER_COUNT_MOVED`, `TARGET_REJECTED_MID_WALK`, `TARGET_VERSION_MOVED`. `parked` (the intent is no longer published), `epoch_moved` (the intent changed during the evaluation), `claim_lost` (another worker took the intent over, or the claim could not be renewed), `cancelled` (the pod was stopping) and `error` (the area's own database refused a read or a write) carry `code="none"`. `code="other"` is a sentinel this build does not name and is expected to stay at zero. |
| `intent_permits_passes_total{outcome}` | The passes that confirm the approvals of acting intents, one a minute on each pod. |
| `intent_plan_prune_passes_total{outcome}` | The plan prune's passes, one an hour on each pod. A pass that found nothing to delete is `complete`. |
| `intent_plans_pruned_total` | Recorded evaluations (plans) the prune deleted. An intent keeps its newest 5,000 and those of the last 90 days; the evaluation its status rests on is never deleted, however old it is. |
| `intent_reconciler_passes_total{outcome}` | The reconciler's passes. `skipped` is a pass on a pod that does not hold the broker boundary: it claimed nothing and asked device-management nothing. A pass that found nothing due is `complete`. |
| `intent_seam_calls_total{op,result}` | Calls to device-management's intent observation seam, by operation (`digest`, `intersect`, `page`, `preview`, `standing`, `readiness`, `permits`, `offer`, `wave`, `withdraw`) and outcome (`ok`, `rejected`, `busy`, `timeout`, `unserved`, `refused`, `unavailable`, `oversize`, `malformed`, `deadline`, `error`). Each retry is a call. Publishing an intent and evaluating one both make them. |

## MCP {#mcp}

Prefix: `devicechain_mcp_`.

| Metric | Means |
| --- | --- |
| `skill_reads_total{skill,kind}` | Successful embedded skill reads. `skill` is `alarm-storm-triage`, `device-anomaly-investigation`, `draft-intent-spec`, `intent-shadow-review` or `propose-change-for-approval`; `kind` is `prompt` for `prompts/get` or `resource` for `resources/read`, including supporting files. Listings and unknown names or URIs do not increment the counter or create series. No tenant, device or user labels. |

## Every service {#every-service}

Prefix: `devicechain_<area>_`, where `<area>` is the service's name without dashes (`devicechain_devicemanagement_ready`). Every service exports these.

`safety_gate_enabled` is what the [`SafetyGateDisabled`](./observability.md#safety-gates) alert reads.
The JetStream gauges report each stream's size against its configured limits and its replica health;
the replication alerts under [Replication](./observability.md#replication) are built on the latter.

| Metric | Means |
| --- | --- |
| `auth_gate_attempts_total` | Background auth-gate JWKS fetch attempts. |
| `auth_gate_failures_total` | Background auth-gate JWKS fetch failures. |
| `ready` | 1 when the data plane is ready (auth live), else 0. |
| `safety_gate_enabled{gate}` | 1 when an optional safety gate is wired in this service, 0 when it is OFF because its configuration is absent. An OFF gate lets work through that the gate exists to refuse (tenant_lifecycle: work for a deleted tenant; presence: commands to absent devices; rule_validation: uncompilable detection rules at profile publish). |
| `jetstream_peers_current{stream}` | RAFT peers currently caught up and online for this stream or KV bucket, including the leader. Below jetstream_replicas_actual means the stream is labelled replicated but is not. |
| `jetstream_replicas_actual{stream}` | Replica count JetStream reports for this stream or KV bucket. |
| `jetstream_stream_limit_bytes{stream}` | Configured MaxBytes ceiling for a JetStream stream. |
| `jetstream_stream_limit_messages{stream}` | Configured MaxMsgs ceiling for a JetStream stream. |
| `jetstream_stream_used_bytes{stream}` | Current on-disk bytes stored in a JetStream stream. |
| `jetstream_stream_used_messages{stream}` | Current message count in a JetStream stream. |

### Database connection pools {#database-pools}

Every service with a relational database exports these, under the same `devicechain_<area>_` prefix.
They are read from the connection pool itself each time Prometheus scrapes, so they describe the pool
at that moment. The `pool` label names the pool: `primary` is the service's own database, `shard-<n>`
a shard database it opened from configuration, and `guest-<name>` a connection to a database another
service owns (user-management's `guest-tsdb`, present from the first time it erases a tenant's
telemetry). Each replica reports its own pools, so add them up across replicas.

The one to watch is `db_pool_wait_duration_seconds_total`: its rate is how many callers, on average,
were waiting for a connection rather than using one. A rate that stays above zero while
`db_pool_in_use_connections` sits at `db_pool_max_open_connections` means the pool is too small for
the work, or something is holding connections for too long. A brief rise during a burst is expected.
There is no alert on these: how much waiting is harmful depends on the service and the load, so read
them alongside the service's own latency.

| Metric | Means |
| --- | --- |
| `db_pool_max_open_connections{pool}` | The most connections this pool may hold open at once: the service's `maxOpenConnections` setting, or its default. |
| `db_pool_open_connections{pool}` | Connections the pool holds open, in use and idle together. |
| `db_pool_in_use_connections{pool}` | Connections handed out and not yet returned. Equal to `db_pool_max_open_connections` means the next caller waits. |
| `db_pool_idle_connections{pool}` | Open connections with no caller. |
| `db_pool_wait_count_total{pool}` | Counter. Times a caller had to wait for a connection because the pool was at its limit. |
| `db_pool_wait_duration_seconds_total{pool}` | Counter. Total time callers spent waiting for a connection. Its rate is the average number of callers waiting at once. |
| `db_pool_closed_max_idle_total{pool}` | Counter. Connections closed because the pool already held as many idle connections as it may. A steady rate means the idle limit is below the open limit and the pool reconnects after each burst. |
| `db_pool_closed_max_lifetime_total{pool}` | Counter. Connections closed after reaching their maximum lifetime of one hour. A slow, steady rate is expected. |

### Session advisory locks {#advisory-session-locks}

Background passes that must run on one replica at a time hold a session lock in the database. When a
pass ends, the service releases that lock and confirms the release before it returns the connection to
the pool. If it cannot confirm the release, it closes the connection instead, and the database frees
the lock when that session ends. The pass still reports its own result, so a completed pass whose
cleanup failed still counts as completed in its task metrics. This counter is what records the failure.

| Metric | Means |
| --- | --- |
| `devicechain_rdb_advisory_session_cleanup_failures_total{reason}` | Counter. Lock releases at the end of a pass that could not be confirmed. `reason` is `error` when the release statement failed or ran out of time, and `not_held` when the session no longer held the lock. Expected to be zero. For `error`, the lock may remain held until the database session ends. Other replicas can skip their pass while it is held. If `error` keeps increasing, check the service log for release timeouts or connection errors. |

### Cross-service client {#cross-service-client}

Every service that calls another service through the shared client exports one more series. It is
the only one here with its own prefix, `devicechain_svcclient_`, and its `peer` label is the base URL of
the service being called, so it is bounded by the deployment and never by tenant or device.

| Metric | Means |
| --- | --- |
| `devicechain_svcclient_responses_truncated_total{peer}` | Counter. Successful (HTTP 200) responses from `peer` that exceeded the client's 1 MiB read cap, so the call failed with a "response too large" error and the caller must page the query. Error statuses are never counted here. Expected to be zero. A nonzero rate means a caller asks one service for more than fits in one answer, usually a fleet that has grown past what a single unpaged read returns; the log line of the failing service names the call. No setting raises the cap, so the fix is a narrower or paged request. |

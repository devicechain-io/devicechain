---
title: Ingest failures
sidebar_position: 7
---

# Ingest failures {#ingest-failures}

The **Ingest failures** page lists the events the platform refused or could not store, newest first. Open it when a device says it is sending and nothing appears: the page tells you whether the platform turned the events away, and why. This chapter is for the members who manage devices.

It is a report, not a queue. Nothing is re-sent, and the original events are not kept in your tenant's data. Fix the cause and the device's next events are accepted.

Use `dcctl events failed --provenance` to see the principal kind and target device when that information was recorded. Failures recorded before or during a rolling upgrade may have no provenance. These records show `unknown` and are never eligible for replay.

## Who can see it {#who}

The page needs the `device:write` grant, the one held by the members who manage devices and so can act on a refusal. It is not part of the read-only baseline every member holds, and it is not offered to a member whose access is limited to some customers. A member without the grant who opens the page sees a note saying so, and the page asks the platform for nothing.

## Open the page {#open}

Choose **Monitor → Ingest failures** in the sidebar. The page can also open already filtered: a device's detail page links here with that device when events from it were rejected in the last 24 hours, and a device profile's **Decoder** tab links here with the reason **Decoder failed**.

## Reading a row {#rows}

Each row is one refused event.

| Column | Meaning |
| --- | --- |
| **Recorded** | When the platform recorded the refusal. It is the platform's clock, not the device's. |
| **Reason** | Why the event was refused. A row with the reason **Other reason** also shows its reason code. |
| **Device token** | The token the sender named. It is the sender's claim, not proof that the device exists. A row reading **Further records for this reason** stands for records beyond the flood bound, below. |
| **What the platform said** | The platform's own wording, shortened. Under it, **The original event is no longer held; only this summary remains.** or **The original was not kept.** says what became of the event itself. |
| **Also folded in** | **+N more**: how many further records of the same reason from the same device were counted on this row. |

## Reasons {#reasons}

The chips above the table are the reasons. Each shows how many records of that reason the platform counted in the chosen time range, and a hover hint says what it means. Choose a chip to show only that reason; choose it again, or **All reasons**, to clear it. With a reason chosen, the page also names the devices most affected.

| Reason | What happened |
| --- | --- |
| **Unknown device** | No device has the token the sender named. Register the device, or correct the token it sends. |
| **Credential rejected** | The credential the device presented was missing or wrong. Check the device's credential. |
| **Not this gateway's device** | A gateway published for a device that is not assigned to it, or that does not exist. |
| **Device disabled** | The device exists and has been disabled. |
| **Invalid message** | The message could not be read, or a value in it was refused. The error text says which. |
| **Platform error** | A platform service the event needed could not be reached, or storing the event failed. Not something you can fix from the device; tell your operator. |
| **Integration alias changed** | An integration's event named a device that no longer holds the alias it was matched by. |
| **Decoder failed** | A payload decoder could not turn an uplink into readings. The start of the error says why. Open the device type's profile, **Decoder** tab, to see the kept failures and test them. |
| **Other reason** | A reason this version of the console has no wording for. The row carries its reason code. |

For what to check for each reason, see [Why isn't my device's data showing up](../guides/why-isnt-my-data-showing-up.md#reasons).

## Narrowing the list {#filters}

- **Time range**: **Last hour**, **Last 24 hours** (the default) or **Last 7 days**. The platform keeps the records for a retention window an operator sets, seven days by default, so a longer range simply shows what is still held.
- **Reason**: the chips described above.
- **Device**: type a device token in **Filter by device token…** to see only that device's refusals.

The list shows 25 rows to a page. If nothing matches, the page says so, and adds that a device whose data is missing for another reason is not listed here: for example, a disabled device's events are discarded and counted, not listed.

## Why a row can stand for many events {#flood-bound}

A fleet with one wrong credential can be refused thousands of events a second, and a list that kept every one would be useless. So the platform keeps at most 10 records an hour per device and reason, and counts the rest on the newest of them (**+N more**). It itemizes at most 1,000 records an hour per reason across all devices; the rest are counted on a single row marked **Further records for this reason**. The numbers on the reason chips include everything that was folded in.

## From the command line, and dead letters {#cli}

`dcctl events failed` reads the same records as a member of the tenant, with the same `device:write` requirement, and `--summary` counts them per reason as the chips do. See the [command reference](../reference/dcctl.md#dcctl-events-failed).

These records are not dead letters. An ingest failure is an event refused at the door, and the record is yours to read. A dead letter is a message that a platform service gave up on after accepting it, and it is kept for operators; it is read with `dcctl dead-letters` and is not listed here.

## Replay recovered telemetry {#replay}

After fixing the cause, preview a retry with a tenant-wide `device:write` grant. The preview checks the retained archive and the current device without creating a job or writing events.

```sh
dcctl events failed replay -t acme --email ops@example.com --password "$DC_PASSWORD" \
  --reason decode-failed --device sensor-17 --since 6h --dry-run
```

Remove `--dry-run` to submit the recovery job. Every selector narrows the same set. You can also repeat `--id` with the opaque failure IDs from `dcctl events failed -o json`, or select a failure writer with `--source-area`. A GraphQL request can inspect up to 100 candidates across all replay mutations in the request. Each tenant can submit one recovery request per second across the service, with a burst of ten. Read-only previews have a separate allowance of up to one request per second per tenant and a burst of up to ten across the configured replicas. The chart divides the allowance among the event-management replicas. Set the replica count through the chart so it updates the share on every pod. With a custom deployment, set `DC_REPLAY_PREVIEW_REPLICAS` on every event-management pod to the total replica count and roll the pods when that count changes. Previews require at most ten replicas. The worker makes up to ten attempts per second per tenant, with a burst of ten. Recovered readings draw only on what live ingest leaves of the tenant's reading limit, so replay and live ingest together stay within it.

Replay requires a direct device credential and the same enabled device incarnation at commit. A broker or transport assertion that carries only a device token receives `BROKER_ASSERTED` because a queued publish can outlive its device and the token can be reused. Ask the sender to resend records that have this refusal or an authentication or delegation failure. Replay restores event history and bypasses live state updates and automations.

- `WOULD_REPLAY` means the read checks passed. The archive can expire or the device can change before a live job runs.
- `REPLAYED` means the event committed. `DUPLICATE` means it was already stored or recovered.
- `NOT_REPLAYABLE` includes a refusal code. `STILL_FAILING` includes the new processing reason.
- `PAYLOAD_GONE` means the record lacks a usable retained payload. `PENDING` means the work is waiting for execution or a dependency. `UNAVAILABLE` means the preview could not complete its read checks.

The service records the submitting identity, selectors, and item outcomes. The service creates a job only when a selection has pending work, and the CLI prints its job and request IDs. After an interruption, repeat the command with the same selectors and `--request-id` to find the original job. Use absolute timestamps if you plan to reuse a request ID.

Enable `instance.config.infrastructure.messaging.failedEventReplay` after the ingest, resolver, and persistence pods complete the v1.12 upgrade and the broker's transitional shared login has been retired. Replay establishes a cutoff at the broker's current position for each source stream generation. Only sources after their cutoff and within the 31-day failure window are eligible. A recreated source stream receives a new cutoff. All devices already registered at first activation keep their existing event keys. New direct devices use incarnation-scoped content identities for events without alternate IDs. Events with alternate IDs keep the same device token and occurrence time key across authentication paths. Device-management continues to fence device enablement, disablement, and deletion after Preview is turned off. For an external broker, apply the current area grants from `dcctl broker permissions --instance-id acme` before upgrading device-management, even when Preview stays off. Before rolling back to a build that predates this fence, drain the event-management replicas running replay. Replay requires a broker lock lifetime of at least 30 seconds. With a shorter lifetime, the replay API reports the reason and device APIs, resolution, and ordinary persistence continue serving. Repair the lock lifetime and restart the replay services to activate Preview. Apply the change with the infrastructure update so the broker grants the dedicated replay logins. With an external broker, use `dcctl broker permissions --instance-id acme --failed-event-replay` to generate their grants.

### Turning replay on {#enable-replay}

Replay never slows or refuses live telemetry. The ingest services admit fresh readings on their own, exactly as they do with replay off, and report how many they admitted every second. Replay spends only what that live traffic leaves of the tenant's reading limit. It waits while live traffic uses the whole limit, while contention shedding holds the tenant down, while the tenant's limit is not yet known, or while no ingest service has reported. Live ingest never waits for event-management, so a slow, restarting or absent event-management costs replay time, not readings.

Switch replay on in its own upgrade, after every pod runs v1.12. `dcctl upgrade` refuses to switch it on while pods of an earlier release still run, and the chart refuses it in the upgrade that moves event-management from an earlier release. Upgrade with replay off, let the rollout finish, then switch it on.

The first upgrade that switches replay on replaces the event-management pods with a Recreate rollout, so expect a brief pause in event persistence. No event writer from before replay was on may keep running once replay starts. Later upgrades, restarts and releases are ordinary rolling updates. Turning replay off and on again also rolls normally. Device-management always rolls normally, so device sign-in, credential renewal and registration on first connect keep working throughout. A deployment that renders the chart without reading the cluster cannot tell the first rollout from a later one, so it recreates event-management on every rollout while replay is on.

A problem with replay turns replay off, never the service. Replay stays off on a pod, with the reason in its error log and on the `FailedEventReplayUnavailable` alert, when:

- the mounted configuration and the chart's `failedEventReplayEnabled` setting disagree. Under `instance.existingSecret`, keep `infrastructure.messaging.failedEventReplay` the same in the `instance` and `instance-runtime` entries and set `failedEventReplayEnabled` to match. The chart refuses an upgrade when it can see a disagreement.
- a replay broker login or the capability key is missing, or the broker refuses them. Check the replay login Secrets, and on an external broker, its replay grants.
- device-management's replay resolver does not answer.
- replay was switched on for the first time without a Recreate rollout of event-management (reason `writer_drain_unproven`). Upgrade once with `functionalAreas.event-management.strategy` set to `Recreate`, or switch replay off and then on again in two upgrades.

Event persistence, queries, device APIs and live ingest keep serving in every case.

## Related {#related}

- [Why isn't my device's data showing up](../guides/why-isnt-my-data-showing-up.md): what to check for each reason, retention, and the alert operators get.
- [Devices](./devices.md): a device's own page, which links here.
- [Console at a glance](./console-at-a-glance.md): where **Ingest failures** sits in the sidebar.

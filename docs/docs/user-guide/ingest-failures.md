---
title: Ingest failures
sidebar_position: 7
---

# Ingest failures {#ingest-failures}

The **Ingest failures** page lists the events the platform refused or could not store, newest first. Open it when a device says it is sending and nothing appears: the page tells you whether the platform turned the events away, and why. This chapter is for the members who manage devices.

It is a report, not a queue. Nothing is re-sent unless an operator has switched on [failed-event replay](#replay), and the original events are not kept in your tenant's data. Fix the cause and the device's next events are accepted.

Use `dcctl events failed --provenance` to see the principal kind and target device when that information was recorded. Failures recorded before or during a rolling upgrade may have no provenance. These records show `unknown`.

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
| **Device ID** | The ID the sender named. It is the sender's claim, not proof that the device exists. A row reading **Further records for this reason** stands for records beyond the flood bound, below. |
| **What the platform said** | The platform's own wording, shortened. Under it, **The original event is no longer held; only this summary remains.** or **The original was not kept.** says what became of the event itself. |
| **Also folded in** | **+N more**: how many further records of the same reason from the same device were counted on this row. |

## Reasons {#reasons}

The chips above the table are the reasons. Each shows how many records of that reason the platform counted in the chosen time range, and a hover hint says what it means. Choose a chip to show only that reason; choose it again, or **All reasons**, to clear it. With a reason chosen, the page also names the devices most affected.

| Reason | What happened |
| --- | --- |
| **Unknown device** | No device has the ID the sender named. Register the device, or correct the ID it sends. |
| **Credential rejected** | The credential the device presented was missing or wrong. Check the device's credential. |
| **Not this gateway's device** | A gateway published for a device that is not assigned to it, or that does not exist. |
| **Device disabled** | An existing failure record can show this reason if the device was disabled when the event arrived. |
| **Invalid message** | The message could not be read, or a value in it was refused. The error text says which. |
| **Platform error** | A platform service the event needed could not be reached, or storing the event failed. Not something you can fix from the device; tell your operator. |
| **Integration alias changed** | An integration's event named a device that no longer holds the alias it was matched by. |
| **Decoder failed** | A payload decoder could not turn an uplink into readings. The start of the error says why. Open the device type's profile, **Decoder** tab, to see the kept failures and test them. |
| **Other reason** | A reason this version of the console has no wording for. The row carries its reason code. |

For what to check for each reason, see [Why isn't my device's data showing up](../guides/why-isnt-my-data-showing-up.md#reasons).

## Narrowing the list {#filters}

- **Time range**: **Last hour**, **Last 24 hours** (the default) or **Last 7 days**. The platform keeps the records for a retention window an operator sets, seven days by default, so a longer range simply shows what is still held.
- **Reason**: the chips described above.
- **Device**: type a device ID in **Filter by device ID…** to see only that device's refusals.

The list shows 25 rows to a page and tells you when no records match. In v1.12 the resolver discards traffic from disabled devices and counts it in `devicechain_devicemanagement_resolve_device_disabled_total`. To diagnose that traffic, check the device's status and ask your operator to check the counter.

## Why a row can stand for many events {#flood-bound}

A fleet with one wrong credential can be refused thousands of events a second, and a list that kept every one would be useless. So the platform keeps at most 10 records an hour per device and reason, and counts the rest on the newest of them (**+N more**). It itemizes at most 1,000 records an hour per reason across all devices; the rest are counted on a single row marked **Further records for this reason**. The numbers on the reason chips include everything that was folded in.

## From the command line, and dead letters {#cli}

`dcctl events failed` reads the same records as a member of the tenant, with the same `device:write` requirement, and `--summary` counts them per reason as the chips do. See the [command reference](../reference/dcctl.md#dcctl-events-failed).

These records are not dead letters. An ingest failure is an event refused at the door, and the record is yours to read. A dead letter is a message that a platform service gave up on after accepting it, and it is kept for operators; it is read with `dcctl dead-letters` and is not listed here.

## Failed-event replay Preview {#replay}

Replay writes a failed event to the tenant's history once the cause is corrected. It never raises an alarm, sends a command or changes the last known state. It is off until an operator switches it on.

### Switch it on {#replay-switch}

```bash
dcctl upgrade <provider> <instance> --failed-event-replay
```

The upgrade stops `device-management` and `event-management` together before it starts them again. Devices keep sending and their messages wait, but Console calls to these services and new device sign-ins fail for about 1 to 2 minutes. Later upgrades keep replay on and are ordinary rolling upgrades. `--failed-event-replay=false` switches it off, with the same short stop. Do not set it through Helm values or `--values`: both are refused.

Only events that fail after the switch can be replayed. Switching off and on again starts over: failures from before the last switch can no longer be replayed.

### Replay events {#replay-events}

1. Correct the cause: the metric's type, the decoder, the missing device setting.
2. In **Ingest failures**, tick events, or set the filters to match up to 100 events. You need `device:write` for the whole tenant.
3. Choose **Preview**. Each event gets a result, and a reason when it cannot be replayed. Preview does not run the payload decoder or check the values again, so an event that **will be tried again** can still fail. When more than 100 events match, the newest 100 are included.
4. Choose **Replay** and follow the results. It replays the events you previewed, not later ones that match the same filters. Earlier replays stay listed under **Recent replays**.

From a terminal, preview first. Then replay the events you chose by the failure IDs that the preview printed, with one `--id` for each:

```bash
dcctl events failed replay --tenant <tenant> --email <email> --password <password> \
  --reason INVALID --since 24h --dry-run
dcctl events failed replay --tenant <tenant> --email <email> --password <password> \
  --id <failure-id> --id <failure-id>
```

Do not repeat the first command without `--dry-run`: it would search again, and could replay events you have not previewed.

### What can be replayed {#replay-limits}

| Event | Replayed |
| --- | --- |
| A reading, position or alert a device sent itself, over MQTT or HTTP | Yes |
| A raw payload a device sent itself, through its payload decoder | Yes |
| Anything sent through a gateway or an integration | No |
| Connect and disconnect events, and events the platform made | No |
| A message whose sender was not verified | No |
| A message received before the device was created, or from a device that was deleted since | No |

- An event that is already stored is reported as **Already stored** and is not added again.
- When only part of an event is in history, or history holds another value for one of its readings, the event is refused and nothing is written.
- If a device's clock ran ahead and the allowed clock difference was changed after the event failed, replay can store a second copy of a reading under another time.
- Each tenant can have 100 events waiting. You can make up to 10 replay attempts in a row. You regain one attempt every tenth of a second, up to a maximum of 10.
- Finished replays are removed from the list after about 80 days.
- Replayed readings do not count against the tenant's ingest limit a second time.
- A reading that failed before it reached its device is filed under the customers and groups the device has at the time of the replay.

## Related {#related}

- [Why isn't my device's data showing up](../guides/why-isnt-my-data-showing-up.md): what to check for each reason, retention, and the alert operators get.
- [Devices](./devices.md): a device's own page, which links here.
- [Console at a glance](./console-at-a-glance.md): where **Ingest failures** sits in the sidebar.

---
title: Commands
---

# Commands

Commands in DeviceChain are **two-way and persistent**. A command you issue is validated
against the device's capability contract and stored. It is dispatched only when the device can
actually receive it, and tracked until the device reports what happened or the command's
time-to-live (TTL) runs out. Nothing here is fire-and-forget.

To issue one, see [Sending a command](../guides/sending-commands.md).

## The capability contract {#commands-and-the-capability-contract}

A device profile can declare the **commands** its devices accept. Each has a typed parameter
schema: name, data type, required, min/max and enum. Those declarations make the profile a
contract rather than a label.

When a command is enqueued, it is validated against the **published** profile version, not the
draft. There are three outcomes:

| The profile… | Result |
| --- | --- |
| declares no commands | Anything is accepted. Declaring a vocabulary is opt-in, so a profile that has not adopted one keeps working exactly as before. |
| declares commands, and the key matches one | The payload is validated against that command's parameter schema. Unknown parameters, wrong types, out-of-range values and missing required parameters are all rejected. A command that declares no parameters accepts any well-formed JSON payload. |
| declares commands, and the key matches none | Rejected. A device cannot be sent a command its capability contract does not include. |

Command keys are matched **exactly**, including case. A mis-cased key is a mis-keyed actuation,
which is what this validation exists to stop.

Validation reads the published snapshot on purpose. A definition you have authored but not
published has not been communicated to anything downstream, so enforcing it would reject commands
the device actually accepts. Publish the profile to put a new command into force.

You can also read the published vocabulary. The platform lists the commands a device currently
accepts, resolved from its profile's published version by the same lookup the enqueue check uses.
The device itself reports nothing here. The console uses that list to offer the commands
directly: a picker of declared commands, and a typed form built from the selected command's
parameter schema, instead of a free-text box. A profile that declares no commands still gets
the free-text form, matching what the platform will accept.
When you create a command batch, its form also lists unpublished commands as unavailable.

## Command lifecycle {#command-lifecycle}

An issued command is persisted and tracked through a set of states.

These states mean the command is not finished yet:

- **`QUEUED`** — accepted and validated, awaiting its first dispatch decision. It is normally
  transient: a command does not linger here. The exception is a disruptive command waiting for a
  [maintenance window](#maintenance-windows): it stays `QUEUED`, with `dispatchAfter` set to the
  next opening, until the window opens.
- **`HELD`** — the platform is deliberately withholding the command because the device is known
  to be away. This is where an offline fleet's backlog collects, and it can sit for days. A held
  command counts as in flight: you can still cancel it, and a TTL that lapses on it records
  `EXPIRED` rather than `TIMEOUT`, because the command never went out. It returns to `QUEUED`
  when the device comes back. A command queued for a device that is then
  [disabled](../guides/device-credentials.md#disabling-a-device) is held too, and stays held until
  the device is enabled, not until it reconnects: see
  [Commands held for a disabled device](../guides/sending-commands.md#held-while-disabled).
- **`SENT`** — the platform sent the command to a topic or handed it out by HTTP pull. Read it as
  *dispatched toward a device the platform believed was live*, not as proof the device has it. A
  device that drops between the presence check and the publish still lands here. A command that
  stays here with no outcome for several minutes may be one nothing is holding any more; see
  [When the platform loses track of a command](#stranded-commands).
- **`PARKED`** — it was published, the transport found no live connection to the device, and the
  platform still holds it. This is the state for a sleeping device, and the command is delivered
  on the device's next wake. Like `HELD`, it counts as in flight: you can still cancel it, and a
  TTL that lapses on it records `EXPIRED` rather than `TIMEOUT`, because the command never
  reached a device. See [Registered is not the same as reachable](#parked-commands). On
  [LwM2M](./lwm2m.md), a command can also be `PARKED` while its device is connected: when the
  device's queue is full, when it has just reconnected, or when a command ahead of it could not be
  confirmed. Such a command can be delivered moments later, without waiting for a wake.

These states usually end the command. If the platform refuses a repeated acknowledgement of a
`ONEWAY` HTTP pull command after the route closes, it changes `SUCCESSFUL` to `FAILED` with outcome
`UNKNOWN`.

- **`SUCCESSFUL`** / **`FAILED`** — the device, transport or platform determined the result. An accepted acknowledgement of a one-way HTTP pull command counts as success. The platform records `FAILED` in cases such as these:
  - the device's transport cannot carry commands at all;
  - a device did answer, but the platform could not record the answer after every attempt;
  - the platform could not publish the command to its device and stopped retrying;
  - the command was waiting for a maintenance window and its device's profile no longer defines it;
  - the device missed the final HTTP pull acknowledgement deadline.

  In each of these the command's `error` field says which, so you never mistake a
  platform-side `FAILED` for the device reporting a fault.
- **`TIMEOUT`** — it was dispatched and the device never answered. A transport that runs the exchange itself reports a device that does not answer the same way, so the [LwM2M](./lwm2m.md) adapter's "no answer" settles as `TIMEOUT` too, with its own wording in `error`, not as `FAILED`.
- **`EXPIRED`** — its TTL elapsed before it ever reached a device.
- **`CANCELLED`** — an operator or a tenant called it off.

`EXPIRED` and `TIMEOUT` answer different questions, and confusing them sends you looking in the
wrong place. `EXPIRED` means the command never got to a device, so a run of them says deliveries
are not landing. `TIMEOUT` means a command did go out and nothing came back, which points at the
device.

### What a finished command amounts to {#outcome}

Every terminal command carries an `outcome` that tells you what the platform could establish.

- **`SUCCEEDED`** — the platform recorded success. For example, the network server queued an unconfirmed LoRaWAN downlink.
- **`NOT_DELIVERED`** — the platform treats the command as undelivered (`EXPIRED`, `CANCELLED`, and the `FAILED` cases where the transport cannot carry commands, the platform stopped trying to publish, the device's profile no longer defines a command that was waiting for a window, or a command on the [HTTP pull channel](#http-command-pull) was handed out as many times as it allows and never acknowledged). A pull device may have received the command. **Wait for the platform to accept the acknowledgement before acting.**
- **`REJECTED`** — the device received the command and reported a failure.
- **`UNKNOWN`** — the device may have acted. This includes `TIMEOUT` and a `FAILED` after a lost response, a refused repeat acknowledgement of a one-way command or replacement of a device that may have received the command.

It is recorded by the write that finished the command, not worked out from `status` and `error`, and a live command has none. [Retrying a batch](../guides/commanding-a-fleet.md#retry-the-devices-that-did-not-succeed) is selected by it.

### Commands to a device that is away {#commands-to-a-device-that-is-away}

Over MQTT, a command reaches only a device that is connected and subscribed at that instant. The
broker does not hold it for the device to collect later. Without a check, a command published
toward an absent device would be lost, and the platform would have no way to know: it would record
the command as sent, nothing would answer, and a week later it would read `TIMEOUT`. That is a
permanent record blaming a device that was never given the command.

So the platform checks before it publishes. When a transport reports that a device is not
connected, its commands move to `HELD` instead of being published. They return to `QUEUED` when
the device comes back — normally within a second or two of it reconnecting, because the transport
that owns the connection says so directly.

A periodic pass also re-checks the withheld set against what the platform currently believes about
each device, so a backlog is still released if that announcement is lost. Both paths depend on the
platform learning the device is back. The presence record changing is what releases the hold; the
announcement only makes it happen sooner.

Four limits apply:

- **The check needs a transport that reports connections.** For a device whose transport only
  carries data, "no events recently" is not evidence the device cannot receive. A device reporting
  hourly is quiet for 59 minutes of every hour and reachable throughout. Those commands are
  dispatched as before.
- **It is a check, not a queue.** A device that disconnects between the check and the publish still
  loses the command. What the check removes is the case the platform could see coming. A transport
  that keeps its own queue for a sleeping device is handled separately; see
  [Registered is not the same as reachable](#parked-commands).
- **Commands to Sparkplug devices are delivered only when the device's source enables them.** Sparkplug
  nodes live on your own MQTT infrastructure, so the platform sends over its Host Application session
  and only when a source has opted in. With it off, which is the default, a command is recorded `FAILED`
  immediately. With it on, a command is confirmed by the node reporting the value, not by an
  acknowledgement. See [Sparkplug commands](./sparkplug.md#commands).
- **A hold outlives the transport that caused it.** Only the transport that reported the device
  absent can report it back. If that transport stops running, the backlog waits until each
  command's own expiry. [Returning the device to inferred
  presence](../deployment/edge-services.md#demoting-a-device) releases it, because the hold is
  keyed on a device being reported absent, and an inferred device is not.

A run of `TIMEOUT` against devices you know are intermittent is still best read as a statement
about when they were connected rather than about their firmware — but it should now be a much
shorter run.

### Registered is not the same as reachable {#parked-commands}

The presence check asks whether a device is **registered**. For a device that sleeps by design,
such as an [LwM2M](./lwm2m.md) device in queue mode, that is a different question from whether it
can be reached right now. The device is registered, so the check passes and the command is
published. The transport then finds no live connection, and the command goes nowhere.

This is the same problem as the one above, one layer down, and it used to end the same way. The
command sat in `SENT`, which also means "the platform handed it to the device", so one status
carried two opposite meanings. A week later the record read `TIMEOUT`, blaming a device that was
never given the command.

Such a command now records **`PARKED`**: published, nobody there to receive it, and still the
platform's to deliver on the device's next wake. Because the platform still holds it:

- **A lapsed TTL records `EXPIRED`, not `TIMEOUT`.** The command never reached a device, so the
  record says so rather than blaming the device for not answering.
- **You can cancel it**, on its own or as part of a fleet write, and cancelling stops it from
  going out on the next wake. That is not a promise the operation never ran. A hand-back can be a
  retry of a publish that did reach the device before its connection lapsed, so read a cancel as
  "it will not be delivered again", not "it was never carried out". Calling off a fleet write used
  to report parked commands as already sent and therefore beyond recall, when the platform was
  still holding them.
- **It counts against the tenant's undelivered-command ceiling**, exactly like `QUEUED` and
  `HELD`. It is work the platform is still carrying.

`PARKED` does not always mean the device is asleep. The LwM2M adapter also hands a command back
while the device is still connected, when that device's queue is full, when the device has just
reconnected and has commands waiting, or when a command ahead of it could not be confirmed
with command-delivery. Those commands record `PARKED` too. The connected device can receive them
a few at a time without waiting for another wake.

### When the platform loses track of a command {#stranded-commands}

Hand-back only works while something is still holding the command. A command can also reach
`SENT` and then be reached by nothing at all:

- the pod that published it dies before it can record the outcome;
- a transport gives up after exhausting its retries;
- an instance is running without the piece that performs the hand-back.

Nothing is wrong with the device or the command. The command has no owner any more, and `SENT`
has no exit that does not need one — except the TTL, which records `TIMEOUT`.

That is the same mislabel `PARKED` exists to remove, arriving by a different road, and the
platform closes it the same way. A background pass looks for commands that have sat in `SENT`
with no outcome for longer than the platform could still have been working on them. That
threshold is derived from the messaging layer's own retry budget and the slowest delivery sweep an
operator may configure — about ten minutes today, not a number chosen by hand. Commands the pass
can safely re-arm become `PARKED`, and are delivered on the device's next wake like any other
parked command.

Two limits are deliberate:

- **It applies to LwM2M devices only.** `PARKED` asserts that a command reached nothing, and for a
  device on plain MQTT the platform cannot honestly say that. An MQTT command is delivered live to
  whoever is connected at that instant, so a command that appears to have gone nowhere is
  indistinguishable from one that arrived and whose answer was lost. For those devices the
  behaviour is unchanged.
- **Re-arming accepts that a command may be carried out twice when its answer was lost.** A
  command with no recorded outcome is not the same as a command that was never carried out: the
  device may have acted and the report been lost. Re-arming is still the better answer, because
  the alternative is a guaranteed `TIMEOUT` on a command the platform genuinely never delivered,
  written against a device that did nothing wrong. It is the same at-least-once guarantee that
  applies to a hand-back: read a re-armed command as "it will be delivered", not "it had not been
  carried out".

A late *delivery* is different, and it cannot cause a second actuation. After a long LwM2M outage,
the original delivery of a re-armed command can still turn up — redelivered after a failover, or
picked up for the first time once the adapter is running again. Before an LwM2M command reaches a
device, the adapter confirms with the platform that the delivery it holds is still the command's
current one. A delivery the platform has since re-armed or re-sent is discarded instead of carried
out. The confirmation moves the command's `sentTime` to the moment the device was actually sent
it.

### How much backlog a tenant may hold {#held-command-ceiling}

The backlog shrinks in the following cases:

- a device comes back or wakes up;
- a command's TTL lapses and it records `EXPIRED`;
- someone calls a command off and it records `CANCELLED`;
- the profile no longer defines a command waiting for a maintenance window, so the command ends in `FAILED`.

For a fleet that stays off and is left alone, the backlog sits until the TTL horizon. So it is
bounded per tenant, and the bound is a real number at every level: **no setting means
"unlimited."** An unbounded backlog would be growth in durable storage that a tenant can trigger
and an operator cannot see.

The limit resolves down a cascade: the tenant's own override if it has one, otherwise its tier's,
otherwise the platform default of **10,000**. A tenant already at its limit has the next command
refused with the code `HELD_CEILING_EXCEEDED`.

:::note It bounds undelivered work, not just held work
The count is every command `QUEUED`, `HELD` or `PARKED`, not only those withheld for absent
devices, so a tenant whose fleet is entirely present can still be refused purely on in-flight
enqueue volume.
Queued commands drain within a tick, so they contribute about one tick of enqueue rate: small, but
not zero, and a tenant issuing near its ceiling at a high rate will feel it.
:::

#### Part of the ceiling is reserved for delivery {#delivery-machinery-reserve}

Not all of the ceiling is available to you. A share of it — **20% by default**, so 2,000 of the
platform's 10,000 — is kept for the platform's own command delivery, and only the platform draws
on it. Everything that issues commands on your behalf is bounded by the remainder: the console,
the SDKs, `dcctl`, and your own integrations alike.

The reserve exists because of what a fleet write can otherwise do. "Reboot every pump" is a single
legitimate request that can fill the whole ceiling at once. From that moment, every command your
automation rules try to send is refused until the backlog drains, which for an offline fleet can
mean days. The reserve keeps your alarm-driven automation working while a fleet write is in
flight.

It applies the same way whether you send one command or ten thousand. A batch is admitted up to
the same limit a loop of single commands would reach, so there is no way around it and no
advantage to either shape. See [One command, many devices](#command-batches).

A refusal names the limit that actually applied. When the reserve is what bound you, it also says
how much was set aside, so a caller refused at 8,000 against a visible ceiling of 10,000 can tell
the two numbers apart. The reserve is an operator setting, not a tenant one; it cannot be raised or
lowered per tenant.

#### Retrying a ceiling refusal {#retrying-a-ceiling-refusal}

`HELD_CEILING_EXCEEDED` is the **only temporary coded rejection** the enqueue path produces.
It clears on its own as the backlog goes out. A dependency outage instead fails the enqueue
with a GraphQL error whose `extensions.code` is `UNAVAILABLE`; no command was created and
you can retry the request unchanged once the dependency is back. Other dependency failures
remain uncoded. Every other coded rejection describes a request that will be exactly as wrong
on the next attempt and should be surfaced to a person. See
[Sending a command](../guides/sending-commands.md#when-an-enqueue-is-refused).

### Devices that fetch their commands over HTTP {#http-command-pull}

A device that only speaks HTTP, such as a battery sensor that wakes, sends a reading and sleeps, holds no connection the platform can publish to. Set the device type's `commandChannel` to `HTTP_PULL` and its commands wait for the device to ask. A device type with no value, or with `PUBLISH` (the default), is not affected: its commands are delivered exactly as before.

The device uses three requests on the HTTP ingest listener, each with `Authorization: Bearer <the device's access token>`. The device in the path must be the device the token belongs to, and a token in the URL is never accepted.

| Request | Meaning | Answers |
| --- | --- | --- |
| `GET /{instanceId}/{tenant}/devices/{device}/commands?wait=25` | Claim the commands waiting for the device. `wait` is how many seconds to hold the request open when none are waiting: 0 to 30, 25 by default. | `200` with `{"commands": [...]}`, or `204` when none arrived. |
| `POST .../commands/{command}/ack` | The command reached the device. Send it **before** acting on the command, and act only once it is accepted. | `204`. |
| `POST .../commands/{command}/response` | What the device did: `{"success": true, "payload": ..., "error": "..."}`. | `204`. |

The body of the `200` and of a response are published as [command-pull.schema.json](pathname:///schema/device/command-pull.schema.json) and [command-pull-response.schema.json](pathname:///schema/device/command-pull-response.schema.json). `401` means the token was not accepted, `403` that it belongs to another device or the device's type has not opted in, `404` that the command is not this device's, `409` that the command is not waiting for that request, and `429` that the tenant or the device already has as many requests being held open as it may (retry after the `Retry-After`, 5 seconds) or the source address is making too many requests. `503` means retry.

A device may hold at most two waiting polls on each replica: its own, plus one for a reconnect whose earlier connection the server has not yet seen close. A third waiting poll from the same device is refused with `429` and `Retry-After: 5` even when its tenant has room, so keep one poll open at a time. A request with `wait=0` is never held open, so neither the device's limit nor the tenant's counts it.

Only one pull can claim each attempt. If the platform gets no acknowledgement within 60 seconds and attempts remain, a later pull can return the same command. A held request asks the platform for the device's commands every couple of seconds, so a command issued while a device is polling reaches it within a few seconds.

**Turning it on during an upgrade.** Upgrade device-management first, and set a device type's `commandChannel` to `HTTP_PULL` only once every replica of every service has been upgraded. A command-delivery replica from before this channel publishes a pull device's commands to a subject nobody reads, and they time out. If the command channel cannot be resolved, affected commands stay `QUEUED` without being published or moved to `HELD`. They are reconsidered on the first delivery sweep after recovery (30 seconds by default); decided cached or partial answers still apply. Existing `HELD` commands stay held while their channel is undecided.

When a command's channel cannot be resolved, it stays `QUEUED` for the next delivery sweep; an existing `HELD` command stays held. The reconciler continues through releasable pages within half its interval, stopping at the first page with no releases.

**Acknowledging.** A command whose acknowledgement does not arrive within 60 seconds is handed out again by the next pull, with a higher `attempt`, until its `maxAttempts` are spent (3 unless the command sets another, up to 10). After that it fails with outcome [`NOT_DELIVERED`](#outcome) and no delivery time. This rests on the device acknowledging before it acts: an unacknowledged command is one the device has not been seen to act on, so sending it again is safe. A device that acts first and acknowledges afterwards can be handed a command twice and should not rely on the acknowledgement for that.

**Act on a command only after its acknowledgement is accepted with `204`.** On a timeout, `429` or a `5xx`, send the acknowledgement again. On `401`, refresh the credential first. On `403`, `404` or `409`, stop and discard the command. A `409` can also answer a repeated acknowledgement that was accepted earlier. If that command was one-way, its result becomes `FAILED` with outcome [`UNKNOWN`](#outcome), because the platform cannot tell whether the device carried it out.

**One-way commands.** A command created with `deliveryMode: ONEWAY` is completed by its acknowledgement: it becomes `SUCCESSFUL` and the device sends no response. `deliveryMode` and `maxAttempts` are accepted only for a device on the `HTTP_PULL` channel; for any other device the command is refused with `DELIVERY_OPTION_NOT_APPLICABLE`.

#### Delivery evidence {#delivery-evidence}

A command carries `deliveredTime` and `deliveryEvidence` once the platform has evidence that the device had it: `DEVICE_ACK` when the device acknowledged on the pull channel, or `DEVICE_RESPONSE` when the device answered, on any channel. The first evidence is kept. There is no `DELIVERED` status: the status keeps its meaning, and the evidence sits beside it. A `SUCCESSFUL` command from a channel with neither acknowledgement nor answer to count has no delivery time, and a command that failed as `NOT_DELIVERED` never has one.

### Who reports the outcome {#who-reports-the-outcome}

A command is normally settled by the device: it reports `SUCCESSFUL` or a device-reported
`FAILED`. An acknowledgement completes a one-way HTTP pull command. Other exceptions include a
Sparkplug write, whose success the platform infers from the node's
reported state, which can mean the value was already there (see [Sparkplug B](./sparkplug.md)),
and a channel that has no device answer to wait for, such as an
[unconfirmed LoRaWAN downlink](../guides/inbound-integrations.md#lorawan-downlink). An unconfirmed
downlink is marked `SUCCESSFUL` once the network server queues it, without evidence that the device
received it. A confirmed downlink is settled from the device's acknowledgement. Every other terminal
state is one the platform writes on its own:

- `TIMEOUT`, `EXPIRED` or `CANCELLED`;
- `FAILED` because the transport cannot carry the command at all;
- `FAILED` because a device's answer arrived and could not be recorded against the command;
- `FAILED` because the platform could not publish the command and stopped retrying;
- `FAILED` because the command was waiting for a maintenance window and its device's profile no
  longer defines it.
- `FAILED` because the last HTTP pull attempt went unacknowledged or the platform refused a repeat one-way acknowledgement after the route closed.

Neither of the second and third is `TIMEOUT`, for the same reason in opposite directions: in one the
device did answer, and in the other it was never sent anything. `TIMEOUT` would send you to
inspect working hardware in both cases.

- **Where the answer was lost**, the command's `error` field says so, and the outcome the device
  reported cannot be recovered. If it matters, ask the device again.
- **Where the command could not be published**, nothing reached the device at all, and you can
  issue the command again once the cause is fixed.

Reporting the result is the device's half of the contract; see
[Responding to a command](../guides/connecting-a-device.md#responding-to-a-command). A command still
in `SENT` when its TTL expires becomes `TIMEOUT`. An unacknowledged HTTP pull command can fail
sooner with `NOT_DELIVERED` after its last attempt. After several minutes without a result, LwM2M
can re-arm the command for the device's next wake, as described in
[When the platform loses track of a command](#stranded-commands).

Every command carries a TTL: one you set with `expiresAt`, or the platform default of seven days.
Set your own if your devices do not report outcomes and a week is longer than the command stays
useful.

A detection rule's send-command action sets the same limit with `expiresAfter` (a duration such as
`15m`, from one minute to seven days). The command's `expiresAt` is the moment the rule fires plus
that duration, so a command sent to a device that is offline lapses to `EXPIRED` after minutes
instead of waiting out the week.

Cancelling a command records `CANCELLED`. Until recently, cancellation and TTL expiry shared the
single value `EXPIRED`, so commands cancelled before that change still read as `EXPIRED`. Both
appear in historical data, and nothing recorded which `EXPIRED` rows came from a cancel, so they
cannot be told apart after the fact.

Each device receives commands on a topic scoped to that device alone, and is authorized for that
topic only. A device cannot observe commands addressed to any other device in its tenant.

### Delivery order {#delivery-order}

DeviceChain usually sends commands for a device in the order it accepted them. Commands can go
out in a different order if an earlier send fails and is retried, if commands are created at the
same time, or if the device starts a new HTTP poll before the previous one finishes. The order can
also change after a command is held, waits for a maintenance window to open, or waits for the
device to wake.

A device that runs several handlers at once can also execute commands out of order, even when
they arrive in order: the .NET SDK's `MaxConcurrentCommands` setting does this, except within a lane.

If order matters, wait for the first command's result before sending the next.

## Maintenance windows {#maintenance-windows}

Some commands interrupt a device (a reboot) or erase its state. A **maintenance window** is a
recurring weekly schedule that says when such a command may *start*. A command that arrives
while the window is closed is accepted and waits for the next opening.

### Impact and windows {#maintenance-window-model}

Each command definition has an `impact`: `NORMAL` (the default: a read or a benign write),
`DISRUPTIVE` (interrupts the device, such as a reboot) or `DESTRUCTIVE` (erases state). Only
`DISRUPTIVE` and `DESTRUCTIVE` commands are held for a window; `NORMAL` commands never are. Impact is
part of the profile's published vocabulary, so it travels with a published version, and a
definition published before the field existed reads as `NORMAL`. The
[LwM2M](./lwm2m.md#named-operations-and-device-information) `lwm2m.reboot` command is created
`DISRUPTIVE`; definitions you have already declared are not changed.

A **maintenance window** is a tenant resource: a token, a name, an IANA time zone such as
`Europe/Berlin` (`Local` and unknown names are refused) and 1 to 56 weekly slots. Each slot is a day
(`MONDAY` to `SUNDAY`), a `start` as a 24-hour wall-clock `HH:MM` in the zone, and a
`durationMinutes` from 1 to 10080. A slot can run past midnight and past the end of the week.

```json
[
  { "day": "SATURDAY", "start": "22:00", "durationMinutes": 240 },
  { "day": "SUNDAY",   "start": "02:00", "durationMinutes": 120 }
]
```

A window is assigned to a **device type**, at most one per type. That is the whole v1 scope: there is
no group, per-device or tenant-default window, no blackout windows or holidays, and no per-window
concurrency limit.

### The hold lives on the command {#maintenance-window-hold}

When a `DISRUPTIVE` or `DESTRUCTIVE` command is enqueued to a device whose type has a window, and
the window is closed, the command is accepted and **waits**. It stays `QUEUED`, with
`dispatchAfter` set to the next opening and `maintenanceWindowToken` naming the window. No new
status was added. If the window is open, the command is sent as usual, but it is still bound to
that opening: if it has not been sent by the time the window closes (its device is offline, for
example), it waits for the next opening instead of going out whenever the device returns. This
applies to a single command, a batch, and the send-command action of a detection rule alike.

The hold is a field on the command row, and the **claim** checks it: a command cannot be claimed for
delivery before its `dispatchAfter`, or once the opening it is bound to has closed. That is
deliberate. Every delivery path ends in a claim, so the
rule is written once and none of them can bypass it: the periodic delivery sweep, the LwM2M wake
drain (a sleeping device that wakes) and the live confirmation all honour it. A gate placed in
front of each path would need every present and future path to remember it.

The window gates the **start** only. A command already claimed inside the window finishes whenever
it finishes. A waiting command counts against the tenant's
[undelivered-command ceiling](#held-command-ceiling) and can be cancelled, including as a whole
batch, like any queued command. A batch record reports `waiting`: how many admitted members were held
for a window when it fired. It is a stored fact, and `null` for older batches.

### Refused rather than doomed {#window-after-expiry}

If the next opening is *after* the command's `expiresAt` (the default expiry is seven days), the
enqueue is refused with the stable code `WINDOW_AFTER_EXPIRY`, instead of accepting a command that
could only expire. In a batch it is a per-device refusal like any other: the whole batch is refused
unless `allowPartial` is set.

### Why weekly slots and a time zone, not cron {#maintenance-window-recurrence}

Operators describe maintenance as "Saturday night, four hours", not as an expression. Weekly slots
in a named zone say that directly, can be validated completely when saved, and can be shown back as
a calendar. Cron would admit schedules (every 7 minutes, the 31st of the month) that are not
maintenance windows and are hard to explain when a command is still waiting.

Daylight saving follows two rules. A start time that does not exist (the spring-forward gap) opens at
the moment the clock jumps. A start time that occurs twice (the fall-back overlap) opens at the
first occurrence. Duration is **elapsed** time, so a four-hour window is four real hours on a
daylight-saving change day.

### Editing and deleting a window {#maintenance-window-editing}

Commands already waiting on a window follow its new schedule within about a minute. A leader-locked
pass in command delivery polls the window's owner for the current schedule. It is a poll, not an
event, so the bound is about 60 seconds, and it still converges when a notification would have been
lost. The counter `devicechain_commanddelivery_command_delivery_window_restamps_total` counts commands whose hold was moved
because the window was edited or deleted, closed again before the device returned, or because their
device type moved to another window or lost its window.

- Deleting a window is refused while any device type uses it. A deleted window admits no
  commands: only a positive answer that the device type has no window releases them. Disabled
  devices and unresolved types stay gated, retaining the deleted window token until resolution.
- If a device is offline through a whole opening, its undelivered command cannot be claimed once
  the window closes, and the same pass moves it to the next opening. If command delivery cannot
  reach the window's owner, waiting commands stay waiting; none is released.
- Waiting commands follow their device **type**, not the window they were stamped with. If a type
  is moved to another window, the same pass moves the commands already waiting onto the new
  window's next opening. If the type's window is removed, they are released and dispatch normally.
  A disabled device's commands stay on the window they were stamped with until the device is
  enabled; the next pass then moves them.
- Only a change to the window releases a waiting command; a change to the profile does not. If the
  device type moves to a profile version that marks the command `NORMAL`, commands already waiting
  keep waiting for the window until it opens, or until you cancel them. Commands enqueued after the
  change follow the new profile version and are not held. If the new profile version no longer
  defines the command at all, the waiting commands are never sent: they end `FAILED` with outcome
  `NOT_DELIVERED`, and their `error` reads "Command no longer defined by this device's profile. It was waiting for a maintenance window and was never sent."
  The counter `devicechain_commanddelivery_command_delivery_window_commands_undefined_total` counts them.
- A release is not a pause. Released commands are sent as soon as delivery reaches them, outside
  any window, so detaching the window from a type with many waiting disruptive commands sends them
  all within about a minute. To stop waiting commands instead, cancel them (or their batch) before
  you detach the window, or move the type to another window.
- If an LwM2M command was claimed inside its window and the window closes before the device can be
  sent it, it is not sent. It goes back to waiting (`PARKED`) for the next opening.

### What is not gated {#maintenance-window-limits}

- A raw `lwm2m.execute`, or any command whose key is not declared `DISRUPTIVE` or `DESTRUCTIVE` in
  the published vocabulary, is not gated. That includes a profile that declares no vocabulary.
- Over-the-air rollouts have their own weekly maintenance window (Preview). Set `window` on the rollout to limit when devices receive update instructions and can start installing.
- If device management is unreachable at enqueue time, the command is **refused**: the gate fails
  closed and never sends a command ungated. If command delivery has no device-management endpoint
  configured, the gate is off and a startup warning says so.

To set one up, see [Maintenance windows](../guides/maintenance-windows.md).

## One command, many devices {#command-batches}

A **command batch** fans one command out to many devices as a single, recorded operation. You
either name the devices explicitly or resolve them from an **entity group**, and every one of them
receives the same command key and the same payload. To issue one, see [Commanding a
fleet](../guides/commanding-a-fleet.md).

Everything above still applies per device. Each command is validated against that device's
capability contract, withheld if the device is away, tracked through the same lifecycle, and bound
by the same TTL. A batch changes nothing about what happens to one command; it changes what the
platform *remembers* about the operation as a whole.

That record is the point. A device the platform refuses gets no command row at all — there is no
state meaning "wanted but not created". Without a batch record, a refusal would leave no trace, and
an operator who fires a fleet push and comes back in the morning would have nothing to read. The
record keeps how many devices the target resolved to, how many were actually enqueued, and which
ones were refused and why.

Three things distinguish a batch from a loop of single commands, and none of them is convenience:

- **A group target is frozen at fire time.** The batch resolves the group's **published**
  membership, never a draft selector, and records the group version it resolved against. Editing
  the group afterwards cannot change what already went out, and an audit can still answer what the
  group *meant* when the batch fired.
- **A partial fan-out is a decision, not a default.** On a real fleet some devices cannot receive
  the command, and the caller must state whether that is acceptable. If it is not, the whole batch
  is refused and **nothing is created**, including the record, because nothing happened. If it is,
  the devices that can receive the command get it and the rest are recorded as refusals.
- **It can be called off as one operation.** Undoing a loop means cancelling each command
  separately, and still knowing every token it was issued under.

The counts on the record — how many devices resolved, how many were accepted — describe **the
moment the batch fired**, not the present. Command rows are not immortal, so a live count could
drift below the creation-time truth with no refusal explaining the gap. Answer present-tense
questions ("of the 5,000 queued, how many have gone out?") by searching the commands the batch
created, not by re-reading the batch.

Refusals are stored two ways, because a large fan-out needs both:

- an individual list, capped so one fleet write cannot store an unbounded blob;
- complete per-code totals that are never truncated.

The totals make the record self-auditing: the devices resolved always equal those accepted plus the
sum of the refusal counts, even when the named sample is short.

### Cancelling a batch stops what has not gone out {#cancelling-a-batch}

Cancelling a batch moves its `QUEUED`, `HELD` and `PARKED` commands to `CANCELLED`. The platform
leaves `SENT` commands in place at that point so it can still record responses.

On the HTTP pull channel, a later pull can cancel a `SENT` command from that batch if the device has yet to
acknowledge it. Wait for the platform to accept the acknowledgement before acting.

When you cancel a **single** command, `QUEUED`, `HELD` and `PARKED` are
cancelled, and a `SENT` command is returned unchanged rather than being driven to `CANCELLED`. See
[Cancel one](../guides/sending-commands.md#cancel-one).

LwM2M devices get one more stop. The LwM2M adapter confirms each command with the platform
immediately before it carries it out. A batch command that was published but had not yet reached
its device when the batch was cancelled is stopped there, and records `CANCELLED`. The batch's
cancel result still counts it as already sent, because that is what it was at the moment of the
cancel.

A batch cancel never refuses. A brake that declined to engage because part of the fleet had already
moved would leave the rest of the fleet commanded, which is the worst available outcome. So it
always engages and reports what it caught. The batch record is stamped with when it was cancelled
and how many commands that call caught. The stamp is first-wins: a second cancel does not overwrite
what the first recorded.

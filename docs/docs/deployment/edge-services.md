---
sidebar_position: 9
title: Running the Edge Services
---

# Running the Edge Services

Three DeviceChain components sit at the edge of the platform, and none of them behaves like the
stateless services around them:

- [Sparkplug-B ingestion](../concepts/sparkplug.md) and [LwM2M ingestion](../concepts/lwm2m.md) are
  **presence-asserting transports**. They are *told* when a device connects and disconnects, rather
  than guessing it from silence.
- The **edge agent** is a separate binary that runs on a box at a site. It buffers locally when the
  link to the cloud is down, and forwards when the link comes back.

All three run as a single instance, and all three hold live state that no database holds. What a
restart costs differs for each. This page covers how many run and why, what a failover loses, what
presence does and does not guarantee, and what to watch.

For what each protocol does or how a device maps onto the platform, start at
[Sparkplug-B](../concepts/sparkplug.md), [LwM2M](../concepts/lwm2m.md) or
[Device Presence](../concepts/device-presence.md) instead.

Both ingest services are **opt-in**. Neither is in the default set of functional areas, so you enable
them deliberately. Each hard-depends on device management, which resolves what they produce.

## Why each runs as one instance {#one-instance-each-and-the-reasons-differ}

Each component runs as one instance for its own reason; this is not one policy applied three times.

| Service | Why exactly one | What a second one would do |
|---|---|---|
| **Sparkplug ingestion** | Each source joins your broker as a Sparkplug **Host Application**. Sources for one tenant can share a broker with distinct `hostId` values. Use just one source per broker if you enable commands. | Publish conflicting host STATE and ingest every message twice. |
| **LwM2M ingestion** | DTLS is a **stateful session over one bound UDP socket**. | A standby that also bound the socket would silently receive — and drop — the share of datagrams sent its way. Traffic disappears rather than failing loudly. |
| **Edge agent** | It owns a local spool directory and one identity on the cloud uplink. | Two on one directory collide on file locks; two sharing an identity kick each other off the uplink in a loop. |

For the two ingest services, the platform enforces this rather than only documenting it:

- **Ownership lease.** A pod needs the 30-second lease to connect Sparkplug sources or accept LwM2M
  registrations. Without credentials, LwM2M binds a socket only for health checks and takes no lease.
- **Bounded overlap.** The window in which two pods serve is bounded by the lease window plus one
  renewal interval (about ten seconds). A leader that has lost the lease evicts itself only when its
  next renewal notices, and then still has to unwind its broker or DTLS state. The overlap is
  bounded, not eliminated.
- **No write fencing.** Nothing fences a stale leader's writes on these two paths. The lease's epoch
  is carried, but no ingest path rejects on it.
- **Chart refusal.** The chart refuses to render either area at more than one replica. The refusal
  is keyed on the area itself, not on its rollout strategy, so overriding `strategy` to
  `RollingUpdate` does not get past it.

A pod that ends *itself* releases the lease on its way out, so the replacement acquires it as soon as
it starts. A pod ends itself when it decides it can no longer serve; on LwM2M ingestion that means a
leadership term it could not build, or a CoAP/DTLS transport that stopped reading. The 30-second wait
applies only after an **abrupt** loss, where nothing had the chance to release: a node failure, a
`SIGKILL`, an out-of-memory kill.

:::warning Neither ingest service gets a pod disruption budget
The chart skips a disruption budget for any single-replica area, because a budget demanding one
available pod would block a node drain outright. Draining the node an edge service is on therefore
**stops that transport** until the pod is rescheduled and takes the lease. Recovery is automatic but
not instant, so prefer a deliberate rollout over draining that node.
:::

## What a failover costs

A restart or a leadership handover is routine on both services, and both come back on their own. They
do not recover the same things.

| | Sparkplug ingestion | LwM2M ingestion |
|---|---|---|
| **Presence** | The new leader asks nodes to re-announce themselves. If it cannot read device state, send the request or finish the probe, a missed disconnect can go undetected until a later check. | The leader restores devices recorded as online that still have a credential binding. Each gets a fresh timer of `maxLifetimeSeconds` plus 30 seconds, so sleeping devices need no probe. |
| **Telemetry during the window** | Lost. A broker does not hold DATA for a host that is not connected. | Datagrams sent during the window are lost; confirmable CoAP messages are retransmitted by the device. |
| **Observed resources** | Not applicable. | **Not re-established. See below.** |
| **Recovery time** | However long the replacement pod needs to schedule and start, plus up to the 30-second lease window. | The same, plus binding the socket. |

:::danger LwM2M observations are lost on failover and nothing re-creates them
A restart, a rollout or a leadership handover loses every LwM2M observation. Presence comes back;
telemetry waits for each device to re-register. With the default lifetime, **a healthy device can
appear online while sending nothing for a day or more**. See
[Lost observations](#lost-observations).
:::

### Lost observations {#lost-observations}

This is the most surprising operational fact on this page.

DeviceChain asks an LwM2M device to **Observe** its resources, so the device pushes readings on its
own. Those observations live only for the life of the process that established them. A restart, a
rollout or a leadership handover **loses every one of them, and nothing re-creates them.**

Telemetry resumes only when the device **re-registers**. An update to the old registration gets
a `4.04` response. The device decides when to register again. With the default lifetime of `86400`
seconds, **a healthy device can appear online in the console while sending nothing for a day or more**.

If you cannot tolerate that, shorten the registration lifetime your devices request, at the cost of
more frequent registration updates. Lowering `maxLifetimeSeconds` does **not** shorten this
blackout. The device never learns of the cap and keeps its own schedule. Keep the cap at least as
high as the longest lifetime your devices request. If a device waits longer than the capped lifetime
plus 30 seconds to update, it can be marked offline even without a handover. See
[LwM2M settings](#lwm2m-settings).

## What presence guarantees

Every device carries a **presence source**, `INFERRED` or `ASSERTED`. The rules around it are
narrower than they look.

**Only the source can give a device back.** A device becomes asserted the first time an authoritative
transport speaks for it. No timeout, no data event and no amount of silence moves it back to inferred.
The one thing that does is a **demotion**: a claim by the *source* that it is no longer speaking for
the device, never a claim about the device itself. See [returning a device to inferred
presence](#demoting-a-device). A device that used to arrive over Sparkplug or LwM2M and now arrives
over plain MQTT keeps its asserted source, and stays exempt from the inactivity sweep.

**Ordering is by a platform-minted session identity, never by anything the device sends.** The
platform stamps each connect/disconnect pair with a session marker it generates. A Sparkplug
birth/death sequence number is read only to match a death to the birth it belongs to. It is never
compared by magnitude, because it wraps. An LwM2M registration id is never used as the session
identity. If a Sparkplug node omits `bdSeq` at birth, a delayed node death from an older session
can disconnect the live session.

Sparkplug and LwM2M use the adapter's clock to generate markers. Native MQTT uses the clock of
the broker node that accepted the connection. Across a
multi-node cluster, a new session's marker is therefore **not** guaranteed to sort above the one
before it: a node whose clock trails its peers mints a lower one. The platform reconciles that case
rather than assuming it away. A device found live on a session that sorts below its stored one is
re-filed onto the session it is actually on, so its later disconnect is still recognised.

**A device cannot assert its own presence.** A connect/disconnect event submitted through the
ordinary device-facing payload path is rejected outright, not merely ignored. Only the transports
themselves produce them. An asserted device is exempt from the inactivity sweep, so a device able to
declare itself connected could pin itself online permanently.

**The inferred timeout is ten minutes and is not adjustable.** Devices without an asserting transport
are swept offline after ten minutes of silence, re-checked every minute. There is no per-device
override and no setting for it today. It is also the timeout a demoted device comes back under, which
is most of the point of demoting one.

## Devices stuck online {#a-device-that-reads-online-and-is-not}

Understand this failure mode before you rely on presence for anything that pages a human.

**The inactivity sweep skips asserted devices.** On these transports, silence alone cannot tell you
whether a device has gone offline. Each transport checks for a lost connection in its own way.
You can adjust the timing for each:

1. **A new signal from the device's own transport, or a question it fails to answer.** Devices
   asserted by DeviceChain's own MQTT broker get one without the device doing anything: a repair pass
   periodically compares the broker's live connection list with what the platform believes, and
   corrects the difference. See [Device Presence](../concepts/device-presence.md). Sparkplug devices
   get one too: a connected host periodically asks every node with an asserted device that has gone
   quiet to re-announce itself, and marks a device that does not answer offline. LwM2M devices are
   marked offline if they fail to refresh before the registration lifetime plus 30 seconds of grace expires.
2. **A [demotion](#demoting-a-device).** This is the answer when the first will never arrive, because
   the source that would have to produce it is gone. It works on all three asserting transports.

How the platform detects a device that goes offline without warning:

- **A lost Sparkplug death certificate.** If the broker never delivers the node's DEATH, the device
  stays online until the next liveness probe. A probe runs when the host connects to the broker, and
  then every `presence.probeSeconds` (thirty minutes by default) for as long as the session lasts. Each
  periodic probe asks the node of every asserted device that has produced nothing within the last
  interval to rebirth, waits `presence.probeWindowSeconds` (ten seconds by default), and marks a
  device that still produced nothing offline. A message counts for both the device and its node.
  A recently active device skips the timeout check, but a silent sibling can still trigger a
  rebirth of the whole node.
  A silent death is therefore noticed within about two intervals (about an hour at the default), on
  evidence (asked, no answer) rather than on silence. Watch
  `presence_probes_total{trigger="periodic"}`: on a connected host it must rise; flat means the probe
  is not running.

  **The probe has a cost on a quiet fleet.** Sparkplug reports by exception, so a healthy device can
  legitimately say nothing for hours. Its node is then rebirthed every other interval: the node
  re-sends every metric value it has, for itself and all its devices, which is stored as readings
  (births are not charged against the tenant's ingest limit), and each device records a fresh connect.
  The nodes are not all asked at once: the interval is cut into slots at least two answer windows
  long, and each node is always asked in the same slot, picked from its group and node id, so the
  rebirths of a quiet fleet arrive spread across the interval. Each slot still waits its own full
  window for its own nodes before the next slot starts. If the cost is still too much for your fleet,
  raise `presence.probeSeconds`; the detection bound grows with it. A node that takes longer than the
  answer window to re-announce a device has that device marked offline until its birth arrives, and
  it comes back online on its own when it does; raise `presence.probeWindowSeconds` for large nodes
  on slow links.
- **A node re-announcing itself.** When a new session replaces an online one, the Host sends a
  disconnect for each child of the old session. Each child comes back online when it re-announces itself.
- **A long LwM2M registration.** The server caps the requested lifetime at `maxLifetimeSeconds`
  and allows 30 more seconds for renewal. Each handover restarts the timer for restored devices
  at the full maximum plus 30 seconds. That gives a missing device **a day and 30 seconds** by
  default, or an hour and 30 seconds if you set the maximum to 3600. Keep the maximum at least
  as high as the longest lifetime your fleet requests.
- **A removed asserting transport.** Decommission the Sparkplug source or the LwM2M credential a
  device arrived on, and nothing will ever produce another signal for it, and no probe runs for a
  source that is no longer configured. It is stranded at its last asserted state until someone
  [releases it](#demoting-a-device). That is what the operation is for, since a source that is gone
  will not tell the platform anything more.

The three settings are `brokerPresence.reconcileSeconds` for the platform broker,
`presence.probeSeconds` for Sparkplug, and `maxLifetimeSeconds` for LwM2M. The first defaults to five
minutes, the second to thirty, because asking a Sparkplug node costs a full rebirth; the third to a
day, plus 30 seconds of grace. If you rely on online status, pair
the connectivity signal with a timeout-based [absence rule](../concepts/event-processing.md), which
fires on silence regardless of what presence says.

### Returning a device to inferred presence {#demoting-a-device}

A **demotion** is the only transition from `ASSERTED` back to `INFERRED`. It is a claim by the
source, not about the device: the source is releasing custody. It asserts nothing about connectivity.
Whether the device reads online, when it last connected, when it last disconnected and when it last
reported are all left exactly as they were.

What changes is who may correct them. An asserted device suppresses both of the platform's repair
mechanisms. Releasing it hands the device back to them, which repairs both directions of the freeze
at once:

- **Frozen online.** The device becomes visible to the inactivity sweep again, and is marked offline
  ten minutes after its real last activity.
- **Frozen offline.** The device stops having its commands withheld. The hold is keyed on a device
  being asserted *and* not active, so an inferred device is dispatched to. The periodic pass that
  re-checks the withheld set releases the backlog within a couple of minutes, and the device reads
  online again on its next reading. Fix this direction promptly: held commands count against a
  [per-tenant ceiling](../concepts/commands.md#held-command-ceiling), so devices wedged offline by a
  departed source can eventually refuse enqueues for the healthy devices beside them.

A demotion happens in one of two ways: a source releases its own devices, or an operator releases them
by hand.

#### Automatic release when a source is switched off {#a-source-releases-its-own-devices-when-it-is-switched-off}

Broker-asserted MQTT presence depends on a *presence tap*: a connection `event-sources` makes to the
broker's system account to hear its connect and disconnect notices. When the tap declines to start
for one of these reasons, `event-sources` walks the devices it still has asserted and releases them:

- it was **deliberately disabled**;
- the **NATS system-account credential is missing**;
- **the tap cannot connect to the broker's system account**.

These are three of the six reasons the tap can fail to start, and the line is deliberate. The first
two are configuration. Every replica of the instance reads the same values and reaches the same
conclusion, so the release is the instance speaking rather than one replica guessing.

The tap waits up to thirty seconds to connect to the NATS system account. A closed connection can
fail sooner, for example if the broker rejects the credential. **MQTT devices can still be connected
when the tap releases them.**

It is also the only one of the three whose truth can change while the pod runs, so it is the only one
that keeps asking. Every release pass re-dials the system account first, the first pass included.
**If the system-account connection succeeds, this pass releases nothing**: the service exits and the pod restarts. The
replacement dials the broker normally and runs its tap. A returning broker therefore shows up as a pod
restart, not as a fleet of released devices. Without that re-check, the release would continue: the
pass walks whatever is asserted *now* on the reconcile interval. With peers still asserting, the two
would take turns on every row indefinitely, and in the gap between them the inactivity sweep would
mark connected-but-quiet devices offline.

These do **not** release:

- a failed subscription on a connection that did reach the broker. That is this replica's own bad
  luck; its peers may be reading advisories perfectly well.
- the two reasons that mean this instance has no tap to run at all: no source pointed at the platform
  broker, and no service-to-service configuration.

All six reasons set `presence_tap_off{reason}` regardless, which is how you tell which one you have.

Once the tap is running, a connection the broker closes for good is a reason to restart, not to turn
the tap off. If the broker stops accepting the system-account credential, every `event-sources` pod
fails its liveness check at about the same time and Kubernetes restarts them. HTTP ingest is
unavailable while they restart, and MQTT telemetry waits in the broker. Each restarted pod dials with
its mounted credential. If the broker still refuses it, the tap turns off with reason
`broker_unreachable` and the release above applies.

Know three properties of the automatic release before relying on it:

- **Each replica waits a random delay of less than 30 seconds before its first pass.** A missing
  credential or an unreachable system account adds two minutes because the broker and its credential
  may still be coming up. Only the random delay applies to `enabled: false`. The tap **re-checks** an
  unreachable system account (see above). A change to the configured credential rolls the pod.
- **It needs a gateway source and service-to-service configuration of its own**: something to emit
  under, and a way to enumerate tenants and read the projection. Without them it does not run at all.
  It logs that it did not, and points at the manual release, which is then the only way.
- **Each replica can release up to 25 devices a second.** Released devices leave the set, so an interrupted
  pass can pick up where it left off. `presence_still_asserted` shows the count at the start of the
  last complete pass. Check the next pass to see it fall.

Nothing releases Sparkplug or LwM2M devices automatically. Those sources go away because an operator
removed them, not because a flag changed, so an operator releases them.

#### Manual release {#an-operator-releases-them-by-hand}

`dcctl presence demote` walks one source's asserted devices in a tenant and releases each:

```bash
dcctl presence demote --tenant acme --source sparkplug:plant-a \
  --email ops@acme.example --password "$DC_PASSWORD" \
  --reason "plant-a gateway decommissioned"
```

| Flag | |
|---|---|
| `--tenant` | Required. A demotion acts on one tenant. |
| `--email` / `--password` | Required. To release devices, sign in as a tenant member with `state:demote` or as a superuser. |
| `--server` | The instance host for API calls, `localhost` by default. Add `--tls` for HTTPS. |
| `--source` | Required, and never inferred — the blast radius is an entire event source. Pass it exactly as the device's state reports it: the source's own configured id for MQTT and HTTP (`mqtt1`, `http1`), `sparkplug:{hostId}` for Sparkplug, `lwm2m` for LwM2M. |
| `--device` | Repeatable. Narrows to named devices *within* the source; omit it to release the whole source. |
| `--reason` | Required. Recorded with every event the run emits — the only record of a fleet-wide presence write. |
| `--page` | Devices per call, `200` by default. |
| `--dry-run` | Counts matching devices and shows up to 20 tokens without releasing anything. A live run skips devices whose presence time is missing or hasn't passed yet. |
| `--yes` | Skips the confirmation prompt a real run asks for. Without a terminal to confirm on, a real run is refused unless you pass it. |

An empty first page **returns success with a warning**. Check the spelling of `--source` before
assuming the job is done. An unused source also matches nothing.

The same operation is available on the API as `device-state`'s `demoteAssertedPresence` mutation. It
requires the `state:demote` permission. That permission is a write, and is not part of the read-only
baseline every member receives. The seeded `tenant-admin` role holds every tenant permission, so it
includes this one; give it explicitly to any other role that needs it.

#### Release metering {#a-release-is-metered-like-any-other-presence-event}

Automatic releases share the per-tenant [ingest ceiling](../concepts/governance.md) with connects
and disconnects. A refused release increments `presence_events_refused_total` and leaves the device
asserted for the next pass. Manual demotion writes directly to the inbound stream and bypasses this
check.

## Tenancy on both transports

**Tenancy is fixed by the connection on both transports, and is never read from device-supplied
content.** This is the strongest property in this part of the platform.

- **Sparkplug.** Every message is attributed to the tenant configured for the **broker connection it
  arrived on**. The Sparkplug group id in the topic is a customer's own label, not globally unique and
  settable by any publisher, so it never names a tenant. The configuration refuses two tenants on one
  broker endpoint, because the group id would then be the only thing separating them.
- **LwM2M.** The service identifies each device and its tenant by the **authenticated DTLS PSK
  identity or client certificate fingerprint**. The endpoint name the device asserts in its own registration payload
  is never used for identity. An unprovisioned identity fails the handshake, and the refusal does not
  echo the identity back, so a probe cannot enumerate valid credentials by comparing error responses.

:::caution On Sparkplug, device authentication is broker-level
Under `deviceAuthMode: required`, both transports are trusted for device identity without a second
per-event credential. Each LwM2M device uses its own PSK identity or client certificate. On Sparkplug
it comes from the topic, so required device authentication does *not* stop one publisher sending as
another device **within the same tenant**. See [Device authentication on
Sparkplug](#device-authentication-on-sparkplug).
:::

### Device authentication on Sparkplug {#device-authentication-on-sparkplug}

Both transports mark their traffic as authenticated by the transport. That is what lets the platform
trust a device identity under `deviceAuthMode: required` without a second per-event credential. On
LwM2M, each device authenticates with its PSK identity or client certificate.

On Sparkplug the identity is derived from the topic, so the authentication is only as fine-grained
as **the broker connection**. Turning on required device authentication does *not* stop one publisher
on a tenant's broker sending under a different device's identity within that same tenant.
Cross-tenant is closed on both paths: a publisher can never reach another tenant. If intra-tenant
device identity matters to you, enforce it with per-client credentials and topic permissions **on your
own broker**, which is where that boundary actually lives.

### Device identifiers on edge transports {#device-identifiers}

:::danger Don't confuse the device token with the external id you configured for LwM2M
Every device on an edge transport carries three identifiers with three different jobs, and the
failures from confusing them are silent or misdirected. An auto-provisioned device arrives with **no
name**, and the console cannot search for it by external id. Read this section before
provisioning.
:::

Two of the identifiers look like names and the third is generated, which is why they are easy to
confuse.

| Identifier | Its job | Sparkplug | LwM2M |
|---|---|---|---|
| **1. Tenancy anchor** | Decides which tenant the data belongs to. Never anything in the message; covered above. | The **broker connection**. | The **authenticated PSK identity or client certificate fingerprint**. |
| **2. Device-resolution key** | Decides *which device*. This is the device's **external id**, and the device does not choose it. | The topic's `group/node[/device]` string, e.g. `plant-a/line-3/press-1`. | The external id you wrote **beside the PSK identity or certificate fingerprint in the service configuration** — not the endpoint name (`ep`) the device sends. |
| **3. Device token** | What the console, the API and every event actually use. The platform reuses the existing device's token if it finds the external id. It **generates** a token on auto-provisioning. | `sp-…`, e.g. `sp-plant-a-line-3-press-1-9f2c1a8b4d3e`. | `lw-…`. |

On LwM2M, `ep` is logged and otherwise ignored. A device whose firmware sends `ep=urn:imei:35…` will
never be matched by it, and nothing will say so.

The token is generated because the external id routinely contains `/`, `.`, spaces or non-ASCII, none
of which a token may hold. So `plant-a/line-3/press-1` becomes something like
`sp-plant-a-line-3-press-1-9f2c1a8b4d3e`. The suffix disambiguates two external ids that would
otherwise reduce to the same string.

The practical consequence is worse than it sounds: an auto-provisioned device arrives with **no name
at all**. The registration carries only the token, the external id and the device type. The console's
device list therefore shows only the generated `sp-…` / `lw-…` token in the Name column. There is
nothing there to recognise it by.

You also cannot search for it by external id. The console's device list has a search box that matches
the name or the ID (the token). There is no external-id column. Only users with unrestricted scope
see Provisioning. The API's device search can filter by name or token, device type,
provisioning profile or an exact alias, but it has no search on an external id. To find the device:

- **In the console**, search for part of its token. The generated token embeds the external id in a
  simplified form (`plant-a/line-3/press-1` → `sp-plant-a-line-3-press-1-…`), so a search for
  `plant-a-line-3-press-1` finds it.
- **Over the API**, use `devicesByExternalId`, which takes exact external ids and returns the
  devices. It is an exact-match lookup, not a search: no prefixes, no substrings. Nothing in the
  console calls it, so this is an API-only route.

When a device does not appear at all, check identifier 2 before you suspect the transport. On LwM2M in
particular, a wrong PSK identity fails at the DTLS handshake, before registration, and the refusal
deliberately tells you nothing.

## LwM2M operations {#lwm2m-what-an-operator-must-know}

DeviceChain requests **SenML-JSON** by default. It takes named, finite numeric readings from a
valid pack and skips other records. A client can register and accept commands even if it refuses
the Observe request.

### Telemetry formats (Preview) {#telemetry-formats-preview}

Add `"previewTelemetryFormat"` with one of the values below to the device's PSK or certificate
entry in the [identities file](#lwm2m-identities). Omit the field to keep the default decoder.

On an existing instance, first upgrade every `lwm2m-ingest` replica to v2.3 or later with the field
omitted: an older pod can restart with the new configuration and refuse the field. Then supply the
complete file with the field added in a second upgrade, for example
`dcctl upgrade local acme --lwm2m-identities identities.json`. To go back to an older release,
remove the field and apply the file again first. After a restart the device must register again.

- `senml-cbor` requests SenML-CBOR (112) on registration and reconnect.
- `senml-json` requests SenML-JSON (110) with the same Preview limits as CBOR.
- Both require SenML base version 10 (omit `bver` or set it to 10). Use integers or floating-point
  numbers. The decoder cannot read CBOR decimal fractions (tag 4). A malformed pack loses all its
  readings and increments `notify_decode_failures_total` once. A different Content-Format is
  skipped and increments `notify_unknown_content_format_total`.

Every Preview setting limits each CoAP body on that identity's sessions to 64 KiB, including
registration and notifications. The transport drops oversized blocks, so a sender may see a timeout.

### LwM2M 1.0-only clients {#lwm2m-10-only-clients}

For a temperature sensor that supports OMA TLV, set `"previewTelemetryFormat": "tlv"`.
DeviceChain requests TLV (11542) for Temperature instances on registration and reconnect.
It reads Sensor Value (5700) as a float at receipt time. Other instances still request
SenML-JSON. The TLV option also accepts SenML-JSON on either observation. Check for an initial
reading and a changed value under `/3303/{instance}/5700`.

A refused Observe (for example, `4.06 Not Acceptable`), a failed exchange or a one-shot answer
increments `observe_establish_refused_total`. A refusal can leave the device with no notifications.

### Observation limits {#observation-limits}

**Observations are bounded, and the bounds are not configurable.** DeviceChain establishes one
observation per object *instance*, only for objects inside a fixed IPSO range, and at most **32 per
registration**. The object allowlist is a **fixed property of the build; no setting adds to it.** If
your fleet reports a resource outside that range, that resource will not be observed and no
configuration will change it. Watch `observation_overflow_total` for devices exceeding the
per-registration cap.

### Session reaping {#session-reaping}

**Sessions are not reaped by default.** `idleTimeoutSeconds` defaults to `0`, meaning never, which is
correct for always-connected devices. For a **queue-mode** fleet, set it comfortably above the
expected wake interval. Too low, and a sleeper's session keys are evicted out from under it, forcing
the full re-handshake that DTLS Connection ID exists to avoid.

### Giving `dcctl` LwM2M identities {#lwm2m-identities}

A DTLS-PSK credential is a pair: the identity a device presents and the pre-shared key that proves it. `dcctl` takes the pairs from a JSON file, each bound to a tenant and an external id:

```json
[
  {
    "identity": "opaque-handle-1",
    "psk": "<base64 key, at least 16 bytes>",
    "tenant": "acme",
    "externalId": "plant-a/sensor-1",
    "deviceTypeToken": "sensor",
    "autoRegister": true
  }
]
```

```bash
dcctl bootstrap local acme --lwm2m-identities identities.json
dcctl upgrade   local acme --lwm2m-identities identities.json
```

A bootstrap with the file also enables `lwm2m-ingest`; an upgrade needs the area already enabled. The file is checked before anything touches the cluster (a short key, a missing tenant or external id, an `autoRegister` without a device type, a repeated identity).

**Where the keys live.** They are never a Helm value, so they are not in the release record that `helm get values` prints, and a rotated key does not linger in an old revision. `dcctl` writes the Secret `dci-<instance>-lwm2m-identities` itself, before the release and outside its manifest, and the pod projects each key as an environment variable that the identity's `pskEnv` names. The release carries only the Secret's name and a stamp, derived from the Secret's version, that rolls the pod when a key changes.

The identities are **kept by every later `dcctl upgrade`**, which reads nothing secret out of the release. A run given the file again replaces them: it rewrites the Secret in place (a rotation) and rolls the pod. Removing them is explicit: `dcctl upgrade ... --withdraw-lwm2m-identities` removes the identities and the Secret. A `dcctl bootstrap` re-run over an instance that has identities, given none, is refused unless it says `--withdraw-lwm2m-identities`, because a bootstrap composes the instance from its flags and would otherwise delete every device's key. A Secret of that name that `dcctl` did not write is never touched. The Secret changes in two steps around the release. Before it, `dcctl` only adds or updates keys, so every key the new release names exists and the pods still running keep every key they were started with. A rotation to fewer identities, or a withdrawal, therefore leaves the old keys (or the whole Secret) in place while the release runs. Only after the release succeeds does `dcctl` remove the keys it no longer uses, or delete the Secret on a withdrawal. If the release fails, the old keys are still there and running the same command again finishes the job. If the release succeeds but that last step fails, `dcctl` warns, names the command that finishes it, and exits normally; running the same command again also finishes it.

:::warning Instances provisioned before the keys left the release
An instance built by an earlier `dcctl` holds its keys in the Helm release values and in a Secret the chart rendered, `dci-<instance>-lwm2m-psk`. Its first `dcctl upgrade` with this version moves them: it copies the keys into the new Secret **before** the release changes, then upgrades, and Helm removes the old Secret because it is no longer in the manifest. The new pods start on the new Secret, which already exists. The pods still running hold their keys in their environment, but only until a container restarts, so run the upgrade when a restart of lwm2m-ingest is acceptable.

Helm keeps up to ten earlier revisions of the release, and those revisions still hold the old values; `dcctl` does not rewrite Helm's history. If it matters that those keys are retired, rotate them after the upgrade by running `dcctl upgrade ... --lwm2m-identities` with a file of new keys (and reprovision the devices), and restrict who can read Secrets in the `default` namespace until the old revisions have aged out. A `helm rollback` to a revision from before the move brings the old keys back, because it re-renders the old Secret with that revision's keys, so rotate after any such rollback too.
:::

### LwM2M devices with a client certificate (Preview) {#lwm2m-certificates}

An LwM2M device can authenticate with its [device certificate](../concepts/device-certificates.md) instead of a pre-shared key, on the same port. Two settings turn it on:

1. **The service's own certificate.** Create a `kubernetes.io/tls` Secret in the instance's namespace (`dci-<instance>`) that holds a certificate the devices trust. Its key must be an **ECDSA** key, because the cipher suites LwM2M devices use accept no other. Name the Secret in the [tuning overlay](./tuning-an-instance.md). A renewed Secret is picked up without a restart.

   ```yaml
   functionalAreas:
     lwm2m-ingest:
       serverCertificateSecret: lwm2m-tls
   ```

2. **The devices.** In the identities file, give an entry `certificateSha256` in place of `psk`. `identity` is then only a name of your own; the device never sends it.

   ```json
   [
     {
       "identity": "sensor-2-cert",
       "certificateSha256": "<SHA-256 of the client certificate, 64 lower-case hex digits>",
       "tenant": "acme",
       "externalId": "plant-a/sensor-2"
     }
   ]
   ```

   ```bash
   openssl x509 -in device.crt -outform DER | sha256sum
   ```

The entry says which device a certificate belongs to. The certificate must **also** be registered to that device in DeviceChain, under an enabled trust anchor. That is checked when the device registers and at each registration Update:

- A certificate that is not in the file, or a client without its private key, fails the handshake.
- A certificate that is not registered to the device, is revoked or has a disabled trust anchor is refused with `4.03`. If it was already connected, its registration ends at its next Update. Until then the device can still report.
- If the certificate cannot be checked, a new registration is told to retry (`5.03`) and an existing one continues.

Limits:

- **Upgrading an instance from an earlier version:** finish the upgrade to v2.1 first, then add certificate entries in a second `dcctl upgrade`. An LwM2M pod of the earlier version that restarts on a configuration with `certificateSha256` refuses it and does not start.
- A device does not enrol or renew over LwM2M, and `autoRegister` does not apply. After a renewal, add the new certificate to the file and run the upgrade again. Two entries can name the same device while it changes over.
- A certificate entry without a server certificate stops the service from starting, and the log names the missing setting.

### Exposing the LwM2M port {#exposing-the-lwm2m-port}

:::danger Nothing exposes the LwM2M port outside the cluster
The device-facing CoAP/DTLS port is **UDP 5684**, and **neither the chart nor the infrastructure
modules expose it beyond the cluster.** As installed, a real LwM2M fleet cannot reach the service.
You must provide the UDP path yourself.
:::

Every service is cluster-internal, no session affinity is configured anywhere, and the shipped
ingress controller handles HTTP only.

External exposure is explicitly an operator decision, and there is **no shipped implementation of
it**. Provide the UDP path yourself (a `LoadBalancer` or `NodePort` service, or an external UDP
proxy). It must be a path that keeps every datagram of a session going to the one serving pod.

### LwM2M settings {#lwm2m-settings}

| Setting | Default | What it does |
|---|---|---|
| `listen.port` | `5684` | The UDP port the CoAP/DTLS server binds. Leave it at `5684`: the chart's UDP port and Service do not follow a change, so handshakes would vanish silently, and `--values` refuses it. |
| `security.connectionIdLength` | `8` | DTLS Connection ID length in bytes. **Keep this non-zero** for cellular or roaming fleets — it is what lets a session survive an address change. `0` disables it, forcing a re-handshake on every rebind. |
| `security.idleTimeoutSeconds` | `0` | Reap a session with no traffic after this long. `0` never reaps. Set it above the wake interval for a queue-mode fleet. |
| `security.handshakeTimeoutSeconds` | `10` | Bounds one DTLS handshake, so a stalled one cannot pin resources. |
| `security.maxSessions` | `100000` | Ceiling on the live session table. A handshake past the ceiling is refused and counted, never silently admitted. |
| `maxLifetimeSeconds` | `86400` | Caps the requested lifetime (minimum setting: 60 seconds). **Each handover restarts the full timer for restored devices.** Allow 30 seconds of grace in both cases. Keep the cap at least as high as the longest lifetime your devices request. |
| `ingestRateLimit.readingsPerSecond` | `1000` | Per-tenant sustained ingest ceiling, counted in readings (decoded samples), and in Notify messages before decode. Unset or zero falls back to this default, never to unlimited; a negative value is refused at startup. |
| `ingestRateLimit.burst` | `2000` | Burst allowance for the above. |
| `downlink.timeoutSeconds` | `10` | Bounds one command exchange to a device. On expiry the command is reported failed rather than left hanging. Raise it for slow cellular sleepers. |
| `downlink.concurrency` | `16` | Cross-device command parallelism. The LwM2M adapter handles one command at a time per device. |

## Sparkplug operations {#sparkplug-what-an-operator-must-know}

**Each source is an independent outbound connection.** A source names one broker, one tenant, and the
groups to subscribe to. An unreachable broker is retried on its own backing-off loop. It degrades
**that one source**, not the pod and not any other tenant's source. Watch `connect_failures_total`
rather than pod health for this.

**One refused group stops that whole source until the broker's ACL is fixed.** A source announces a
single online/offline state for all of its groups, so it cannot be online for some and offline for
others. The broker may accept the connection but refuse the subscription to one group, most often
because the source's credential may not read it. The source then:

1. does not announce itself online;
2. ingests none of its groups;
3. disconnects, and retries on the same backing-off loop, up to 30 seconds apart.

Announcing online with a group missing would be worse. That group's edge nodes would flush their
buffered data into a subscription that does not exist, and the source would then mark their devices
disconnected for staying silent. Before it disconnects, the source publishes its offline state itself,
because a clean disconnect does not trigger its Last Will. An online announcement the broker stored
but never acknowledged is therefore replaced rather than left standing. Watch
**`subscribe_failures_total`**: any increase means a source is down, and the log line names the group
that was refused.

**The Host retries recoverable registration errors.** If the device type is missing or the service is unavailable, it requests a rebirth with `NCMD` `Node Control/Rebirth`. It tracks up to 1,024 nodes per source. **Check the error log** for permanent refusals or nodes over the limit. Fix the cause and trigger a fresh birth for those nodes. Watch **`birth_recovery_pending`**. Create any missing device type named in the log. A node leaves the count when its registrations succeed or it goes offline.

**The platform handles reconnection, not the MQTT client library.** Every reconnection opens a
genuinely fresh session with a fresh timestamp. Sparkplug requires the host's birth and its death
certificate to carry the same timestamp, so an edge node can reject a delayed death from a previous
session. This is also why every replica shares one client id: the broker's own duplicate-id takeover
is what evicts a zombie host.

:::caution The Sparkplug path does not bound the message rate or a message's total size
Sparkplug charges each DATA message's readings against the tenant's ingest ceiling, and drops what is
over it. It does not meter the message rate, births or deaths, and a message's total size is bounded
only by the broker. See [What Sparkplug ingest bounds](#unbounded-sparkplug-ingest).
:::

### Giving `dcctl` a Sparkplug source {#sparkplug-sources}

A Sparkplug source is wiring and a credential, so a `--values` overlay refuses it. Give it to `dcctl` as a file instead, on `bootstrap` (which also enables the `sparkplug-ingest` area) or on `upgrade` (the area must already run; `dcctl enable-area` turns it on):

```yaml
# sources.yaml
- tenant: acme
  hostId: devicechain
  broker:
    url: ssl://broker.acme.example:8883
    username: devicechain
    password: the-broker-password      # or passwordFile: /path/to/file
  groups: [plant-a]
  autoRegister: true
  deviceTypeToken: sparkplug-pump      # create it before the source connects, or see the note below
  commands:
    enabled: true
    hostRole: primary
    writableMetrics: ["Outputs/*"]
```

```bash
dcctl bootstrap local acme --enable-area sparkplug-ingest --sparkplug-source sources.yaml
dcctl upgrade   local acme --sparkplug-source sources.yaml
```

The file is checked before anything touches the cluster (a missing tenant, a broker URL with no host, an `autoRegister` without a device type, two tenants on one broker, an unknown key).

**Where the password lives.** It is never a Helm value, so it is not in the release record that `helm get values` prints, and a rotated password does not linger in an old revision. `dcctl` writes the Secret `dci-<instance>-sparkplug-broker` itself, before the release and outside its manifest, and the pod projects it as an environment variable that the source's `passwordEnv` names. The release carries only the Secret's name and a stamp, salted per instance and derived from the Secret's version rather than its content, that rolls the pod when the password changes. `dcctl` prints neither the password nor the file's contents. To keep the password out of the file you give `dcctl`, use `passwordFile: /path` (read once), or manage the Secret yourself and write `passwordSecretRef: {name: my-secret, key: password}` in the broker block; `dcctl` then neither reads nor writes it.

The sources are **kept by every later `dcctl upgrade`** (the upgrade reads nothing secret out of the release), and a run given the file again replaces them; a rotated password replaces the Secret in place and rolls the pod. Removing them is explicit: `dcctl upgrade ... --withdraw-sparkplug-sources` removes the sources and the Secret. A `dcctl bootstrap` re-run over an instance that has sources, and is given none, is refused until you pass `--sparkplug-source` or `--withdraw-sparkplug-sources`. The keys are those of the chart's `sources` list, described below. The Secret changes in two steps around the release. Before it, `dcctl` only adds or updates passwords, so every password the new release names exists and the pods still running keep every password they were started with. A source that no longer has a password, or a withdrawal, therefore leaves the old password (or the whole Secret) in place while the release runs. Only after the release succeeds does `dcctl` remove the passwords it no longer uses, or delete the Secret on a withdrawal. If the release fails, the old passwords are still there and running the same command again finishes the job. If the release succeeds but that last step fails, `dcctl` warns, names the command that finishes it, and exits normally; running the same command again also finishes it.

:::note A device type that does not exist yet
A node is registered under the source's `deviceTypeToken`. If the type is created after the source connects, the platform asks the nodes it could not register to rebirth until they register; see [a node born before its device type exists](../concepts/sparkplug.md#birth-recovery).
:::

### Sparkplug commands {#sparkplug-commands}

The command downlink described in [Sparkplug commands](../concepts/sparkplug.md#commands) is **opt-in and off by default**. It is configured per source: in the `commands` block of the file you give `dcctl` ([above](#sparkplug-sources)), or, if you manage the Helm release yourself, in the chart's values for `functionalAreas.sparkplug-ingest.config.sources`, as here.

```yaml
functionalAreas:
  sparkplug-ingest:
    config:
      sources:
        - tenant: acme
          hostId: devicechain
          broker:
            url: ssl://broker.acme.example:8883
            username: devicechain
            passwordEnv: SPARKPLUG_ACME_PW
          groups: [plant-a]
          commands:
            enabled: true
            hostRole: primary            # required: primary or secondary
            writableMetrics:             # empty (the default) allows no writes
              - "Outputs/*"
            allowReboot: false
```

| Setting | Default | Meaning |
| --- | --- | --- |
| `enabled` | `false` | Turns the downlink on for this source |
| `hostRole` | none, required | `primary` or `secondary`; see [primary and secondary host](../concepts/sparkplug.md#primary-and-secondary-host) |
| `writableMetrics` | empty | Metrics `sparkplug.write` may target: exact names, or a prefix ending in `/*`. Empty allows **no** writes. `bdSeq` and the `Node Control/` and `Device Control/` metrics cannot be listed |
| `allowReboot` | `false` | Lets `sparkplug.reboot` reach this source's nodes |
| `confirmWindowSeconds` | `120` | How long a write is awaited for a report (5 to 900). Raise it for nodes on slow links |
| `rebootWindowSeconds` | `600` | How long a reboot is awaited for the node's new birth, and the least time between two reboots of one node (30 to 3600) |
| `clockSkewSeconds` | `30` | How far before the publish a node's own timestamp may be and still count (1 to 300 seconds). Zero selects the default of 30. |
| `publishPerSecond`, `burst` | `50`, `200` | Sustained rate per source and maximum burst. By default a source can send 200 commands at once, then replenishes its allowance at 50 per second. |

Rules the service enforces at start, so a mistake stops it with a message rather than sending something unintended:

- **One source per broker.** A source with commands enabled must be the only Sparkplug source for its broker endpoint, so a node can never be commanded twice. Merge the groups into one source.
- **`hostRole` is required** when commands are enabled.
- **`command-delivery` must be deployed.** The chart sets command-delivery's `sparkplugCommands` setting itself, from the sources, and refuses to render when a source enables commands and `command-delivery` is not enabled, or when the in-cluster `command-delivery` address is blank. That setting cannot be set by hand.

After a rolling restart with the setting applied, declare the commands on the device profile (the console's **Add Sparkplug standard commands**) and publish it. Commands that reach a source that does not enable them fail at once as not delivered.

#### The broker ACL {#sparkplug-commands-acl}

The source's credential needs permission to **publish** commands, in addition to the read access and the `STATE` publish it already needs. For Mosquitto, in the ACL file, for the source's `username` and its groups:

```
user devicechain
topic read spBv1.0/plant-a/#
topic write spBv1.0/STATE/devicechain
topic write spBv1.0/plant-a/NCMD/+
topic write spBv1.0/plant-a/DCMD/+/+
```

Other brokers use their own syntax for the same rule: publish on `spBv1.0/<group>/NCMD/<node>` and `spBv1.0/<group>/DCMD/<node>/<device>`. A broker that silently discards a refused publish leaves commands at `TIMEOUT`; one that disconnects the client on a refused publish opens the circuit breaker, which raises `SparkplugCommandBreakerOpen`. If every command ends unconfirmed, `SparkplugCommandsUnconfirmed` fires, and the credential's publish permission is the first thing to check.

### What Sparkplug ingest bounds {#unbounded-sparkplug-ingest}

**Readings are charged against the tenant's ingest ceiling.** Every numeric metric in an NDATA or
DDATA message is one reading, charged against the same per-tenant ceiling, counted in readings, that
every other device transport uses (see [what the default allows](../concepts/governance.md#ingest-default)).
It is charged once per message, before the message is stored, and an in-handler retry is not charged
again. Readings over the ceiling are dropped and counted in `ingest_samples_shed_total`. A
clean-session Host gets no broker redelivery, so a dropped reading is lost, as a reading over its
ceiling is on every transport.

| Setting | Default | What it does |
|---|---|---|
| `ingestRateLimit.readingsPerSecond` | `1000` | Per-tenant sustained ingest ceiling, counted in readings. A tenant's tier overrides it. Unset or zero falls back to this default, never to unlimited; a negative value is refused at startup. |
| `ingestRateLimit.burst` | `2000` | Burst allowance for the above, in readings. |

**What is not metered.** The message rate is not metered, because the Host must observe every
message to keep its sessions correct. A birth's metric values are not charged: Sparkplug reports by
exception, so a birth is the only place a slow-changing metric appears, and a rebirth after a
reconnect or a failover re-sends every node's whole metric set at once. Births are bounded by the
session instead, once per birth sequence and with requested rebirths backed off. The presence
transitions births and deaths assert are not metered either. A runaway edge node can still send
messages as fast as the broker delivers them. Bound it at the broker, or by the groups you subscribe
to.

**Readings are also dropped while the platform applies backpressure.** While the platform is
refusing new events (see [Backpressure on the ingest path](./observability.md#ingest-backpressure)),
the readings of a message that are not yet stored are dropped at once, without the in-handler retry,
and counted in `ingest_failures_total`. That includes a birth's metric values, which the ceiling
never sheds: a slow-changing metric lost this way is missing until it next changes or the node is
reborn. The connect and disconnect transitions that births and deaths assert are still accepted.

**The publish window limits messages in flight.** Each connection reads its messages
one at a time, in order, because the Host must see every message to keep its sessions correct. It
does not wait for the platform to store a message before it reads the next: it keeps a window of
messages waiting for the platform broker's acknowledgement. Before, it waited for each one, so a
connection could not exceed one message per acknowledgement, about 88 a second on a replicated
broker, where an acknowledgement takes about 11 ms, and every Sparkplug source runs on the one
leader pod. A publish that fails is tried again, up to three attempts in all, half a second apart;
after that the message is dropped and counted in `ingest_failures_total`, as it always was. A
stop, or a handover to another leader, waits (up to 8 seconds) for what is in flight to be stored
before the lease is released.

| Setting | Default | What it does |
|---|---|---|
| `ingest.publishWindow` | `32` | How many messages one Sparkplug connection keeps waiting for the platform broker's acknowledgement at once, from 1 to 1024. A value outside that range, or an explicit 0, stops the service at startup; it is never adjusted. Publishing can go no faster than this number divided by how long an acknowledgement takes (about 2,800 messages a second per connection at 32). A fixed setting, read at startup, the same for every source. **A crash can lose both the publish window and the retry queue.** The Host is a clean-session client that acknowledges each message to your broker as soon as it has taken it, and a broker does not redeliver to a host that restarted, so a pod that stops suddenly loses what it had taken and not yet stored: up to one window per connection plus messages waiting for retry. At the default window the retry queue usually holds at most 32 messages, but it can hold **2,048 at any window size**. A new leader restores each node's presence and current metric values through rebirths, not the readings lost in between. An edge node's store-and-forward covers the time the Host is offline, not messages already delivered to a Host that then died. Watch `devicechain_<area>_jetstream_publish_window_full_seconds_total{suffix="inbound-events", writer="sparkplug"}`: a rate near 1 means the window is what limits publishing. |
| `presence.probeSeconds` | `1800` | How often a connected Host re-checks its asserted devices for liveness. Once per interval, the node of each device the platform holds connected that has produced nothing within the last interval is asked to rebirth; a device still silent after the answer window (`presence.probeWindowSeconds`) is marked offline. The nodes are spread across the interval, each asked at its own fixed point in it, rather than all at once. Only quiet devices are checked for timeout. A message counts for the device and its node, but one quiet device triggers a rebirth for every device on the node. Each ask makes that node re-send every metric value it has and records a fresh connect for each of its devices; see the cost note under [devices stuck online](#a-device-that-reads-online-and-is-not). This is what catches a death certificate the broker never delivered on a Host that stays connected; see [devices stuck online](#a-device-that-reads-online-and-is-not). Unset or 0 means 1800. A written value below 60 stops the service at startup; it is never adjusted. There is no off switch: a fleet for which a periodic rebirth is expensive sets it long. A fixed setting, read at startup, the same for every source. |
| `presence.probeWindowSeconds` | `10` | How long a probe waits for a node it asked to rebirth to answer, with its own birth and every device's, before marking the devices it has not heard from offline. Applies to the probe run at connect too. A node slower than this has those devices marked offline until their births arrive, when they come back online on their own, so raise it for large nodes on slow links. Unset or 0 means 10. A written value below 5, or not below `presence.probeSeconds`, stops the service at startup; it is never adjusted. A fixed setting, read at startup, the same for every source. |

**The reading limit is applied by splitting.** The
[per-event reading limit](../guides/connecting-a-device.md#how-much-one-message-may-carry) is applied
on this path by splitting a message. A DDATA carrying thousands of metrics can become several
events. Each admitted numeric reading with a resolved name gets its own row, state update and rule
evaluation on the detection engine every tenant shares. Splitting bounds each event, and the ceiling
bounds readings per second. One message is bounded too, at 16,384 metrics: a message carrying more
has none of its readings stored, its metrics are counted in `samples_skipped_total{reason="oversize"}`,
and the service logs a warning naming the topic. The message still counts for the session, so a
birth over the limit still connects the node and declares its aliases, and the node's later DATA is
read as usual. Bound the metric count per publish at the edge node.

The [tenant lifecycle gate](./tenant-deletion.md) still applies. Traffic for a deleting tenant is
refused on this path like any other, and counted in `tenant_deleted_dropped_total`.

### Unknown identities {#unknown-identities}

**Unknown identities are a choice.** With auto-registration on, a Sparkplug identity with no matching
device creates one. With it off, its telemetry is dropped and counted in
`unknown_device_dropped_total`. Check that metric when an edge node is publishing and nothing appears.

## The edge agent

The edge agent is **not a fourth ingest path**. It runs at a site, presents an ordinary MQTT endpoint
to local devices, buffers what they publish to local disk, and re-publishes it to the cloud as a [gateway](#gateway-identity): an ordinary device of its own, which the platform lets speak only for the devices you have assigned to it. There is no agent-shaped service on the platform side, and the cloud services need no setting to accept its events. They do have some agent features: the [Edge agents page](#agent-status) (Preview), and configuration delivery through a gateway (Preview). That delivery is off by default. To use it, turn on the chart value `gatewayConfigPreview.enabled`, and then set `childConfiguration` in the agent's configuration. Then restart the agent. Each device assigned to it first subscribes to its own `device-desired` topic on the agent, and then sends `sync` on `device-reports`, as described in [Configuration delivery topics](../guides/connecting-a-device.md#reserved-device-topics).

**It is not a chart functional area.** It appears in no area list and no deployment profile, and it
cannot be enabled the way a service is. It ships as static binaries and a container image, and you
deploy it yourself: a systemd unit on a site gateway, a container, or a hand-written Kubernetes
manifest at the edge.

**The binaries are attached to every [GitHub release](https://github.com/devicechain-io/devicechain/releases)**
as `dc-edge-agent_<version>_<os>_<arch>.tar.gz`, for Linux and macOS on `amd64` and `arm64`. Their
SHA-256 digests are in `dc-edge-agent_checksums.txt` on the same release, so on Linux
`sha256sum --ignore-missing -c dc-edge-agent_checksums.txt` checks what you downloaded. Linux is the
edge target; the macOS builds are for trying the agent on a workstation. There is no Windows build.

### Gateway identity {#gateway-identity}

The agent is a **gateway**: an ordinary device on the platform that fronts other devices. It signs in as itself, with its own device credential, and publishes each local device's events in its own namespace, `{instanceId}/{tenant}/gateways/{gateway}/devices/{device}/events` (see [the gateway namespace](../reference/device-protocol.md#gateway-namespace)). The platform accepts an event only for a device **assigned to that gateway**. This is the only uplink mode.

**Set one up:**

1. Create the gateway device, with any device type, and give it an `MQTT_BASIC` [credential](../guides/device-credentials.md). The device's token is the agent's `uplink.gatewayToken`. The credential's id goes in `uplink.username` as `{tenant}:{credentialId}`, and its secret in the environment variable named by `uplink.passwordEnv`.
2. Create the devices the site fronts and assign each one to the gateway, with `assignDeviceGateway` or with `gatewayToken` when you create it. A device has at most one gateway, and a gateway cannot itself have a gateway. Assigning needs the same permission as managing device credentials.
3. Start the agent. Local devices keep publishing their own topics to it, unchanged.

The agent signs in with the `MQTT_BASIC` credential above. It has no client-certificate setting yet, so a gateway cannot authenticate by [certificate](../concepts/device-certificates.md) today.

An assignment takes effect on the device's next event, within seconds, with no reconnect. Clearing one does the same, and the gateway's other devices keep flowing. Disabling the gateway, or revoking its credential, ends its session.

**What the agent does on the uplink:**

- It connects with the gateway device's plain MQTT client id, so the broker asserts the gateway's own presence as it does for any device. There is no per-agent client id: two agents using one gateway device take each other's session over.
- It builds every uplink topic from a child device token alone, so it cannot publish outside its own namespace. The broker cannot refuse a publish outside a grant (MQTT 3.1.1 has no way to), so it would acknowledge it and drop it. Being unable to build such a topic is what removes that failure.
- It captures only the configured tenant from its devices. A publish naming another tenant is counted in `tenant_mismatched_total` and never spooled.
- It removes `credentialType`, `credentialId` and `credentialSecret` from event bodies before forwarding, and counts them in `body_credentials_stripped_total`. The platform refuses an event that carries one on a broker-authenticated topic. Change the device so it stops sending them.
- It keeps up to **64 publishes in flight** and acknowledges each spooled event on its own acknowledgement. An agent that waited for each one before sending the next could not exceed one event per round trip, about 20 a second at 50 ms, and a busy site could never catch up after an outage. Replayed events keep the time they were first stored, and the cloud still folds a duplicate.
- It subscribes to the gateway's notices topic on every connect. If the broker refuses that subscription, the uplink stays down and the log says why.

**When an event is refused.** The platform refuses an event for a device that is not assigned to the gateway, or that does not exist. It records the event with its payload on the `failed-events` stream with the reason `NotGatewayChild`, counts it in `resolve_not_gateway_child_total`, and sends the gateway a *notice*. The broker has already acknowledged the publish, so nothing else would tell the agent. On a notice the agent logs a warning naming the device (at most once per device every 30 seconds), counts it in `refused_total{reason="not_gateway_child"}`, and, if it still has the payload, writes the event to `refused-events.jsonl` in the store directory. That file is private to the agent's user, holds one JSON object per line, and is rotated once at 16 MiB.

Three limits apply. A notice is best effort: a gateway that was offline when it was sent does not get it, so the platform's record and counter are what you can rely on. The agent holds a bounded copy of what it forwarded (the last 8,192 events, and at most 16 MiB) to match a notice against, so a notice that arrives after the copy has rolled out is counted in `refused_unmatched_total` and logged, not kept. And the file holds the payload as forwarded, with credentials already removed. Recovering a refused event after you fix the assignment is a manual replay.

The agent also refuses, without sending, an event the platform could only refuse: one from a local device that uses the gateway's own token (`reason="gateway_self"`), or a token the platform cannot hold (`reason="invalid_device_token"`). Those are written to the same file.

:::warning Upgrade the platform before you switch an agent to the gateway uplink
Finish the platform upgrade first: every `event-sources` and `device-management` replica, and the broker's grants. An older `event-sources` with `infrastructure.nats.mqttFailClosed` on acknowledges gateway messages it cannot attribute and drops them, so the agent sees success while nothing is stored. An agent whose broker has not been upgraded cannot subscribe to its notices and does not report the uplink connected (`uplink_connected` stays 0).
:::

**What a gateway is trusted for.** A gateway speaks for its assigned devices. A compromised gateway can forge events only for devices assigned to it, and only until it is disabled or its credential is revoked. Its word about *which local client* sent an event is only as strong as the site's local authentication.

### Commands to devices behind the agent {#agent-commands}

:::note Preview
Commands through an edge agent are a [Preview](./versioning-policy.md) in this release.
:::

You send a command to a device behind the agent as you do to any other device. The platform finds the gateway the device is assigned to and sends the command there; the agent hands it to the device on the device's ordinary command topic, and the device's answer comes back the same way. The device needs no change.

Turn it on in the agent's configuration with `commands.enabled`, and assign the device to the gateway. Commands start once the platform is upgraded: on an older platform the agent logs that it may not listen for commands, keeps sending events, and asks again when it next connects.

The platform uses a gateway only after its agent has reported that it takes commands. If `commands.enabled` is off, or the agent is older than v2.1, nothing goes through the gateway, and commands are handled as if the device had none. An agent with `commands.enabled` does not start when its [status report](#agent-status) is turned off. When you turn commands off, leave the report on, so that the platform learns of it. The **Edge agents** page shows which agents take commands.

A device with its own live broker session, a pull channel or a known adapter source (Sparkplug, LwM2M or an integration) keeps its own command path. Other devices use their assigned gateway once it is enabled and the agent reports its command store.

What happens to a command:

| Situation | What you see |
| --- | --- |
| The agent is offline | The command waits, and goes out when the agent is back. If it expires first, it ends `EXPIRED` and never reached the device. |
| The agent has it, but the device is not listening yet | The agent holds it on disk until the command's expiry or `commands.maxAgeSeconds`, whichever is earlier. After that it is not delivered. The agent reports it, and the command ends `FAILED` with the outcome `NOT_DELIVERED`. If the command itself expired first, it can end `TIMEOUT` instead. When the device subscribes to its command topic in the first ten minutes or so, it gets the command within about two minutes. Later it can take up to an hour, and the command can expire first. A device that is away but has a persistent session with the agent counts as listening. |
| The device answers while the uplink is down | The agent keeps the answer on disk for at least a day and sends it on reconnection. If the link stays down longer, or the space for answers fills up, the oldest answers are deleted, and those commands can end `TIMEOUT` although the device answered. |
| The device got it and never answers | The command ends `TIMEOUT`: the device may have acted. |
| The link fails while the command is being sent | The platform cannot know whether the agent has it. The command stays `SENT` and is sent again. If no answer comes by its deadline, it ends `TIMEOUT` with the outcome `UNKNOWN`. It is never shown as not delivered. |
| The box restarts or loses its link while it holds the command | The agent waits until the platform has sent the command again before it hands it over. If the site is offline, that is when the link returns. If the deadline passes first, the command is not delivered. |
| The device behind the token was replaced meanwhile | The new device does not get the old device's command. |

Each command ends once, and the agent hands it to the device at most once. When no answer has reached the platform after two minutes, or when the agent connects again, the platform sends the same command to the agent again, for up to 7 days. An agent that already handed it over does not do so again; it repeats the answer it stored. The agent remembers commands for 14 days.

:::warning Replacing the box
A command belongs to the store of the box it was sent to. A new box, or one whose store was lost, has a new store and is not given the commands of the old one. They end `TIMEOUT` with the outcome `UNKNOWN`, because the old box may have delivered them. Check the device, then send the command again if it is still needed.

Run one agent per gateway identity. An agent older than v2.1 is never sent commands, even when it takes the place of a newer one; they wait until a newer agent is back. Never run a copy of a box's disk beside the original. Both have the same store, and each can hand over the same command.
:::

**Moving or reusing a device.** Moving a device to another gateway does not recall a command that the old gateway has already accepted. If the device can still be reached there, the old agent may hand it over. The platform does not send that command through the new gateway.

Before you use a device's token again for another device, make sure that the old device's session with the agent has ended, and that the old device cannot connect again. The agent delivers to whoever listens on that token's command topic.

Configuration through a gateway (Preview) has the same limit, and more: if you remove a device and use its token again for another device behind the same gateway, the agent keeps the old device's delivery history. A late result from the old device can then be recorded for the new one, and a request the old device left waiting can fetch the new device's configuration. Use a new token for a new device.

**When the outcome is `UNKNOWN`.** The device may have acted. Check the device before you send the command again.

**Control claims.** A command that goes through an agent is not covered by control claims, because the agent delivers it later. A tenant that enforces claims cannot send commands this way: they stay undelivered until they expire. A tenant that has sent commands through an agent cannot turn enforcement on.

### The agents in the Console {#agent-status}

:::note Preview
The **Edge agents** page and the `edgeAgents` query are a [Preview](./versioning-policy.md) in this release.
:::

**Connect → Edge agents** lists every gateway: the agent's version, when it last reported, how many devices are behind it, the events it still holds, the events it lost because its store was full, and the commands that wait on the box. A disabled gateway always shows **Disabled**. An enabled gateway shows **No report** until its first report and **No contact** if more than three reporting intervals have passed since its last report.

The agent reports on every connect and then every `status.intervalSeconds`, on its gateway device's own reports topic. Nothing has to be turned on. Reports are not stored while the uplink is down; the next one carries the current state.

:::warning Upgrade the platform first
A platform older than v2.1 does not know this report and records each one as a failed message. Upgrade the platform before the agents, or set `status.disabled` until you have.
:::

### Upgrade the agent from the platform {#agent-upgrade}

:::note Preview
The remote upgrade of the edge agent is a [Preview](./versioning-policy.md) in this release.
:::

The agent takes a new version as an ordinary signed [over-the-air update](../concepts/over-the-air-updates.md) of its gateway device. It installs only a version that is signed by a key it holds and that is newer than the one it runs. If the new version does not connect to the platform in time, the agent starts the previous one again.

**Prepare the site once**, with a version of the agent that has this feature:

1. Copy the public key of your [signer](../concepts/over-the-air-updates.md#signers) to the box, as a PEM file.
2. Set `update.enabled`, `update.trustedKeysFile` and `update.downloadOrigin` in the agent's configuration, and restart the agent. The store directory must be on a filesystem that allows programs to run, with room for two more copies of the agent.

**Upgrade an agent:**

1. Download the release archive for the box, check it, and extract `dc-edge-agent`. The update is that file, not the archive.
2. Add it as a firmware artifact. The component is `edge-agent/linux-arm64` or `edge-agent/linux-amd64`, the version is the release without the leading `v` (for example `2.1.1`), and the compatible profile is the one your gateway devices use. Upload the file, and [sign it](../guides/signing-updates.md).
3. Open the gateway from **Connect → Edge agents** and assign the artifact in the **Updates** section of its **Commands** tab. For many sites, use a [rollout](../concepts/over-the-air-updates.md#rollouts) over a group of gateways.

The site's devices are disconnected for a few seconds while the agent restarts. What they published before stays in the store.

| Situation | What you see |
| --- | --- |
| The new version connects to the platform | The update ends `UPDATED`, and the agents list shows the new version. |
| It stops, or does not connect within `update.confirmSeconds` | The previous version starts again, and the update ends `FAILED` with `ROLLED_BACK`. The same happens if the box or the agent restarts before the new version has connected. |
| The file is damaged, or signed by a key the agent does not hold | It is not run. The update ends `FAILED` with `VERIFICATION_FAILED`, `SIGNATURE_INVALID` or `UNKNOWN_SIGNER`. |
| The version is the same or older | The update ends `FAILED` with `DOWNGRADE_REFUSED`. |
| The link drops during the download | The download continues where it stopped. |
| `update.enabled` is off | The assignment waits. Cancel it, or turn the setting on. A version that was already confirmed keeps running. |

The program you installed yourself stays in place and starts the version that is in use. To go back by hand, or to move to another version without the platform, install that program and restart the agent: it takes over from any version the platform sent. In a container, that is a new image.

### Read Modbus and OPC UA equipment (Preview) {#read-equipment}

The agent can read registers of Modbus TCP equipment and values of OPC UA servers on the site's network and store them as measurements of the devices behind it. It only reads: it never writes to equipment. It is off by default, and it needs two things that agree: a list in the agent's own file, and a plan from the platform.

**1. The site lists what may be read**, in the agent's configuration file. A change needs a restart of the agent.

:::warning Replace the installed program first
Replace the installed agent program, or the container image, with this version before you add this block. An [upgrade from the platform](#agent-upgrade) is not enough: the installed program reads the configuration file before it starts the upgraded version, and an older one refuses the block. The whole agent then stays down, including the events of local devices. For the same reason, remove the block before you go back to an older program or image.
:::

```json
"industrialReads": {
  "enabled": true,
  "endpoints": [
    {
      "name": "press7",
      "driver": "modbus-tcp",
      "address": "10.20.0.17:502",
      "children": ["press7-motor"],
      "registers": [{ "unit": 1, "table": "input", "first": 0, "last": 99 }]
    }
  ]
}
```

`address` is an exact private IP address and port, not a host name; link-local addresses (169.254.x.x) are not supported yet. `children` are the devices that may be given values from this equipment, and each must be assigned to the gateway. `registers` count from zero, both ends included.

The example is for Modbus TCP. [OPC UA](#read-opc-ua) needs other settings.

**2. The platform says what to read.** Set the attribute `industrialReadsV1` on the gateway device, with scope `SHARED` and type `JSON`, and declare that key as [device configuration](../guides/connecting-a-device.md#reserved-device-topics) on the gateway's profile, then publish the profile.

```json
{
  "enabled": true,
  "sources": [
    {
      "endpoint": "press7",
      "driver": "modbus-tcp",
      "intervalSeconds": 5,
      "points": [
        { "child": "press7-motor", "metric": "temperatureC", "unit": 1, "table": "input",
          "address": 12, "type": "int16", "scale": 0.1 }
      ]
    }
  ]
}
```

- `address` is the register offset from zero, not the 3xxxx or 4xxxx number in many manuals: 30013 is `input` 12.
- `type` is `int16`, `uint16`, `int32`, `uint32` or `float32`. `byteOrder` defaults to `big`. Set `wordOrder` only for `int32`, `uint32` or `float32`. It also defaults to `big`. Either setting accepts `little`. The stored value is the register value times `scale`, plus `offset`.
- A plan has at most 8 endpoints and 256 points, and may need at most 20 requests a second in all. For the same unit and table, the agent groups consecutive registers into requests of up to 100 registers each.
- A plan that asks for anything outside the site's list is refused as a whole. The device's configuration status then says **Rejected** and why.

**What to expect.** Each reading has the time its read completed and goes through the same [spool](#the-spool) as everything else. A failed or skipped read stores nothing. The agent can read for up to 24 hours from the last time the platform sent the accepted plan. After that it stops until the platform sends the plan again. If the store directory cannot be written, it stops within about ten minutes. To stop all reading at the site at once, create a file named `industrial-reads.stop` in `local.storeDir`. Delete it to allow reading again if the plan is still valid and the spool has room.

The agent checks spool usage once a second. It pauses equipment reads at 80% and resumes below 70%. If you use [priority classes](#priority-classes) with `shedToFraction` below 0.8, it pauses at that fraction and resumes below seven eighths of it. Equipment readings can still evict older local events if the spool fills between checks. The device's configuration status then says **Rejected** with the reason "the local spool is nearly full", and **Applied** again once reading continues.

Modbus has no authentication or encryption. Keep the equipment on a network that only the agent and the plant's own systems can reach. Serial Modbus is not supported.

#### OPC UA servers {#read-opc-ua}

An OPC UA server is an entry in the same `endpoints` list, with `opcua` in place of `registers`:

```json
{
  "name": "line2",
  "driver": "opc-ua",
  "address": "10.20.0.30:4840",
  "children": ["line2-motor"],
  "opcua": {
    "securityPolicy": "Basic256Sha256",
    "serverCertificateFile": "/etc/dc-edge-agent/line2/server.pem",
    "clientCertificateFile": "/etc/dc-edge-agent/line2/agent.pem",
    "clientKeyFile": "/etc/dc-edge-agent/line2/agent.key",
    "username": "reader",
    "passwordFile": "/etc/dc-edge-agent/line2/password",
    "nodes": [{ "namespace": "urn:example:line2", "id": "s=Motor.Temperature" }]
  }
}
```

- **The connection is always signed and encrypted.** `securityPolicy` is `Basic256Sha256` or `Aes256_Sha256_RsaPss`.
- **The agent trusts exactly one certificate per server:** the one in `serverCertificateFile`, PEM or DER. It does not accept another certificate from the same issuer, and it never learns one from the server. Export it from the server and compare its fingerprint.
- **The agent needs its own certificate and RSA key** of at least 2048 bits, both PEM. The certificate must contain an application URI as a subject alternative name. Allow it in the server's settings.
- If either certificate has expired, the agent does not connect. When you replace a file, the next connection uses the new one.
- `username` and `passwordFile` are optional and go together. Without them the agent logs in anonymously. Give the user read access only.
- The key file and the password file must be readable by their owner only (`chmod 600`), and the owner must be the user the agent runs as. They are never sent to the platform.
- The agent reads measurements only from `nodes`. It also reads the server’s `NamespaceArray` at session start and with every batch. Write the namespace as its URI, not its number: numbers can change when the server restarts, and the agent looks them up for each session. `id` is `i=`, `s=`, `g=` or `b=` and the identifier.
- If the server's address has a path, such as `/server`, set it as `path` in `opcua`.

The source in the plan names the same nodes:

```json
{
  "endpoint": "line2",
  "driver": "opc-ua",
  "intervalSeconds": 5,
  "points": [
    { "child": "line2-motor", "metric": "temperatureC", "namespace": "urn:example:line2", "node": "s=Motor.Temperature" }
  ]
}
```

The agent asks for the values at each interval. It stores a value only if it is a single finite number with the status Good and no further remark. Anything else, such as Bad or Uncertain quality, text, true or false, arrays, and 64-bit integers too large to store exactly, stores nothing and counts as a fault. The time stored is when the agent read the value; the server's quality mark is what says whether the value is current. `scale` and `offset` work as for Modbus. Subscriptions are not supported yet. The agent does not browse the server, and it does not follow other addresses the server names.

### The spool {#the-spool}

**The spool is a drop-oldest ring.** The local store is a durable on-disk buffer, `1 GiB` by default.
When it is full, it drops the **oldest** un-forwarded events to admit new ones, never the newest.

**A full disk is different.** If the agent cannot write an event, it disconnects local MQTT
clients and returns 503 on `/healthz`. A device may already have received a QoS 1 acknowledgement
for an event lost before disconnection. Check `devicechain_edge_capture_failed_total` for these
write failures. Free space outside the store directory. The agent reopens the store automatically
and resumes forwarding buffered events. Devices must reconnect.

Every drop is counted, as the spool's own first sequence minus the count of events this agent has
forwarded and acknowledged. The second operand is delivery bookkeeping, and it is *persisted*, which
is what lets the count survive a restart rather than resetting to zero.

One case is not covered. When that persisted count is missing — a first start, or a store whose
progress file was removed — it is seeded from the spool's current first sequence. Anything already
evicted is then treated as accounted-for, and a restart in that state does reset the evidence. Keep
the store directory intact across restarts if the drop count matters to you.

**The spool bounds bytes, not age.** An event that waits in it keeps the time the device reported
(a JSON event that reported none is stamped with the time the agent stored it), so it reaches the
platform as old as the outage it sat through, and older if the device had buffered it first. The platform refuses a reading
more than 366 days older than the moment it arrives, so an event held longer than that is lost on
arrival. The agent does not warn about it; `spool_oldest_age_seconds` is the signal. An alert on it
above 335 days (28,944,000 seconds) leaves a month to restore the uplink.

:::caution Duplicate collapse on reconnect covers JSON payloads only
When the uplink returns, the agent re-forwards everything it buffered. For **JSON object payloads** it
stamps a replay-stable identity and event time, so a message already delivered folds into the
existing one at the cloud's uniqueness check and you see it once.

**Any other payload shape is forwarded verbatim and is at-least-once**, and a reconnect after a flaky
link can deliver it twice. If you use a non-JSON decoder behind an edge agent, make your handling of
the readings tolerant of a repeat.
:::

### Retiring events on the platform's acceptance {#retire-on-accept}

By default the agent deletes an event from its spool when the cloud broker acknowledges the publish.
That acknowledgement says the broker took the message and nothing more: MQTT 3.1.1 gives a broker no
way to refuse one. The platform can still shed the event after the broker has acknowledged it, most
often because the tenant is over its ingest ceiling, and an agent that retired the event on the
acknowledgement has then deleted the only copy.

Set `uplink.retireOn` to `accept` to wait for platform acceptance of events with an idempotency key.
**The agent still retires keyless events on broker acknowledgement** and counts them in `keyless_retired_total`.
For keyed events:

- The platform sends an **acceptance** naming the event's idempotency key once the event is durably
  stored on a platform stream. The agent then removes it from the spool.
- If the platform sheds the event at the tenant's ingest ceiling, it tells the agent so. The agent
  counts the refusal in `refused_total{reason="over_ceiling"}`, keeps the event, and offers it again
  after a short delay. Nothing is written to the dead-letter file, because the event is not bad.
- If the platform permanently refuses an event, the agent removes it from the spool. It writes a
  dead-letter record if it still holds the payload. Otherwise it increments `refused_unmatched_total`.
- If no answer arrives, the agent retries with the same idempotency key after the longer of
  `uplink.acceptTimeoutSeconds` and twice `uplink.connectTimeoutSeconds`. The platform folds a JSON
  retry into the copy it already holds.

A lost answer can cause a resend. **A full spool can evict an event still awaiting acceptance.**
Waiting for acceptance slows the
drain: an event stays in the spool for one round trip plus the platform's ingest time longer, which
on a satellite link is the difference you can see in `awaiting_accept`.

:::caution Turn this on only against a platform that sends acceptances
Without acceptances, **events with keys keep retrying and can fill the spool**. Keyless events still retire
on broker acknowledgement. The agent subscribes to its acceptances when it
connects, and a platform that refuses the subscription fails the connection with an error that names
this setting. Upgrade the platform first, then the agent. Both a platform that sends acceptances and
an agent that retires on the acknowledgement keep working together, so there is no flag day.
:::

An event held for acceptance counts against `local.spoolMaxBytes` like any other.

#### Shedding by priority class {#priority-classes}

A spool that outlasts its budget has to lose something. Its own ring drops the oldest event whatever
it is, so a long outage can lose the early alarms and keep the later chatter. With
`local.priority.rules` set, the agent sheds on purpose first. Each rule assigns the local devices
whose token matches a glob to a class, and the first match wins:

| Class | Meaning |
|---|---|
| `safety` | Never shed by the agent. |
| `standard` | Everything that matches no rule. Shed after `bulk`. |
| `bulk` | Raw high-rate data that is cheap to lose. Shed first. |

When the spool passes `local.priority.shedAtFraction` of its budget (`0.9` by default), the agent
deletes buffered events, `bulk` first and oldest first within a class, until it is back under
`local.priority.shedToFraction` (`0.8`). Every event shed this way is counted in
`shed_total{class}`, so a shed is never silent.

"Never" has a boundary, and it is the budget. If safety events alone fill the spool, or arrive faster
than the agent can free room, the ring underneath still evicts the oldest event of any class, and the
loss shows only in `dropped_total`. The headroom above `shedAtFraction` makes that unlikely, not
impossible. Size the spool for the safety traffic of your longest outage.

### Before you deploy an agent {#before-you-deploy-an-agent}

- **The local MQTT listener is open unless you configure a credential.** Set `local.username` and
  `local.passwordEnv` to require one. Leaving it open is a valid trusted-LAN posture, and the agent
  announces it with a loud warning at startup so the choice stays visible. Either way it is a
  network-access control, not per-device identity, and over plaintext MQTT the secret crosses the LAN
  in the clear.
- **The metrics and health endpoint binds to loopback only.** By design, the device MQTT port is the
  agent's only LAN-exposed surface. To scrape the agent from elsewhere, you need something on the box
  itself to relay it.

### Edge agent settings

| Setting | Default | What it does |
|---|---|---|
| `instanceId` | — | Required. The cloud instance this agent forwards into. Publishes seen for a different instance are not forwarded, and are counted in `instance_mismatched_total`. |
| `local.listenPort` | `1883` | The MQTT port site devices connect to. |
| `local.storeDir` | — | Required. The directory holding the durable spool. One agent per directory. |
| `local.spoolMaxBytes` | `1 GiB` | Spool budget. Beyond it, oldest events are dropped. The floor is 16 MiB. |
| `local.metricsPort` | `9090` | Loopback-only metrics and health port. An explicit `0` disables the endpoint. |
| `uplink.brokerUrl` | — | Required. The cloud MQTT endpoint to forward to. |
| `uplink.tenant` | — | Required. The tenant the gateway device belongs to. It is part of every uplink topic, and the only tenant the agent takes from its devices. |
| `uplink.gatewayToken` | — | Required. The token of the gateway device this agent signs in as. **One agent per gateway device**: two sharing one take each other's session over in a loop. |
| `uplink.username` | — | Required. `{tenant}:{credentialId}`, the gateway device's credential. A name without the tenant prefix is refused when the agent starts. |
| `uplink.passwordEnv` | — | Required. The environment variable holding the credential's secret. |
| `uplink.connectTimeoutSeconds` | `30` | Bounds one uplink connection attempt. |
| `uplink.backoffMinSeconds` / `uplink.backoffMaxSeconds` | `1` / `60` | Reconnection backoff bounds while the link is down. |
| `uplink.retireOn` | `puback` | What removes an event from the spool: `puback` (the broker acknowledged the publish) or `accept` (platform acceptance for keyed events, broker acknowledgement for keyless ones). See [retiring events on the platform's acceptance](#retire-on-accept). |
| `uplink.acceptTimeoutSeconds` | `120` | With `retireOn: accept`, the retry delay is the greater of this value and twice `uplink.connectTimeoutSeconds`. Set it above the link's round trip plus the platform's ingest time. |
| `commands.enabled` | `false` | Takes commands for the devices behind this agent. See [commands to devices behind the agent](#agent-commands). |
| `commands.maxAgeSeconds` | `3600` | The longest a command waits on the box for its device. A command that expires earlier is held to its own expiry. At most 604800 (7 days). |
| `commands.inboxMaxBytes` / `commands.responsesMaxBytes` | `64 MiB` each | Disk budgets for waiting commands and for answers. A full inbox refuses new commands; it never drops one it holds. Full answer storage deletes the oldest answers. The floor is 1 MiB. |
| `commands.retryDelaySeconds` | `5` | The wait before a failed local delivery is tried again. Keep it well below 30 seconds: the agent hands a command over only within 30 seconds of receiving it from the platform. With a longer wait the retry comes too late, and the command waits for the platform to send it again or expires without being delivered. |
| `status.disabled` | `false` | Turns off the agent's [report about itself](#agent-status). |
| `status.intervalSeconds` | `60` | How often the agent reports, from 10 to 3600. |
| `update.enabled` | `false` | Lets the platform [upgrade this agent](#agent-upgrade). |
| `update.trustedKeysFile` | none | PEM file of the public keys whose signatures the agent accepts. Required with `update.enabled`. |
| `update.downloadOrigin` | none | The platform's `https` origin, the only one the agent downloads from. Required with `update.enabled`. |
| `update.confirmSeconds` | `600` | How long a new version has to connect before the previous one starts again, from 60 to 86400. The time it needs to open the events stored on the box counts too: leave the default, or more, on a box with a slow disk. |
| `local.priority.rules` | none | Priority classes by device token glob: `safety`, `standard`, `bulk`. See [shedding by priority class](#priority-classes). |
| `local.priority.shedAtFraction` / `local.priority.shedToFraction` | `0.9` / `0.8` | The spool fill at which shedding starts, and the fill it stops at. |
| `industrialReads.enabled` | `false` | Lets the agent [read Modbus and OPC UA equipment](#read-equipment) (Preview). |
| `industrialReads.endpoints` | none | The equipment, registers or nodes, and devices that may be used, at most 8 entries. |

## What to watch {#what-to-watch}

Grafana boards cover some of the metrics below. The chart ships a board for
[Sparkplug ingestion](./grafana-boards.md#sparkplug-ingest-board) and one for
[LwM2M ingestion](./grafana-boards.md#lwm2m-ingest-board) with every instance. The edge agent's
metrics never reach the instance's Prometheus, so its board is a
[dashboard file](./grafana-boards.md#edge-agent-dashboard) you import into your own Grafana.

:::note Thirteen alerts ship for these two services
The chart ships thirteen alert rules for sparkplug-ingest and lwm2m-ingest, described under
[Alerts that ship](#edge-alerts): whether each transport is being read at all, a LwM2M leader that is
stuck, the ways the two services drop data, and the Sparkplug command downlink. **Check which metrics on the
[board](./grafana-boards.md) have an alert.** Write rules for the ones you need to add. The edge
agent has no shipped alerts.
:::

All metrics carry the `devicechain_` prefix and their service's own segment:
`devicechain_sparkplugingest_`, `devicechain_lwm2mingest_`, `devicechain_edge_`. None of them is
labelled per device. Only `command_breaker_state` carries `tenant`, `vpartition` and `source` labels, and those are
bounded by the sources you configure (`vpartition` is a function of the tenant with at most 64 values, so it
adds no series), so none of them is a cardinality risk to scrape.

### Alerts that ship {#edge-alerts}

| Alert | Severity | What it means | What to do |
| --- | --- | --- | --- |
| `Lwm2mIngestLeaderCountNotOne` | critical | For 2 minutes, the number of lwm2m-ingest replicas reporting that they hold the leadership lease has not been exactly 1. At 0, nobody is reading the CoAP/DTLS transport and every LwM2M device is unreachable, although every pod looks healthy. Above 1, two replicas are serving at once. | Read the lwm2m-ingest logs for why no replica acquired the lease; typically the platform's message broker is unreachable. |
| `Lwm2mIngestLeaderMetricAbsent` | critical | For 5 minutes, the lwm2m-ingest deployment has had pods available while no replica exports the `is_leader` series at all, so `Lwm2mIngestLeaderCountNotOne` cannot fire (an empty sum is not 1, it is nothing). Whether the CoAP/DTLS transport is being read is unknown. | Check the scrape target for lwm2m-ingest in Prometheus (a ServiceMonitor or PodMonitor change, a network policy, the metrics port or TLS) and the pods' `/metrics`, before the logs. It does not fire for an area that is not deployed or has no pod available; `InstanceAreaUnavailable` covers that. |
| `Lwm2mIngestLeaderNotServing` | critical | For 5 minutes, a pod has held the LwM2M lease while its CoAP/DTLS read loop is not running (`is_leader` is 1 and `is_serving` is 0). It is stuck building its term, typically reading the asserted-active devices from device-state, and because it keeps the lease no standby can take over. No LwM2M device is being served. | Read that pod's log around `Acquired LwM2M leadership`, then restart the pod so a standby can acquire the lease. |
| `Lwm2mIngestDroppingNotifications` | warning | In the last 10 minutes, for 10 minutes, lwm2m-ingest has dropped the readings of Notify messages because ingest failed or refused them, backpressure included. There is no retry in the Notify path, so a device that reports rarely loses its reading. | Check the message broker, the backlog of the inbound-events stream (see [Backpressure on the ingest path](./observability.md#ingest-backpressure)) and the lwm2m-ingest log. Counted in `notify_ingest_dropped_total`. |
| `SparkplugIngestLeaderCountNotOne` | critical | For 2 minutes, the number of sparkplug-ingest replicas reporting that they hold the lease has not been exactly 1. At 0, no Sparkplug source is being read. Above 1, two replicas connect the same sources. A pod deployed with no sources configured never takes the lease and reads 0 permanently. | Configure the pod's sources or leave the service out of the deployment. Otherwise read the sparkplug-ingest logs for why no replica acquired the lease. |
| `SparkplugIngestLeaderMetricAbsent` | critical | For 5 minutes, the sparkplug-ingest deployment has had pods available while no replica exports the `is_leader` series at all, so `SparkplugIngestLeaderCountNotOne` cannot fire. Whether any Sparkplug source is being read is unknown. | Check the scrape target for sparkplug-ingest in Prometheus (a ServiceMonitor or PodMonitor change, a network policy, the metrics port or TLS) and the pods' `/metrics`, before the logs. It does not fire for an area that is not deployed or has no pod available; `InstanceAreaUnavailable` covers that. |
| `SparkplugIngestBrokerUnreachable` | warning | In the last 10 minutes, for 10 minutes, sparkplug-ingest has failed to connect to a configured Sparkplug broker. Readiness is deliberately not gated on broker reachability, so the pod looks healthy while that source ingests nothing. | A bad host, a rejected credential or a broker outage all raise it. The sparkplug-ingest log names the source and the reason. Counted in `connect_failures_total`. |
| `SparkplugIngestSubscriptionRefused` | warning | In the last 15 minutes, for 5 minutes, a Sparkplug source has been abandoned and retried because its broker accepted the connection but refused, or never acknowledged, a group subscription. While any group is refused, the source ingests none of its groups and never announces ONLINE. | Compare the broker's access rules for the source's credential with the groups configured for it; the credential most likely may not read one of them. Counted in `subscribe_failures_total`. |
| `SparkplugIngestDroppingData` | warning | In the last 10 minutes, for 10 minutes, sparkplug-ingest has abandoned messages it accepted: their readings or presence transitions were dropped after the retry budget was spent, at once under backpressure, or at shutdown. A Sparkplug Host gets no broker redelivery, so each one is lost. | Check device-management and the message broker, and the sparkplug-ingest log for `Dropping Sparkplug samples`. Counted in `ingest_failures_total`. |
| `SparkplugIngestBackpressureDropping` | warning | For at least 15 minutes, sparkplug-ingest has discarded accepted messages at once because the platform refused new events under backpressure (`ingest_drops_total{reason="backpressure"}`). The message broker and device-management are healthy, the Host stays online, and a clean-session Host gets no redelivery, so each message is lost. | Find the reader of the inbound-events stream that is behind and clear its backlog (see [Backpressure on the ingest path](./observability.md#ingest-backpressure)). `SparkplugIngestDroppingData` also fires here, since backpressure drops count in `ingest_failures_total`; this alert says which cause it is. |
| `SparkplugCommandsUnconfirmed` | warning | For 15 minutes, the number of unconfirmed Sparkplug commands in the last 30 minutes has exceeded 90% of the number published in that window, with at least 20 publishes. Timeouts can include commands published earlier. Sparkplug has no command acknowledgement, so this is how a command path that does not work looks. The commands are recorded as TIMEOUT, not as failed. | Check that the source's credential may publish on the `NCMD` and `DCMD` topics, that `commands.hostRole` matches how the nodes are configured (a node may ignore a host that is not its primary), and whether `commands.confirmWindowSeconds` is shorter than the nodes' reporting delay. Counted in `commands_total{result="unconfirmed"}`. |
| `SparkplugCommandBreakerOpen` | warning | For two minutes, every 20-minute lookback has included a sample of the source's breaker in state 1 (open). It opens when the customer broker drops the Host session within five seconds of publishing a command, which almost always means the credential may not publish on `spBv1.0/<group>/NCMD/+` and `spBv1.0/<group>/DCMD/+/+`. While it is open, commands to that source fail at once as not delivered; the source's telemetry is not affected. | Grant the publish permission on the broker. The alert clears 20 minutes after the last open sample. After its pause (5 minutes, doubling to 1 hour on each re-open) the breaker is half-open, reading 2 in `command_breaker_state`, and closes only when the next command is published without a disconnect, so a source with no commands waiting stays at 2 without extending the alert. The alert names the tenant and the source. |
| `SparkplugCommandResponsesFailing` | warning | For 5 minutes, sparkplug-ingest has counted commands it could not carry through, by `result`: `claim_failed`, `park_failed` and `response_failed` mean command-delivery could not be reached or refused the call; `kv_failed` means the store of commands awaiting confirmation could not be written, so the command was not published; `publish_failed` means a publish may or may not have reached the node. | Check command-delivery and the message broker, and the sparkplug-ingest log. Refusals and unconfirmed commands are outcomes, not faults, and do not count here. Counted in `commands_total`. |

### The leader alerts {#no-leader-alert}

The two `LeaderCountNotOne` alerts are the most load-bearing signal on this whole surface: zero means
nobody is serving that transport, and every device on it is silently unreachable. They fire on a
sum other than one, and they deliberately carry **no `absent()` arm**: a bare `absent()` would page
every instance that does not run the service. A sum over a series that does not exist is empty rather
than zero, so these two alone would stay silent if the series vanished.

That case has its own pair, `Lwm2mIngestLeaderMetricAbsent` and `SparkplugIngestLeaderMetricAbsent`.
They fire when kube-state-metrics reports pods available for the service's Deployment and no replica
exports `is_leader` at all, which means the scrape is broken or the metric is gone while the pods run.
Keying on the Deployment is what keeps them silent where the service is not deployed, was scaled to
zero on purpose, or has no pod available (`InstanceAreaUnavailable` covers that last case). They need
kube-state-metrics, as that alert does. A normal takeover or rollout never fires them, because the
standby replica exports `is_leader` as 0 throughout.

A Sparkplug pod running with its sources unset registers its `is_leader` gauge at initialization,
before it checks whether it has anything to serve, and then never acquires the lease. It publishes the
series reading **0** for the life of the pod, and `SparkplugIngestLeaderCountNotOne` fires on it by
itself. That is deliberate: a transport service with nothing to serve is a configuration to fix, or a
service to leave out of the deployment.

Both services' `is_leader` gauges go up when the replica **acquires** the lease, not when it finishes
building its leadership term. A normal takeover therefore does not read as leaderless while the new leader
rebuilds its state. What hides in that window instead is a leader **stuck** in a build, and on LwM2M
a second gauge names it: see `is_serving` below, and `Lwm2mIngestLeaderNotServing` above.

### Sparkplug ingestion metrics {#sparkplug-ingestion-metrics}

Prefix: `devicechain_sparkplugingest_`.

| Signal | Means |
|---|---|
| `is_leader` | 1 on the lease holder, even while it connects sources, 0 elsewhere. `SparkplugIngestLeaderCountNotOne` fires after two minutes with a sum other than 1. |
| `connect_failures_total` | A configured broker is not reachable. Rising means one source is down while the pod looks healthy. Feeds `SparkplugIngestBrokerUnreachable`. |
| `subscribe_failures_total` | The broker accepted the connection but refused (or never acknowledged) a group subscription, most likely because the source's credential may not read that group. The source stays offline, ingests none of its groups, and retries. `SparkplugIngestSubscriptionRefused` fires on an increase. |
| `birth_recovery_pending` | Nodes whose births could not be registered (most often because the source's `deviceTypeToken` names a device type that does not exist yet) and that are being asked to rebirth. A standing non-zero value is a node, or a source, that is not registering. |
| `birth_recovery_rebirths_total` | Rebirth commands sent to those nodes, with delays doubling from 10 seconds to one minute, then hourly after the fifth request. A climbing series beside a non-zero `birth_recovery_pending` is a registration that keeps failing. |
| `messages_total` | Inbound Sparkplug traffic. A flat line on a live fleet is the symptom of a lost subscription or a dead source. |
| `presence_emitted_total` | Connect/disconnect signals produced. |
| `rebirth_requests_total` | Nodes being asked to re-announce. Steadily rising means a node is failing to resynchronise. The liveness probe's rebirths count here too, so on a fleet with quiet devices expect a steady trickle spread across each `presence.probeSeconds`. |
| `presence_probes_total` | Liveness probes that reached a verdict, by `trigger`: `connect` (the reconciliation run once per broker session) or `periodic` (one per slot of the rotation that visits every node once per `presence.probeSeconds` on a steady session). A probe asks the nodes of the quiet asserted devices it covers to rebirth and marks the devices that do not answer offline; a slot that finds nothing quiet still counts. **On a connected Host the periodic series must rise.** Flat means the probe is not running, and a quiet fleet and a probe that never runs are otherwise indistinguishable. |
| `presence_probe_disconnects_total` | Asserted devices a liveness probe marked offline for not answering a rebirth inside the window, by the same `trigger`. Near zero in a healthy fleet. A standing `periodic` rate means death certificates are being lost between the nodes and the Host. |
| `rebirth_enqueued_total` / `rebirth_dropped_total` | Rebirths the session machine asked for, and the ones its publish queue was too full to take. A drop is a latency signal rather than a failure — the request is re-made on the node's next window — but a standing drop rate means rebirths are going out slower than they are being asked for. Read it against `rebirth_requests_total`, which counts only what reached the wire and is therefore capped by the publisher rather than by demand: **drops while `rebirth_requests_total` climbs to a steady ceiling** is fan-out outrunning a publisher that is otherwise healthy; **drops while it is flat** is the publishes themselves stalling, which points at the broker connection. |
| `unknown_device_dropped_total` | Traffic from identities with no device, with auto-registration off. |
| `decode_errors_total` | Malformed payloads. |
| `ingest_failures_total` | Accepted messages whose readings, or the connect and disconnect transitions their births and deaths assert, were dropped, plus batches of disconnects that presence reconciliation declared and could not store: readings at once while the platform applies backpressure, and either one after the retry ran out (device-management or the broker unreachable, or the platform broker not acknowledging the publish), when the queue of publishes waiting to be retried was full, or while the connection was shutting down. A message split across several events may have stored some of its events. A clean-session Host gets no redelivery, so each one is lost. Feeds `SparkplugIngestDroppingData`. |
| `ingest_drops_total` | `ingest_failures_total` split by why the ingest was abandoned, in `reason`: `backpressure` (the platform refused it because a reader is behind; not retried), `retry_exhausted` (device-management or the platform broker unreachable past the retry budget), `queue_full` (the queue of publishes waiting to be retried was full), `shutdown` (the connection or leadership term was ending), `no_publisher` and `unplaced` (the tenant has no valid shard-group placement; not retried, and not backpressure, so it never feeds `SparkplugIngestBackpressureDropping`). Every drop counts on exactly one reason and on `ingest_failures_total`, which is unchanged. Every reason is exported at zero from start. Feeds `SparkplugIngestBackpressureDropping`. |
| `ingest_samples_shed_total` | DATA readings dropped because a tenant is over its ingest ceiling. A tenant shedding here sends more readings than its tier allows. |
| `tenant_deleted_dropped_total` | Traffic refused because its tenant is being deleted. |
| `samples_too_old_dropped_total` | Readings dropped because their timestamp is more than 366 days before the host received them; the rest of their message is stored. A metric whose value has not changed for that long is dropped from every birth, and a node with no clock set (times near 1970) has all its readings dropped. The service logs a warning naming the device. |
| `commands_total` | Commands the downlink handled, by `result`. Outcomes: `published`, `confirmed`, `confirmed_unchanged`, `unconfirmed`, `superseded`, `rearmed`, `parked`, `drained`; refusals: `refused_disabled`, `refused_breaker`, `refused_expired`, `refused_payload`, `refused_not_allowed`, `refused_metric`, `refused_datatype`, `refused_reboot_gate`; not this service's: `not_served`, `poison`, `claim_lost`, `tenant_gone`; faults: `claim_failed`, `park_failed`, `publish_failed`, `kv_failed`, `response_failed`. Zero until a source enables commands. Feeds `SparkplugCommandsUnconfirmed` (unconfirmed over published) and `SparkplugCommandResponsesFailing` (the five faults). |
| `commands_awaiting` | Published commands waiting for the node to report the requested value. |
| `command_confirm_seconds` | How long confirmed commands took from publish to the node's report. Unconfirmed commands are not observed here. |
| `command_breaker_state` | Per `tenant`, `vpartition` (the tenant's placement lane, 0-63) and `source`: 0 closed, 1 open (commands fail fast), 2 half-open (one command is let through). Feeds `SparkplugCommandBreakerOpen`. |
| `command_breaker_trips_total` | Times a breaker has opened. Even a single opening can trigger `SparkplugCommandBreakerOpen` if the open state is sampled. |

### LwM2M ingestion metrics {#lwm2m-ingestion-metrics}

Prefix: `devicechain_lwm2mingest_`.

| Signal | Means |
|---|---|
| `is_leader` | 1 on the pod holding the lease, from the moment it acquires it. `Lwm2mIngestLeaderCountNotOne` fires when the sum is not 1. |
| `is_serving` | 1 once that pod's CoAP/DTLS read loop is actually running. Read it **with** `is_leader`: the pair is the only thing that separates a leader still rebuilding its registration table from a leader wedged in that rebuild, and every other signal on the pod — readiness, liveness, `is_leader` — is green for both. `is_leader == 1 and is_serving == 0` sustained for longer than a takeover takes is what `Lwm2mIngestLeaderNotServing` alerts on. |
| `active_registrations` / `active_sessions` / `active_observations` | The live fleet as the service sees it. **Watch `active_observations` across a restart** — it is how you see the observation loss described above, and how you see it recover. |
| `registrations_total` / `registration_updates_total` | Devices arriving and keeping their sessions alive. |
| `registration_expiries_total` | Registrations that lapsed rather than deregistering — devices that vanished. |
| `handshake_failures_total` / `auth_errors_total` | Devices failing DTLS, and identities that are not provisioned. |
| `observe_establish_refused_total` | Refused or failed Observe requests and responses without an ongoing observation. |
| `notify_unknown_content_format_total` | A missing or unsupported Content-Format for this observation. |
| `notify_decode_failures_total` | Unreadable or malformed payloads. A malformed TLV body loses all its readings. |
| `notify_records_non_numeric_total` / `notify_records_non_finite_total` / `notify_records_unnamed_total` | The first counts SenML records without a numeric value and TLV leaves outside the supported table. The others count non-finite values and empty names in SenML. |
| `observation_overflow_total` | A registration exceeding the 32-observation cap. Some of its resources are not observed. |
| `telemetry_too_old_dropped_total` | Readings dropped because their time is more than 366 days before the adapter received them; the rest of their Notify is stored. The service logs a warning naming the device. |
| `ingest_messages_shed_total` / `ingest_samples_shed_total` | A tenant over its ingest ceiling, in Notify messages and in readings. |
| `notify_ingest_dropped_total` | Notify messages whose readings were dropped because the platform refused them or could not take them, including while it applies backpressure. There is no retry; the next Notify supersedes what was lost. A Notify split across several events may have stored its leading events. Feeds `Lwm2mIngestDroppingNotifications`. |
| `shadows_reconstructed_total` | Presence rebuilt after a leadership change. A spike is the fingerprint of a failover. |
| `commands_failed_total` / `commands_not_served_total` | Downlink commands that did not land. |
| `command_live_claim_errors_total` | Commands **not carried out** because command-delivery could not confirm them. Each command is confirmed with command-delivery immediately before it reaches the device, and without that confirmation it is never sent. A sustained rate means no LwM2M command is reaching its device: **this is the one to alert on.** The commands are retried, not lost. |
| `commands_stale_dispatch_total` | Deliveries discarded because the platform had already re-armed or re-sent the command. **Not a fault**: each one is a duplicate actuation that did not happen. Expect it to rise after an outage or a failover. |
| `commands_overflow_parked_total{reason}` | Commands set aside in command-delivery for later delivery. `full`: the device's queue was full, so the device is slow to answer. `offline`: it had no live connection. `bind`: it had just connected and its waiting commands had not been delivered yet; **expect a spike after a failover**, when every device reconnects at once. `unconfirmed`: a command ahead of it could not be confirmed. |
| `command_overflow_blocked_total` | Times the adapter had to wait because it could not set commands aside fast enough. It rises only while command-delivery is slow or unreachable, and then every LwM2M command waits. |
| `command_drain_turns_total` | Drain turns run, each delivering at most 4 of one device's set-aside commands. A rising rate while `commands_overflow_parked_total` stays flat means backlogs are being worked off. |

### Edge agent metrics {#edge-agent-metrics}

Prefix: `devicechain_edge_`.

| Signal | Means |
|---|---|
| `uplink_connected` | 0 means the site is buffering. |
| `spool_oldest_age_seconds` | **The primary backlog signal.** How far behind the agent is, in wall-clock terms. |
| `spool_used_bytes` / `spool_limit_bytes` | How close the spool is to dropping. |
| `dropped_total` | **Data has been lost.** Oldest events evicted to make room. Any increase is real loss. |
| `forward_errors_total` | Forward attempts that failed; the event stays buffered for redelivery. |
| `received_total` / `forwarded_total` | Throughput in and out. |
| `malformed_total` | Events discarded as unforwardable rather than blocking the queue behind them. |
| `tenant_mismatched_total` | Device publishes naming a tenant other than `uplink.tenant`. They are not spooled or forwarded. |
| `body_credentials_stripped_total` | Credential members removed from event bodies before forwarding. The device should stop sending them. |
| `refused_total{reason}` | **Events refused for this gateway.** `not_gateway_child`: the platform refused an event because its device is not assigned to the gateway or does not exist. `gateway_self` and `invalid_device_token`: the agent would not send it. `over_ceiling`: the platform shed the event at the tenant's ingest ceiling. `other`: a reason this version of the agent does not know. Any increase needs attention; see [gateway identity](#gateway-identity). |
| `commands_refused_total{reason}` | The agent can report non-delivery for `device_mismatch`, `device_replaced` and `inbox_full`. Other refusals send no reply. `another_store` (a different command store) and `device_replaced` (the device was replaced) appear only after the first refusal of that kind. `inbox_full`: the on-box command inbox reached `commands.inboxMaxBytes`, and an older command is never evicted to make room, so commands are not getting through to this site's devices. This is the one to act on: devices are not draining their commands, or the limit is too small. `bad_envelope`, `device_mismatch`, `too_large` and `gateway_self`: the platform sent a command the agent cannot act on (malformed, naming another device, over 256 KiB, or addressed to the gateway itself); expect 0, and a rise is a platform-side fault. `forged` and `token_reused`: something other than the agent wrote to the agent's command subject, or reused a command token for another device; a local MQTT client is the usual cause. Expect 0. |
| `command_responses_refused_total{reason}` | Command answers from a local device that the agent would not forward to the cloud. Every reason is present at 0. `duplicate` is routine noise: the device answered a command the agent had already settled, and the agent replays its recorded answer instead. `unknown_command` follows a replaced or wiped data directory, or an answer for a command this agent never held. The rest mean a misbehaving device or a local client: `not_owner` (answering another device's command), `not_dispatched` (answering a command the agent never handed it), `nonce_mismatch` (quoting the wrong dispatch), `undecodable`, `bad_subject` and `forged` (not written by this agent). Sustained non-`duplicate` refusals leave commands unanswered until they time out. |
| `command_inbox_depth` | Commands durable on this box and not yet delivered or expired, refreshed on the agent's periodic sweep. It should return to 0 between commands. A depth that stays up while `uplink_connected` is 1 means local devices are not taking their commands; the depth reaching the inbox limit is what produces `commands_refused_total{reason="inbox_full"}`. |
| `accepted_total` / `awaiting_accept` | With `retireOn: accept`: events the platform said it holds, and events published and still waiting for its answer. A rising `awaiting_accept` with no `accepted_total` means the platform is not sending acceptances. |
| `over_ceiling_total` / `unaccepted_total` | With `retireOn: accept`: events the platform shed at the tenant's ingest ceiling (each kept and offered again), and events offered again because no answer arrived in time. |
| `keyless_retired_total` | With `retireOn: accept`: events whose payload is not a JSON object. They carry no idempotency key, so the platform cannot acknowledge them; the agent retires them when the broker confirms the publish, and counts each here. |
| `shed_total{class}` | Buffered events the agent deleted on purpose to stay under its shed threshold. `safety` stays at 0. |
| `refused_kept_total` / `refused_unmatched_total` | Refused events written to `refused-events.jsonl` / refusals whose event was no longer held on the box (the platform's `failed-events` record has it). |
| `uplink_inflight` | Publishes waiting for an acknowledgement, at most 64. Staying at 64 while a backlog drains is normal. |
| `local_auth_enabled` | 0 means the site's MQTT listener requires no credential. |
| `industrial_active` | Only with `industrialReads.enabled`: 1 while a [reading plan](#read-equipment) is being read, 0 when there is none or it is stopped. |
| `industrial_spool_paused` | Only with `industrialReads.enabled`: 1 while the spool is too full for readings of equipment, so none are taken. |
| `industrial_readings_total` / `industrial_faults_total` | Only with `industrialReads.enabled`: readings written to the spool / reads, connections and writes to the spool that failed. No value is stored for a failure. |

## Validation limits {#what-is-not-validated}

Two limits on how these services are validated:

- **No shipped rig exercises a real Sparkplug fleet.** Nothing in the project drives a third-party
  edge node or broker end to end. Sparkplug behaviour is covered by tests against the platform's own
  implementation.
- **The LwM2M path is the better-validated of the two.** It is exercised against an independent
  third-party LwM2M client stack, reading its verdicts from the server side so a client that
  misbehaves cannot manufacture a pass. That suite runs on a schedule and is advisory rather than a
  release gate.

The edge agent is covered by its own tests and has no in-cluster deployment validation. Pilot a first
agent rollout at one site before it becomes a fleet.

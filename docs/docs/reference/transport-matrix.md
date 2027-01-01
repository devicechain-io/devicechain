---
sidebar_position: 2
title: Transport Capability Matrix
---

# Transport Capability Matrix

This page shows what each transport does today, in each direction, and names the gaps.

:::info The code is the source of truth
The prose on this page is maintained by hand against the implementation, so it can fall behind. The
symbols in the device-transport table and in the LwM2M operations table are different: they are
generated from a conformance suite that drives a real instance with clients somebody else wrote
(Eclipse Paho, Eclipse Leshan, Eclipse Tahu and curl), and every filled circle in them names checks
that passed against a recent build, each shown to fail on a planted defect first.
Where it and your instance disagree, your instance is right. Every claim below was read from the
service that implements it, not from a design document; anything that could not be established that
way is marked as such rather than filled in. A cell that overstates what the platform does is a bug
in this page — please [report it](../getting-help.md).
:::

## How to read this page

Every capability is in one of three states, and there is no fourth:

| | | |
| --- | --- | --- |
| ● | **Full** | Implemented, with no limitation specific to this direction. Ordinary caveats that apply to the whole transport are in its notes. |
| ◐ | **Partial** | Implemented, and something specific is missing. The note says what; read it before you design around the row. |
| ○ | **None** | Not implemented. Where that is a deliberate decision rather than unfinished work, the note says so — the two are very different things to plan against. On **Write**, the note also says what becomes of a command you issue anyway, because that differs from row to row. |
| — | **Not applicable** | The direction has no meaning for this row. It is not a synonym for "none", and it never stands in for "unknown" or "planned". |

One rule separates ● from ◐, and it is applied to every row on this page. A direction is ◐
whenever the platform can lose, truncate or refuse something **without telling anyone**, even where
the transport as a whole is the most complete one here. ● is reserved for a direction with no such
hole. That is the only reason HTTP ingest is `●` for Subscribe and the platform broker is not: over
the tenant's ingest limit, HTTP answers the publisher `429`, while the broker path drops the message
after the device has already been PUBACKed, and nothing reaches the publisher.

HTTP command pull and LoRaWAN integration downlink are declared `◐` with `basis: "prose"`
in the conformance spec: their support and limitations are described below, but the recorded rig
run did not measure them.

Directions are named from the platform's point of view:

- **Read** — the platform asks a device for a value and gets the answer in that exchange.
- **Write** — the platform sets a value on a device, or tells it to act.
- **Subscribe** — the device sends readings without being asked each time.

`—` never appears in the device-transport table. All three directions are meaningful for every
device transport, so **None** there is always a real answer to a real question.

## Device transports

How devices reach the platform, and how the platform reaches back.

{/* conformance:table device-transports */}

| Transport | Read | Write | Subscribe |
| --- | :---: | :---: | :---: |
| [MQTT](../guides/connecting-a-device.md#mqtt) (platform broker) | ○ | ◐ | ◐ |
| [HTTP](../guides/connecting-a-device.md#http) | ○ | ◐ | ● |
| MQTT (external broker) | ○ | ○ | ◐ |
| [Sparkplug B](../concepts/sparkplug.md) | ○ | ◐ | ◐ |
| [LwM2M](../concepts/lwm2m.md) | ◐ | ◐ | ◐ |
| [Inbound integrations](../guides/inbound-integrations.md) (LoRaWAN network server, webhook) | ○ | ◐ | ◐ |

The MQTT 5 QoS 0 listener is Preview code and is not deployed in this release. Devices keep using the platform broker endpoint in the table. Leave the chart value `brokerAdmin.mqtt5Preview` at its default, `false`; it only sets up the broker-admin job's topology and does not deploy a listener.

### MQTT — the platform broker

The default path, and the most complete one. The broker is the MQTT server built into NATS, so
there is no separate broker to run. Devices outside the cluster reach it over TLS on port 8883, once an
operator has switched that on; see [Connecting devices from outside the cluster](../deployment/connecting-from-outside.md).

- **Subscribe ◐** — the device publishes to its own events topic, and the broker captures the
  message durably before any platform code sees it. Authentication happens at the broker:
  the connection is authenticated and bound to that one device's subjects, and the pipeline checks
  that the event's device is the one the topic names. The event carries no credential of its own,
  and one that includes it is refused.

  There is one hole, and it is why this is not `●`. A message that arrives while the tenant is
  over its **ingest ceiling, counted in readings,** is acknowledged to the broker and dropped. The
  device was PUBACKed when the broker captured it, so nothing tells the publisher; this transport has no
  `429` to send. If your fleet can burst past its limit, size it against the limit rather than
  relying on the device being told to slow down, which it is not.

  The device is not told either when the platform itself is refusing new events (see
  [backpressure on the ingest path](../deployment/observability.md#ingest-backpressure)).
  The broker has already acknowledged the device, so the message is not refused: it waits in the
  capture stream until the pipeline accepts events again. If the refusal lasts long enough to fill
  the capture stream, its oldest messages are discarded. `JetStreamDurableStalledBehindStream` reports
  that while the pipeline is not reading the capture stream, and `JetStreamDurableLostUnread` once it
  reads again.

  The same happens with no refusal at all when `event-sources` simply falls behind the devices' rate under
  sustained load. In one load test of combined HTTP and MQTT traffic on a default install, with no broker restart,
  the capture stream filled, and about 7 to 13% of the MQTT traffic, all of it acknowledged, was lost. `devicechain_<area>_jetstream_consumer_unread_skipped_total`
  counts it, `JetStreamDurableLostUnread` alerts on it, and `JetStreamCaptureBacklogGrowing` and
  `JetStreamCaptureBacklogWillOverflow` warn before the stream is full.

  A third hole is the capture stream's own leader election. The broker hands each QoS 1 publish
  to the capture stream with no reply, independently of the device's PUBACK. If the stream changes
  leader, at any load, the publishes that arrive while it has none, several seconds, are stored
  nowhere. A broker roll restarts every server, the leader among
  them, so every roll, including the ones an upgrade makes, opens this window. In a 12,000 events per
  second test one such change lost about five seconds of events; in an upgrade rehearsal with four
  devices sending 20 messages a second between them, 11 of 11,262 acknowledged messages were lost
  during the broker restarts. `JetStreamCaptureLeaderChanged` reports a change during active ingest.
  `MqttCaptureGapSuspected` reports a positive estimate from the broker's MQTT message-store and
  capture sequences. Use the time of the change to check your devices' own records.

  The instance setting `infrastructure.nats.mqttFailClosed` (off by default) closes the second
  and third holes for QoS 1. With it on, a QoS 1 PUBACK means the platform holds the message: the
  platform reads QoS 1 events, command responses and device reports from the broker's own message
  store. A full store refuses the publish, and one whose leader is changing does not acknowledge
  it, so the device gets no PUBACK and sends it again. QoS 0 publishes keep the behaviour above, and a message
  over the tenant's ceiling is still dropped after its PUBACK. `dcctl bootstrap` and `dcctl upgrade`
  turn it on with `--mqtt-fail-closed`. See
  [quality of service](../guides/connecting-a-device.md#quality-of-service) and
  [fail-closed MQTT](../deployment/observability.md#mqtt-fail-closed). It is off by default in 1.0, and the ceiling with it on is lower. A full store refuses publishes, and store pressure backs off new device connections at 80% fill until it falls below 60%. This does not remove the separate broker-memory/OOM limit; the measured ceiling and the loss bounds with it off are under [quality of service](../guides/connecting-a-device.md#quality-of-service).
- **Write ◐** — commands are delivered, but delivery is **live-only and unacknowledged**. A
  publish reaches a device that is connected and subscribed at that instant. The broker does not
  hold it for a device that is not, and nothing tells the platform whether the device received
  it. There is deliberately no `DELIVERED` state: confirming delivery separately from a response
  would need an acknowledgement this transport does not provide. A command is complete when the
  device answers it — see
  [responding to a command](../guides/connecting-a-device.md#responding-to-a-command).
- **Read ○** — there is no platform-initiated request/response primitive. You can express a read
  as a command whose response carries the value, but that is a vocabulary you define on the
  device profile, not something the transport provides.

- **Client certificates.** Instead of a token or password, a device can authenticate with an X.509 client certificate presented in the TLS handshake, with the MQTT username `{tenant}:@x509` and normally no password. When you renew with a new key, enable key changes on the profile and send the proof signed with the current key as the password. The certificate must chain to a [trust anchor](../concepts/device-certificates.md) the tenant added, either pinned to a device's credential or accepted by a certificate profile that registers the device on its first connect. The limits are stated plainly: a CA with name constraints is refused, the platform can fetch CRLs on a schedule from URLs you configure, and the optional per-anchor OCSP check is off by default and does not yet end live sessions (upload a CA's revocation list or revoke a certificate by fingerprint, which also ends the open sessions it affects, disable the credential or the anchor to end sessions without revoking a certificate, and use short-lived certificates). In the Console, certificate provisioning profiles can opt in to [in-place certificate renewal](../guides/device-x509.md#renewal). Renewal requires MQTT and an anchor with OCSP disabled. Grace can allow renewal after expiry and never extends authentication. The C# SDK and the Unity package can present a client certificate. See [Connecting with a certificate](../guides/device-x509.md).
- **Gateways.** A device can front other devices. The [edge agent](../deployment/edge-services.md#gateway-identity) signs in as a gateway device and publishes each device's events in the [gateway namespace](./device-protocol.md#gateway-namespace). The platform accepts an event only for a device assigned to that gateway, and refuses any other loudly (the reason `NotGatewayChild`, a counter, and a notice to the gateway) rather than letting the broker acknowledge it and drop it. [Commands to devices behind the edge agent](../deployment/edge-services.md#agent-commands) are a Preview and off by default: turn them on with `commands.enabled` in the agent's configuration. Control claims do not cover them, so a tenant that enforces claims cannot send commands this way.

### HTTP

A `POST` endpoint for the same JSON event body, plus opt-in command polling.

- **Subscribe ●** — `POST /{instanceId}/{tenant}/events` returns:
  - `202` once the event is stored in the platform's inbound stream, with an `X-DC-Event-Id` receipt header;
  - `401` if the check confirms an unknown tenant or rejects the credential. If the check is inconclusive, you may get `202` and the event may still be refused later;
  - `400` on a body that is not JSON or is JSON the platform refuses (the latter with a JSON Pointer to the offending value in the JSON body), or a syntactically invalid tenant;
  - `404` when the instance id in the path is wrong;
  - `429` when the tenant is over its message or reading limit. This is checked before
    backpressure, so a tenant over its own ceiling gets `429`, never the backpressure `503`;
  - **`503` with a `Retry-After` header when the platform is applying backpressure**: it is
    refusing new events so that they cannot push out events a consumer has not processed yet (see
    [backpressure on the ingest path](../deployment/observability.md#ingest-backpressure));
  - **`500` when the event was dropped because its message could not be built** (a credential it presented could not be sealed, or the event could not be encoded). It was not stored and a retry fails the same way, so it is terminal; `total_msg_build_dropped` counts it by cause;
  - **`503` without a `Retry-After` when the event could not be handed to the stream.**

  Retry on `503`: it is the platform telling you, on the only transport that can, that your data
  may not have landed. A `503` with a `Retry-After` means the event was certainly not stored, so
  wait that long and send it again. A `503` without one means the publish failed, and if it
  failed after the stream had stored the event, a retry stores it twice, unless the event carries an
  `altId` and an `occurredTime` (see
  [quality of service](../guides/connecting-a-device.md#quality-of-service)). A `429` also means the
  event was not accepted; it carries a `Retry-After` header, so back off and retry. `202`, `400`,
  `401` and `404` are terminal for that request.
- **Write ◐ / Read ○** — commands are available through opt-in
  [HTTP command pull](../concepts/commands.md#http-command-pull). Set the device type's
  `commandChannel` to `HTTP_PULL`; the device polls for commands, acknowledges receipt and
  sends its response over HTTP. Commands wait for a pull and remain subject to their expiry.
  This channel does not carry configuration or managed update assignments, and there is no
  platform-initiated read primitive.

  `PUBLISH` remains the default command channel. With that setting, commands are published
  rather than held for an HTTP poll; an HTTP-only device with no subscriber does not receive
  them, and they time out.
- The ingest listener terminates plain HTTP and has no transport authentication of its own;
  event credentials ride in the event body, while command pull uses a bearer access token. Where you need TLS, it comes from whatever fronts the
  service.

### Self-registration {#self-registration}

Use HTTPS to register a device with a provisioning secret. For local tests only, `dcctl device register --insecure-plaintext` allows HTTP and exposes the secret to anyone on the network path.

| Door | Registers a device? |
| --- | :---: |
| HTTPS, `POST /api/device-management/provisioning/{tenant}/register` | yes |
| MQTT on the platform broker, with a client certificate and a certificate profile | yes, on first connect |
| MQTT, any other way | no |
| HTTP event ingest, Sparkplug B, LwM2M | no |

- A device presents a provisioning profile's key and secret, its serial number and a credential it made up, and receives its device token and MQTT client id. See [Device self-registration](../guides/device-self-registration.md) and [the endpoint contract](./device-protocol.md#self-registration).
- **There is no registration by connecting over MQTT with a secret.** The broker authenticates a credential that already exists. The exception is a device with a client certificate: a [certificate profile](../guides/device-x509.md#registration) registers it on its first connect, with no secret and without this endpoint.
- It needs the instance's API ingress, and it is rate limited per client address and per tenant, answering `429` with `Retry-After`.
- Sparkplug B and LwM2M create devices through their own auto-registration setting, which is separate and does not use provisioning profiles.

### MQTT — an external, operator-owned broker {#external-mqtt-broker}

The platform can also act as a client on a broker you already run, to ingest from it.

- **Subscribe ◐** — it works, but four things are missing, and all of them matter beyond a lab:
  - the connection is plaintext (no TLS);
  - it presents no broker credentials;
  - it is at-most-once in effect;
  - a message refused for being over a limit, or while the platform is applying backpressure, is
    dropped, with nothing sent back to the publisher.

  Prefer the platform broker unless you specifically need to read from an existing one.

  The at-most-once point matters if you are choosing a QoS on your own broker. The platform
  subscribes at QoS 1, so the loss is not in the subscription. The session is not persistent and
  the decode hand-off is in memory, so a message the platform has taken from your broker and not
  yet published is gone if the process restarts. Raising QoS on your side does not change that,
  and the platform makes no durability claim about a broker it does not own.

  How much can be gone is bounded: the messages queued for decode or being decoded (up to 105),
  plus the events waiting for the platform broker's acknowledgement, which is at most
  `externalMqtt.publishWindow` (128 by default). A stop that lets the platform finish, such as a
  rolling update or a handover of the source to another pod, waits for those to be stored first.
  A publish that fails is counted on `total_msg_publish_failed` and logged; it is not retried.

  After your broker restarts or the connection drops, the platform reconnects and subscribes
  again on its own. A broker that refuses the subscription — at startup or after a reconnect,
  for example because an ACL change denies the topic — stops the **whole event-sources service**
  with an error, rather than leaving it connected and ingesting nothing. That includes ingest from
  the platform broker and HTTP, not just this source: the service restarts and keeps failing until
  the broker grants the subscription again.

  **One pod reads each source, under a client id of its own.** The platform connects to your
  broker as `devicechain:<instance>:<source>:<pod>`. The platform may replace special characters in `<source>`
  and add a short suffix to keep IDs distinct. This way, two instances, two sources or two
  `event-sources` pods never share a session. A broker keeps one session per client id and drops
  the older connection when a second arrives, and the single shared id that earlier releases used
  lost messages that way. However many `event-sources` pods run, only one reads a given source at
  a time, because nothing on this path can tell a message delivered to two pods from two messages.
  The others connect nothing for that source and stand by, and still serve everything else. If
  your broker's ACL, allowlist or client-id rule matches on the client id, allow ids that begin
  with `devicechain:`. The id is longer than 23 characters, the shortest limit MQTT requires a
  broker to accept, so a broker that enforces that limit refuses it.

  - **Handover.** A pod that stops releases the source as it goes, and another pod connects
    within about two seconds. After an abrupt loss (a node failure, a `SIGKILL`, an
    out-of-memory kill), the source is unread for about 30 seconds plus the time to reconnect.
    Your broker does not keep what it delivers in either gap, because the session is not
    persistent.
  - **A pod that takes a source over and cannot connect** logs why, releases the source and
    tries again every 15 seconds. It does not stop the service. If your broker refuses its
    subscription, the service stops, as described above. The pod that reads a source when the
    service starts still fails that start on either, as before.
  - **Scaling does not spread the load.** Adding `event-sources` pods adds standbys, not readers
    of an external source.
  - **Watch it.** `devicechain_eventsources_external_mqtt_owner{source}` is 1 on the pod reading
    the source and 0 on the others. The `ExternalMqttSourceNotReadByOnePod` alert fires when a
    source has been read by no pod, or by more than one, for two minutes.
  - **Overlap.** A pod that loses the source while it is still connected drops what it is still
    delivered, and counts it in `devicechain_eventsources_total_msg_not_owner{source}`, rather
    than storing it. The window in which two pods can both store a message is a fraction of a
    second, not the 30-second lease.
- **Write ○ / Read ○** — this integration is ingest only. A command issued to a device that
  arrives this way behaves exactly as it does for HTTP above: published, `SENT`, then `TIMEOUT`.

### Sparkplug B

For brownfield fleets already speaking Sparkplug to their own broker.

- **Subscribe ◐** — NBIRTH/NDATA/DBIRTH/DDATA are decoded, including alias tables and sequence
  tracking, and BIRTH/DEATH drive authoritative presence rather than presence inferred from a
  timeout. What keeps it from `●`: **only numeric metrics become measurements**. A boolean,
  string, byte-array, DataSet or Template metric produces no reading. You can track these skips
  in `samples_skipped_total` with `reason="non_numeric"`. If your fleet's interesting signals are booleans — a run
  flag, a fault bit — you will see a device that is authoritatively online and reporting nothing.

  While the platform is applying backpressure (see
  [backpressure on the ingest path](../deployment/observability.md#ingest-backpressure)), readings
  are dropped without a retry and counted. BIRTH and DEATH are still accepted, so presence stays
  correct.
- **Write ◐: opt-in, confirmed by report.** With a source's `commands.enabled` set, a command to a
  Sparkplug device is published as an `NCMD` or `DCMD` on the Host Application's session, and is
  confirmed when the node later *reports* the requested value. Sparkplug has no command acknowledgement,
  so a command the node does not report ends as `TIMEOUT`, not as a failure. It is off by default and
  enabled in the source's settings (`dcctl bootstrap` and `dcctl upgrade` take them with `--sparkplug-source`); see [Sparkplug commands](../concepts/sparkplug.md#commands). With it
  off, a command to a Sparkplug device ends as `FAILED`, undeliverable, with two qualifications:
  - **The verdict is normally prompt, but not synchronous with the enqueue.** Enqueueing a command
    triggers an immediate dispatch attempt for that device. When it is the device's only queued
    command, the presence gate fails it right away. If the device already has other commands
    queued, that attempt stands down and the verdict lands on the next delivery sweep, which
    runs every 30 seconds by default (configurable between 5 and 300).
  - **It requires the presence gate to be configured.** The presence gate is the check that
    withholds or fails a command based on what the device's transport reports about it. It needs
    the cross-service secret and a `device-state` endpoint. Without either, it is off — it logs
    that at startup — and the command dispatches like any other and ends as `TIMEOUT` instead.
- **Read ○** — same reason.

What the platform publishes on Sparkplug beyond that: with commands enabled, the `NCMD` and `DCMD` of the
commands you send, at QoS 0 and unretained; always, an internal `Node Control/Rebirth` `NCMD`, issued by
the Host Application's own session tracking to repair a sequence gap.

The Host Application does publish its own `STATE` message on `spBv1.0/STATE/{host_id}`, retained
and at QoS 1: when it connects, when it stops cleanly, and as its Last-Will if it dies. That is the
Sparkplug Host birth/death contract, and edge nodes read it.

:::warning Broker ACLs must allow the platform's `STATE` publish
If you write broker ACLs, grant the platform's client publish on `spBv1.0/STATE/{host_id}`. Deny it
and the host session is **broken from the first connection**.
:::

:::caution Sparkplug device identity is established at the broker, not per device
A Sparkplug device's identity comes from the topic it published on, so the per-event
device-authentication mode does **not** stop one publisher on your broker from sending under
another device's identity within the same tenant. Across tenants this cannot happen: tenancy is
fixed by the broker connection a message arrived on, never by anything in the message. Separation
within a tenant is enforced on *your* broker, with per-client credentials and topic permissions.
Size that before pointing a shared broker at a tenant.
:::

### LwM2M

For constrained devices over CoAP/UDP with DTLS.

- **Read ◐** — implemented as a device command, and the response body comes back. The limitation
  is that a body over **8 KiB is truncated** and the response is still reported as a success.
  "Capped" is the wrong mental model: nothing is refused and nothing marks the result as partial,
  so a large resource read comes back looking whole.
- **Write ◐** — a **single scalar resource** at a time. Writing an object instance, writing
  several resources in one operation, and partial update are not supported. Values are capped at
  8 KiB.
- **Subscribe ◐** — Observe works, but **only SenML-JSON notifications are decoded**, and of those
  **only numeric resources become measurements**. A boolean-primary object yields no telemetry at
  all — the same limit Sparkplug has.

  Size this up front: a conformant **LwM2M 1.0-only** client cannot produce SenML, so it
  correctly refuses the Observe. Such a device still registers, drives presence and accepts
  commands, but reports **no telemetry at all**. Decoding the older TLV format is the follow-up
  that closes this.

  Observed objects are restricted to a built-in allowlist that is not configurable, capped at 32
  observations per registration. Observations **do not survive a leader failover**: presence is
  reconstructed, and telemetry is re-established only as each device's registration renews.

  While the platform is applying backpressure (see
  [backpressure on the ingest path](../deployment/observability.md#ingest-backpressure)), a
  notification is dropped and counted, and the next one replaces it. Registration and
  disconnection are still accepted, so presence stays correct.
- Commands to a sleeping device are held durably and drained when it next checks in, recorded
  as `PARKED`. This is the one place a command the transport has already tried to deliver is kept
  for the device instead of being lost. It is not the platform's only hold: for every transport —
  MQTT included, when the broker itself reports device presence — a command whose device the
  transport asserts is absent is withheld as `HELD` before it is published, and released when
  presence returns. See
  [commands to a device that is away](../concepts/commands.md#commands-to-a-device-that-is-away).

#### LwM2M operations in detail

{/* conformance:table lwm2m-operations */}

| Operation | | Notes |
| --- | :---: | --- |
| Read | ◐ | CoAP GET; the body is returned as the device sent it, in the device's own content format (base64 when it is not text, as TLV is); a response over 8 KiB is silently truncated and still reported successful |
| Write | ◐ | Single scalar resource, replace only |
| Execute | ● | With or without arguments. A raw Execute of the Device object's Factory Reset resource (`/3/0/5`) is refused with `COMMAND_DESTRUCTIVE_REFUSED`; a confirmed named operation is planned |
| Reboot (`lwm2m.reboot`) | ● | A named command that Executes the Device object's Reboot resource; takes no parameters |
| Read device information (`lwm2m.readDeviceInfo`) | ◐ | A named command that reads the Device object's manufacturer, model, serial number, firmware version and battery level, and lists the resources the device did not have. Text/plain and LwM2M TLV answers are decoded |
| Device-information harvest | ◐ | On registration the same resources are read once and recorded as client attributes; at most once an hour per device, and it never delays registration or telemetry. Text/plain and LwM2M TLV answers are decoded |
| Observe | ◐ | SenML-JSON only; numeric resources only; fixed object allowlist; 32 per registration |
| Discover | ○ | Not implemented |
| Create | ○ | Not implemented |
| Delete | ○ | Not implemented |
| Write-Attributes | ○ | Not implemented — notification bands cannot be set from the platform |
| Bootstrap | ○ | Not implemented; a Bootstrap server is planned |

The two device-information cells remain `◐` because the recorded conformance run measured the
older text/plain-only implementation and its TLV limitations. The current implementation decodes
TLV too, but that change has not been measured by a new rig run; the recorded results and limit
checks have not been changed. This does not add TLV decoding to Observe.

During the DTLS handshake, each device uses a pre-shared key or, if enabled, a registered
X.509 client certificate (Preview). Raw public keys are planned.

### Inbound integrations {#inbound-integrations}

A network server such as ChirpStack or The Things Stack, or any system that can `POST` JSON or bytes,
forwards a device's data to a tenant's [integration](../guides/inbound-integrations.md). The device
never connects to DeviceChain.

- **Subscribe ◐** — the platform stores the decoded values the sender supplies, as ordinary
  measurements. What keeps it from `●`: a message that arrives while the tenant is over its ingest
  allowance is answered `202` and dropped, because a refusal would lose it anyway and some network
  servers suspend a webhook that is refused. The sender is therefore not told. Without an applicable
  profile decoder, an uplink with nothing decoded in it is acknowledged and stores nothing, and is counted. `IntegrationShedAccepted` and
  `IntegrationUndecodedHigh` report both.
  A [payload decoder](../guides/payload-decoders.md) written on the device profile can decode the raw
  frame in the platform instead; it decodes live uplinks from v1.2.
- **Write ◐ / Read ○** — optional
  [LoRaWAN downlink](../guides/inbound-integrations.md#lorawan-downlink) queues commands
  on ChirpStack v4 or The Things Stack v3. To queue commands for a generic integration, enable
  `functionalAreas.outbound-connectors.config.lpwanDownlink.enabled` and link the integration to
  a published `lorawan_downlink` connector with `networkServer: "webhook"`. An unconfirmed
  downlink reports queue acceptance. A confirmed downlink waits for the device's acknowledgement. A webhook downlink needs the device to have a `lorawan.deveui` alias; a confirmed send also needs `{{correlationId}}` in the connector's templates and a matching acknowledgement.
  With the adapter disabled, a command issued to a device that last reported
  through an integration **is accepted, and then fails** at the next delivery sweep with
  `COMMAND_TRANSPORT_UNSUPPORTED`, instead of waiting until it expires. The failure is final.
  With the adapter enabled, an integration without a usable network-server link is refused by
  the adapter as not sent. A
  device that has never reported has no recorded transport, so its commands are dispatched, and
  expire, until it first reports. Because the recorded transport is the last one the device reported on, a device that also
  sends over MQTT is commanded again once it has.

## Outbound connectors

Where the platform sends data when a rule fires. A connector is a one-way sink with no device
directions, so **Read** and **Subscribe** are `—` rather than `None`.

| Connector | Read | Write | Subscribe | Notes |
| --- | :---: | :---: | :---: | --- |
| `httpCall` webhook | — | ● | — | `POST` only; a non-`POST` method is refused |
| `publish` → MQTT | — | ● | — | QoS 0/1/2; username + secret; `tcp`, `mqtt`, `ssl`, `tls`, `mqtts`, `ws`, `wss` URLs; **no TLS settings** — see below |
| `publish` → Kafka | — | ● | — | TLS; SASL `PLAIN`, `SCRAM-SHA-256`, `SCRAM-SHA-512` |
| `publish` → AWS SNS | — | ● | — | Static per-tenant credentials only |
| `publish` → AWS SQS | — | ● | — | Static per-tenant credentials only |
| `publish` → Google Pub/Sub | — | ○ | — | **Not available** — refused at write, see below |

Unlike Kafka, which has a real `tls` toggle, the MQTT connector config has **no TLS fields of any
kind**, and it rejects unknown keys, so there is nothing to author. TLS happens only implicitly,
when you give the broker an `ssl://`, `tls://`, `mqtts://` or `wss://` URL. The connection is then
verified against the public trust store and the host the URL names, with no way to supply a CA, a
client certificate, or a verification setting.

The two AWS connectors deliberately require a static access key and **will not** fall back to the
ambient IAM identity of the pod they run in. That separation exists so the platform's own cloud
identity is never borrowed to make a tenant's call.

Every connector destination is checked when the connection is made, and one that resolves to a
private or cloud-metadata address is refused unless an operator has explicitly allowed that
address — see
[where a connector may send](../concepts/outbound-connectors.md#destinations).

:::warning A Google Pub/Sub connector is refused rather than accepted and never sent
`gcp_pubsub` is a recognized connector type, but it has **no delivery implementation** in this
release. Creating a connector of that type, updating one to it, or publishing one is refused with
the error code `UNSUPPORTED`. A connector of that type stored by an earlier release is still
dead-lettered as unsupported if a `publish` targets it — recognized but not executable, never
silently dropped.
When it ships, it will authenticate with a credential stored on the connector, as the AWS
connectors do, never with the pod's identity.
:::

`updateConnector` refuses a stale `expectedUpdatedAt` with `errors[*].extensions.code` set to `STALE_WRITE`. Nothing is written; the message remains "connector was modified by another writer; reload and try again". The code is not specific to connectors: every stale write in every service carries it, dashboards included. `CONFLICT` continues to mean a uniqueness collision. Classify by code rather than message text. The console keeps unsaved edits and shows a localized hint to copy them before reloading, then reapply them and retry saving.

Separately from connectors, [notification channels](../guides/notification-channels.md) reach
people rather than systems, over SMTP and webhook.

## Not available

These are named explicitly because, from outside the platform, "absent from the list above" and
"asked for and answered no" look the same — and only one of them is worth waiting for.

| | |
| --- | --- |
| WebSocket device ingest | Not available. Named as planned in the [introduction](../intro.md). |
| CoAP outside LwM2M | Not available. CoAP reaches the platform through [LwM2M](../concepts/lwm2m.md) and not otherwise. |
| Registering or renewing a client certificate over LwM2M | Not available. An LwM2M device can authenticate with a certificate that is already registered: see [LwM2M devices with a client certificate](../deployment/edge-services.md#lwm2m-certificates). |
| Client certificates over HTTP | Events only, on an [HTTPS address of its own](../guides/device-x509.md#https) that is off by default (Preview). Everything else over HTTP uses a token or basic credential. |
| Raw NATS as a device transport | Not available. A device credential authorizes an MQTT connection, and there is no NATS-native device client. |
| Sparkplug command egress (`DCMD`) | Available when a source enables it, confirmed by the node reporting the value rather than by an acknowledgement, which Sparkplug does not have — see [above](#sparkplug-b). |
| Industrial fieldbus protocols — OPC-UA, Modbus, BACnet | Not available as platform transports. The supported shape is a local gateway on the plant network that forwards over MQTT or HTTP. For **Modbus TCP** and **OPC UA**, `dc-edge-agent` can be that gateway: it [reads registers and nodes](../deployment/edge-services.md#read-equipment) (Preview, off by default, read-only), stores them durably across a WAN outage, and forwards over MQTT. For BACnet and serial Modbus, **nothing the project ships speaks them**; you supply the protocol translation. |

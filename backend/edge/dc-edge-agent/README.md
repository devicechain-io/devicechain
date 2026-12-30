# dc-edge-agent

The DeviceChain **durable store-and-forward edge agent** (ADR-068 Tier 1).

A small standalone binary that runs on an edge box (industrial PC, gateway, small
VM) at a site. It terminates the golden MQTT device path **locally** — so the
device→edge link is always up — buffers telemetry, and forwards it to a cloud
DeviceChain Instance. It is **not** the platform: no Kubernetes, no Postgres, no
NATS cluster, no GraphQL, and it runs no rules. Its whole job is: terminate local
device MQTT → durably capture → forward to the cloud.

It is built from `backend/core` plus two libraries already in the platform's dep set
(`nats-server/v2` as the embedded local broker, `paho.mqtt.golang` as the cloud
uplink), so it is mostly assembly of existing investments (ADR-021 device plane,
ADR-030 durable capture) rather than new surface.

## How it works

```
 device ──golden MQTT (unchanged)──▶ [ embedded nats-server MQTT gateway ]
                                              │  writes to a local JetStream
                                              │  capture stream BEFORE PUBACK
                                              ▼
                                     [ durable WorkQueue capture stream ]
                                              │  durable consumer drains FIFO;
                                              │  acks only AFTER the cloud PUBACKs
                                              ▼
                                     [ paho uplink ]──MQTT──▶ cloud Instance broker
                                     (as the GATEWAY device, in its own namespace)
```

The device is unaware it is talking to the agent rather than the cloud (ADR-006:
standard MQTT clients work unchanged). The agent is a **gateway**: it authenticates to the
cloud broker as its own device and forwards each local device's events on the gateway's
namespace, `{instance}/{tenant}/gateways/{gateway}/devices/{device}/events`. The cloud
ingests them through its own MQTT-gateway capture (ADR-030) and accepts an event only for
a device **assigned to that gateway** — there is no bespoke edge↔cloud protocol. See
[Gateway identity](#gateway-identity) below.

Because the drain acks a captured event **only after the cloud confirms it**, an event
published while the uplink (WAN) is down stays in the WorkQueue spool — across the
outage *and* an agent restart during it — and drains when the link returns. The cloud
folds any duplicate a redelivery would create on its device-level
`(tenant_id, alt_id, occurred_time)` partial unique index: when a device omits them,
the agent mints a **replay-stable** `altId` (`edge:<installId>:<streamEpoch>:<seq>`,
all derived from immutable stored-message metadata) and stamps `occurredTime` with the
message's local store-time, so the *same* buffered event carries the *same* key on
every delivery. This exactly-once property is per-decoder: it applies to **JSON**
payloads; any non-JSON payload is forwarded verbatim and is **at-least-once**.

## Slice status — **E4 (shippable GA artifact: local auth, at-rest hardening, packaging).**

E4 makes the agent deployable and securable at a site — the demoable GA artifact — on top
of E3's bounded, observable buffer:

- **Opt-in local device auth.** The device MQTT listener takes an optional shared-secret
  credential (`local.username` + `local.passwordEnv`). Unset, the listener is open (the
  trusted-LAN default) and the agent logs a loud `UNAUTHENTICATED` warning at every boot and
  exports `local_auth_enabled 0`, so "open" is a visible, auditable choice — never a silent
  default. Set, the embedded MQTT gateway rejects any CONNECT without the credential (it
  gates the device surface only; the in-process drain is unaffected). A configured username
  whose password env is empty (a Secret that didn't project) **fails the agent closed**
  rather than degrading to an open listener.
- **Store-at-rest hardening.** The agent removes world-access from `storeDir` on startup
  (the `0755` `mkdir -p`/volume default becomes `0750`, logged) while preserving group bits
  for a deliberate group-shared setup (a container `fsGroup`). The spool carries buffered
  telemetry — which can include in-flight payload credentials — and the identity tokens
  (already `0600`).
- **Packaging.** Published as a distroless container image
  (`ghcr.io/devicechain-io/dc-edge-agent`, non-root `65532`, read-only rootfs) and as static
  `linux`/`darwin` × `amd64`/`arm64` binaries attached to each GitHub Release. `dc-edge-agent
  version` reports the build.
- **Operator runbook.** Deploy (container + systemd), secure, operate, and upgrade — see
  [RUNBOOK.md](RUNBOOK.md).

It retains E1–E3's guarantees (store-and-forward across a WAN outage + agent restart;
cloud-side exactly-once for JSON; the two-phase start; the bounded, observable ring buffer).

## Gateway identity

The edge agent is the platform's **gateway** (the only uplink mode). Its identity is an
ordinary device on the platform, and the platform records which devices it may speak for.

**Set up, on the platform:**

1. Create the gateway device (any device type) and a device credential for it
   (`MQTT_BASIC`). Its token is `uplink.gatewayToken`; the credential's id goes in
   `uplink.username` as `{tenant}:{credentialId}`.
2. Create each device the site fronts, and assign it to the gateway
   (`assignDeviceGateway`, or `gatewayToken` when creating it). A device has at most one
   gateway; a gateway cannot itself have a gateway.
3. Point the agent at the platform broker and give it the credential's secret in the
   environment variable named by `uplink.passwordEnv`.

**What the agent does:**

- It connects with the gateway device's **plain MQTT client id** (the same id the broker
  asserts that device's presence under). It no longer has a per-agent client id: one
  gateway identity is one session, and a second agent using it takes the first one over.
- It builds every uplink topic with **one constructor that accepts only a child device
  token**, so it cannot publish outside its own namespace. (Publishing outside a grant is
  the one failure the broker hides: MQTT 3.1.1 cannot refuse a publish, so the broker
  acknowledges it and drops it.)
- It captures from its local devices **only the configured tenant**
  (`{instance}/{tenant}/devices/+/events`). A local publish naming another tenant is
  counted (`tenant_mismatched_total`) and never spooled.
- It **removes** `credentialType`, `credentialId` and `credentialSecret` from every event
  body before forwarding (`body_credentials_stripped_total`, with a WARN per device). The
  platform refuses a body credential on a broker-authenticated topic, and a secret has no
  business crossing the WAN. Change the device to stop sending it.
- It keeps up to **64 publishes in flight** and acknowledges each spool message on its own
  PUBACK. The old drain waited for each PUBACK before the next publish, so a box topped out
  near `1 / round-trip-time` events per second (about 20/s at 50 ms) and could not catch up
  after an outage. Original event times are preserved on replay (see above), and the cloud
  still deduplicates a redelivery.
- It subscribes to the gateway's **notices** topic (`{instance}/{tenant}/gateways/{gateway}/notices`)
  on every connect. A refused subscription fails the connect, loudly.

**When the platform refuses an event.** An event for a device that is not assigned to this
gateway (or does not exist) is refused by the platform, which records it (failed events,
with its payload), counts it (`resolve_not_gateway_child_total`) and sends this gateway a
**notice**. The broker has already acknowledged the publish, so the agent cannot learn this
from a PUBACK. On a notice the agent:

- logs a `WARN` naming the device (at most once per device per 30 s) and counts it in
  `refused_total{reason="not_gateway_child"}`;
- writes the refused event to the local dead-letter file `refused-events.jsonl` in
  `storeDir` (mode `0600`, one JSON object per line, rotated to `.1` at 16 MiB), so it is
  recoverable from the box.

Three limits to know. A notice is **best effort** (a gateway that was offline, or a broker
restart, misses it), so the record of truth is the platform's failed-events plus its
counter. The agent holds a **bounded** copy of what it sent (16 MiB, 8192 events) to match a
notice against, so a notice that arrives after the copy rolled out is counted as
`refused_unmatched_total` and logged, not kept. And the dead-letter file holds the payload as
forwarded, credentials already removed. Recovering a refused event after fixing the
assignment is a manual replay today.

The agent also refuses, without sending, an event it knows the platform would refuse: a
local device publishing under the gateway's **own** token (`reason="gateway_self"`; a
gateway is not a child of itself) or under a token the platform cannot hold
(`reason="invalid_device_token"`). Both are written to the same dead-letter file and acked.

**Upgrade order.** Finish the platform upgrade (every `event-sources` and
`device-management` replica, and the broker grants) **before** switching an agent to the
gateway uplink. An `event-sources` that predates the gateway namespace, running with the
fail-closed MQTT store, acknowledges and drops gateway messages it cannot attribute, and
the agent would see success. An agent that cannot subscribe to its notices topic (a broker
that has not been upgraded) refuses to report the uplink connected.

**Trust.** A gateway speaks for its children. A compromised gateway can forge events only
for devices assigned to it, and only until it is disabled or its credential is revoked. Its
word about *which local client* sent an event is only as strong as the site LAN's local
authentication.

### E3 (bounded buffer + observability)

E3 makes the agent's behaviour under an arbitrarily long outage **bounded and
observable**, on top of E2's durable store-and-forward buffer:

- **Bounded spool (ring buffer):** the capture stream carries a `MaxBytes` budget
  (`local.spoolMaxBytes`, default 1 GiB) with `DiscardOld`, so a multi-day outage can
  no longer grow the on-disk store until the disk fills. When the budget is reached the
  spool drops the **oldest** un-forwarded event to admit the newest — see the overflow
  policy below. `JetStreamMaxStore` is pinned above the budget, so a near-full spool on
  a small disk still starts (admission does not depend on boot-time free space).
- **Visible loss:** every eviction is counted (`…_dropped_total`) — computed from the
  stream's durable first sequence minus the agent's own persisted acked-count, so the
  count is correct **live during the outage** and **preserved across an agent restart**
  (it is deliberately *not* derived from the durable consumer's ack floor, which
  nats-server drags past limit-evicted messages and would silently erase the drops). A
  loud `WARN` fires on each new drop and near the high-water mark.
- **Local health signal:** a loopback (`127.0.0.1`) Prometheus `/metrics` + `/healthz`
  endpoint (`local.metricsPort`, default 9090). The MQTT gateway stays the only
  LAN-exposed surface (F5); `/healthz` is a live probe (up **and** the last stream
  sample succeeded) and does **not** gate on the uplink — surviving a down uplink is
  the point, so uplink state is a metric, never a readiness failure.

### Overflow policy — why `DiscardOld`, not `DiscardNew`

On a finite disk an unbounded outage must eventually shed data — the only choice is
*which*. The embedded MQTT gateway PUBACKs a QoS-1 device from its **own** internal
persistence, decoupled from this overlay capture stream, so a `DiscardNew` rejection at
the capture layer would silently lose the **newest** event *after* the device was
already told it was durable. `DiscardOld` instead drops the **oldest** un-forwarded
event: the agent stays healthy (the disk never fills), recent telemetry is favoured, and
the loss is bounded, predictable, and **counted** rather than a disk-full crash. Neither
policy avoids loss on a finite disk during an unbounded outage — `DiscardOld` is the
fail-safe because the agent survives and the loss is surfaced.

### Metrics

Served on `127.0.0.1:<metricsPort>` (Prometheus text format), namespace
`devicechain_edge_`: `spool_used_bytes` / `spool_limit_bytes` / `spool_used_messages`
/ `spool_oldest_age_seconds` (the primary backlog signal) / `dropped_total` (overflow
evictions) / `uplink_connected` / `uplink_inflight` (publishes awaiting a PUBACK, at most
64), plus `received_total` / `forwarded_total` / `forward_errors_total` /
`malformed_total` / `instance_mismatched_total` / `tenant_mismatched_total` /
`body_credentials_stripped_total` / `refused_total{reason}` / `refused_kept_total` /
`refused_unmatched_total`. `dropped_total`
does not reset across a restart (both its operands are durable); the other `_total`
counters are per-process. `GET /healthz` → `200` when up and healthy, else `503`.
`local_auth_enabled` (E4) is `1` when the local listener requires a credential, else `0`.

A Grafana dashboard for these series ships beside the agent, in `dashboards/edge-agent.json`: import it into the Grafana that
reads the Prometheus scraping your agents. The endpoint is loopback-only, so a collector on the box has to relay it, and it must
set a unique `agent` external label (the board's picker and groupings use it; without it series from different boxes collide).
`agent/dashboard_test.go` checks every panel query against the registry `newEdgeMetrics` builds, so a renamed or retyped metric
fails the build, and a new `devicechain_edge_*` metric fails it until a panel reads it.

### Known gaps / accepted risks (tracked)

- **Power-loss durability** rides an fsync-on-every-store (`SyncAlways`), so the floor
  is on-disk, not page-cache — an explicit edge-vs-cloud trade (edge boxes lose power).
  Note the internal MQTT session/QoS streams (`$MQTT_sess/_msgs/_qos2in`) carry no
  `MaxBytes` of their own; the `JetStreamMaxStore` headroom accounts for them, but a
  pathological churn of MQTT client ids is a slow leak one hop before the telemetry path.
- **The high-water `WARN` is best-effort** (sampled on a 30 s tick); `dropped_total` is
  the guarantee, the WARN is the early runway signal.
- **Rolling back to an E2 binary over an E3 store silently strips the bound** (the E2
  `UpdateStream` sends `MaxBytes=0`). Accepted for a downgrade, which is unsupported; do not downgrade a bounded store.
- **Changing `instanceId` or the uplink timeout over an existing store fails closed,
  not gracefully.** (Changing `uplink.tenant` is the exception: the agent moves the durable
  consumer's filter in place. Events already spooled for the old tenant match no consumer and
  stay until the ring buffer evicts them.) Both the durable consumer's filter subject (`instanceId`) and its
  `AckWait` (derived from `connectTimeoutSeconds`) are fixed when the consumer is first
  created; changing either on an agent that already has a populated `storeDir` makes the
  durable bind reject at startup (a loud, repeated error — no silent loss). Reprovision
  a changed agent onto a fresh `storeDir` after its spool has drained; graceful
  in-place reconfiguration (recreate the durable, migrate/strand old-namespace events)
  is future work. (`spoolMaxBytes` and `metricsPort`, by contrast, *are* changeable over
  an existing store.)

- **Local device auth is opt-in shared-secret (E4), default trusted-LAN.** With
  `local.username`/`passwordEnv` unset the local MQTT listener accepts any LAN connection
  (open) — logged loudly at boot and exported as `local_auth_enabled 0` — so it must be on
  a trusted network. Set the credential to require it (a single shared secret, not
  per-device identity; over plaintext MQTT it is sniffable on the LAN — local MQTT TLS is
  future work). Cloud event *attribution* does not depend on this connection — the platform
  attributes by the gateway's authenticated session plus the device's gateway assignment — so
  a forged local connection can only forge events for devices assigned to this gateway. A
  device on the LAN that can publish for a sibling can still impersonate it to the platform:
  that is exactly what the local gate is for. Enabling auth on a live site is a breaking change for connected
  devices; sequence it (see [RUNBOOK.md](RUNBOOK.md#4-secure)).
- **`reports` are not forwarded yet.** The platform grants the gateway the `reports` leaf of its
  namespace, but nothing captures it. The agent publishes events, and (with the command
  downlink on) command responses.
- **Commands reach children only with the downlink on, and only from a platform of v2.1 or later.**
  See [Command downlink](#command-downlink). `desired` is not delivered yet.
- **The plain NATS client port is unbound** (`DontListen`) so the MQTT gateway is the
  only exposed surface — this is enforced and tested, not incidental.
- **A config `instanceId` typo forwards nothing.** The agent only captures/forwards
  its configured instance namespace. A mismatch is **counted and logged** (not a
  silent success), and surfaced as `devicechain_edge_instance_mismatched_total`.

## Command downlink

Opt-in (`commands.enabled`, default off; off, the agent behaves exactly as before and exports no
command series). A cloud command for a device behind this agent arrives on the gateway's own
namespace (`{instance}/{tenant}/gateways/{gateway}/devices/{child}/agent-commands`), is delivered to the
child on its ordinary golden command topic (`{instance}/{tenant}/device-commands/{child}`, the
platform's bytes unchanged), and the child's answer on its golden response topic
(`{instance}/{tenant}/command-responses/{child}`) goes back on
`.../gateways/{gateway}/devices/{child}/responses`. A child therefore behaves identically behind
the agent or on the cloud broker.

Commands start once the platform is upgraded. A platform older than v2.1 refuses the subscription:
the agent logs that, keeps sending events, reports that it takes no commands, and asks again each
time it connects.

```
cloud ─commands─▶ uplink ─▶ INBOX (durable) ─▶ ledger claim ─▶ local MQTT adapter ─▶ child
cloud ◀─responses─ uplink ◀─ RESPONSES (durable) ◀──────────────── child answer
```

What it guarantees:

- **Durable before acknowledged.** The cloud's MQTT message is acknowledged only once the command is
  in the on-disk inbox (`edge-command-inbox`). A restart keeps queued commands.
- **At most once to the device.** A ledger (`edge-command-ledger`, 14-day TTL) is moved
  `accepted -> delivering -> delivered` *before* and *after* the local publish. A repeat of a
  command token, or a re-dispatch with a new nonce, never reaches the child twice. A publish whose
  outcome is unknown is **not** retried; an agent that died mid-publish reports the command
  `UNANSWERED` (it may have been acted on) rather than sending it again.
- **Only to a device that listens.** The local broker acknowledges a publish that nobody subscribed
  to and drops it, so the agent looks first. A command waits in the inbox until its device is
  subscribed to its command topic, or is away with a persistent local session that subscribed with
  QoS 1 or 2. Any subscription that covers the topic counts, a wildcard one included.
- **Expiry.** A command is held to the earlier of its envelope `expiresAt` (optional, additive) and
  `commands.maxAgeSeconds` from acceptance, fixed once. A command still waiting at its deadline is
  never delivered; the cloud is told `UNSENT`. A device that must not act late should enforce
  `expiresAt` itself: a child with a persistent local session can still receive a command that was
  handed to the local broker before the deadline.
- **Nothing is evicted to make room.** A full inbox refuses the command durably (a tombstone plus an
  `UNSENT` answer) instead of dropping an older one. The response stream is a bounded ring
  (`DiscardOld`, like the telemetry spool); evictions are counted.
- **Answers are checked.** An answer is forwarded only for a command the agent handed to that
  child, quoting the nonce the agent delivered; the agent then restamps it with the cloud's current
  dispatch nonce. Anything else (another device's command, an unknown command, a wrong nonce, a
  second answer) is refused and counted. This guards against a buggy device, **not** a hostile
  one: local authentication is one shared secret, so any admitted local client can impersonate any
  child.

Metrics (when enabled): `commands_received_total`, `commands_delivered_total`,
`commands_expired_total`, `commands_duplicate_total`, `commands_refused_total{reason}`,
`command_responses_forwarded_total`, `command_responses_refused_total{reason}`,
`command_responses_dropped_total`, `command_inbox_depth`.

The platform sends a dispatch again, with the same nonce and `repeated: true`, when no answer has
reached it and when the agent connects. An answered command then gives its stored answer again.

- **One store.** The ledger has a random ID, reported as `storeId`. A dispatch names the store it is
  for; an agent with another store drops it, counts it as `another_store` and gives no answer. A
  copied disk has the same ID: never run the copy beside the original. An agent older than v2.1 does not check the store, and
  is never sent a command. Run one agent per gateway identity.
- **The platform's word is short-lived.** A command is handed over only within 30 seconds of the
  platform sending or repeating it, on the same link. After a restart, a lost link or a longer local
  failure it waits for the next repeat, which comes when the agent connects and then on schedule. A command of a device
  whose token has since passed to another device is not handed over. A `commands.retryDelaySeconds` of 30 or more
  makes every local retry miss that time.
- **Moving a child recalls nothing.** After a move to another gateway, this agent can still hand over what it had
  accepted, if the child is still reachable here. End the old local session before a token is used again.

Enable it only after the platform is on v2.1: an agent that subscribes earlier simply
receives nothing. It also needs the status report (`status.disabled` off): the platform sends commands only
to a gateway that has reported them enabled, so the agent refuses to start with both settings. Switching it off later leaves the streams and ledger on disk untouched; delete
`edge-command-*` from the store deliberately if you want them gone.

## Reading equipment (Preview)

Off by default. The agent reads registers of Modbus TCP equipment (function codes 3 and 4, nothing
else) and values of OPC UA servers (see below). The platform sends a plan (`industrialReadsV1` in the gateway device's own configuration) that
names endpoints by name. The site's file says what those names are and what may be read there, and a
plan that asks for anything else is refused as a whole:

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

- `address` is an exact private IP address and port, never a host name. Equipment that only has a
  link-local address (169.254.x.x) is not supported yet. `children` are the devices
  behind this gateway that may be given values from this endpoint; the gateway itself is refused.
- `registers` are the only registers that are asked for, counted from zero with both ends included.
- The agent only reads. A request that is not a read of listed registers is not sent; the connection
  is closed instead.
- One request is out at a time per endpoint, at most 20 a second for the agent, 100 registers each.
  Only registers that a point names are asked for. An answer that takes over 3 seconds is a failed read,
  and that unit is left alone until the next round; a round that runs late skips ticks. With an interval
  over 10 seconds the connection is closed between rounds.
- **To stop all reading at once**, create the file `industrial-reads.stop` in `local.storeDir`. It takes
  effect before the next request, the platform cannot undo it, and deleting the file starts reading again.
- **Local devices come first in the spool.** Reading pauses while the spool is 80 % full or more, and starts
  again below 70 %. With priority classes and a `shedToFraction` under 0.8 it pauses at that fraction. While
  paused nothing is read, so an outage does not make equipment push out what local devices sent. The platform
  is told "the local spool is nearly full", and `industrial_spool_paused` is 1.
- Without the platform the site keeps reading its last accepted plan for 24 hours, restarts included.
  Then it stops until the platform sends the plan again. The time used is written down ten minutes ahead.
  If the store cannot be written, reading stops when that time is over, and does not start after a restart.
- Readings go into the same spool as everything local devices publish, as ordinary measurement events
  of the child: the same size limit, shed order, forwarding and refusals. The time of a reading is when
  its read completed. A read that failed or was skipped stores nothing, and never the last value again.

An OPC UA server has `opcua` in place of `registers`:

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

- Always signed and encrypted, with `Basic256Sha256` or `Aes256_Sha256_RsaPss`. The only certificate
  accepted is the one in `serverCertificateFile`; expiry of both certificates is checked for each connection
  and each request. The files are read again for each connection.
- The key and password files must be usable by their owner only. Their content is never logged or sent to
  the platform. There is no local secret store for them: the agent's user can read either.
- The plan's points have `namespace` and `node` in place of the register settings. The namespace is a URI;
  its number is looked up for each session and checked with every answer.
- Values are asked for at each interval, at most 100 nodes in one request: 99 points and the server's
  namespace list, which is read although the site does not list it. Only one finite number of plain Good
  quality is stored, and a 64-bit integer only if it fits a float64 exactly. With an interval over
  5 minutes, or over what the server keeps a session for, the session is closed between rounds. When a
  plan ends, the session has one second to be closed; then the connection is cut.
- Only reads of listed nodes are sent. The agent uses the protocol library's lower layers and not its
  client, which would connect and reconnect by itself.
- **A device token that is used again** is treated as for any local device. The spool knows a child by
  its token only. If a device is deleted and a new one gets the same token and is assigned to this
  gateway, readings of the old one that are still in the spool are stored on the new one, with the time
  they were read. Let the spool drain first, or give the new device a new token.
- **Replace the installed program (or the image) before you write this block, and remove the block
  before you go back to an older one.** An upgrade from the platform is not enough. The installed program
  reads the file first and only then starts the version the platform sent. An older installed program
  refuses the block, and the whole agent stays down, telemetry of local devices included. Changes to the
  block need a restart of the agent.

## Configuration

Typed and fail-closed: unknown/invalid keys are rejected at startup. JSON:

```json
{
  "instanceId": "prod1",
  "local": {
    "listenHost": "0.0.0.0",
    "listenPort": 1883,
    "storeDir": "/var/lib/dc-edge-agent",
    "spoolMaxBytes": 1073741824,
    "metricsPort": 9090,
    "username": "site42-devices",
    "passwordEnv": "DC_EDGE_LOCAL_PASSWORD"
  },
  "uplink": {
    "brokerUrl": "ssl://cloud.example.com:8883",
    "tenant": "acme",
    "gatewayToken": "site42-gateway",
    "username": "acme:site42-cred",
    "passwordEnv": "DC_EDGE_UPLINK_PASSWORD",
    "connectTimeoutSeconds": 30,
    "backoffMinSeconds": 1,
    "backoffMaxSeconds": 60
  }
}
```

- `instanceId` **must** match the target cloud Instance exactly (it is the first
  segment of the golden topic on both planes).
- `uplink.tenant` is the tenant the gateway device belongs to; it is a segment of every
  uplink topic and the only tenant the agent captures from its local devices.
- `uplink.gatewayToken` is the token of the gateway **device** this agent authenticates as.
  One gateway identity per edge box: two agents sharing one take each other's session over.
  (There is no `agentId`: the uplink MQTT client id is the gateway device's plain client id.)
- `uplink.username` **must** be `{tenant}:{credentialId}` for the tenant above, and
  `uplink.passwordEnv` is required: the broker authenticates the gateway as a device. A bare
  name (the old `edge-site-42`) is refused at load, not at CONNECT.
- `uplink.brokerUrl` scheme selects transport: `tcp://` (plaintext) or
  `ssl://`/`tls://` (TLS with system roots).
- `uplink.passwordEnv` names an environment variable holding the gateway credential's
  secret (a projected Secret — never cleartext in this file). The edge box has no ADR-059
  secret store, so this follows the sparkplug-ingest env/Secret precedent.
- `local.spoolMaxBytes` bounds the durable spool (default 1 GiB; floor 16 MiB). Beyond
  it the spool is a ring buffer (drop oldest; see the overflow policy above). It can be
  raised or lowered over an existing store — shrinking below current usage evicts the
  oldest immediately (surfaced as drops). Changing `instanceId` or `connectTimeoutSeconds`
  over an existing store still **fails closed** (the durable consumer's filter subject and
  `AckWait` are fixed at creation) — reprovision such a change onto a fresh `storeDir`
  after the spool has drained; graceful in-place reconfiguration is future work.
- `local.metricsPort` is the loopback Prometheus/health port (default 9090; `0` disables
  the endpoint). It always binds `127.0.0.1` — never the LAN.
- `local.username` + `local.passwordEnv` (both or neither) require a shared-secret
  credential on the local MQTT listener. Omitted → open (trusted-LAN default, logged loudly).
  `passwordEnv` names an environment variable holding the password (a projected Secret,
  never cleartext); a configured username with an empty resolved password **fails the agent
  closed**. See [RUNBOOK.md](RUNBOOK.md#4-secure) before enabling on a live site.

- `status.disabled` / `status.intervalSeconds` (default 60, 10 to 3600) control the agent's report
  about itself. A platform older than v2.1 records each report as a failed message.
- `update.enabled` (default `false`) lets the platform replace the agent with a newer signed
  version. It needs `update.trustedKeysFile` (PEM public keys) and `update.downloadOrigin` (the
  platform's `https` origin). `update.confirmSeconds` (default 600) is how long a new version has
  to connect, opening the spool included, before the previous one is started again.
- `commands.enabled` turns the [command downlink](#command-downlink) on (default `false`).
  `commands.maxAgeSeconds` (default 3600, max 604800) bounds how long a command may wait for
  local delivery; `commands.inboxMaxBytes` / `commands.responsesMaxBytes` (default 64 MiB each,
  floor 1 MiB) bound the two durable streams; `commands.retryDelaySeconds` (default 5) paces
  retries after a local delivery that failed before anything was sent.

## Run

```bash
dc-edge-agent --config /etc/dc-edge-agent/config.json
```

## Build / test

```bash
go build ./...
go vet ./...
go test ./...
```

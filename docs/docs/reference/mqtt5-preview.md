---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
sidebar_position: 5.1
title: MQTT 5 Preview listener
---

# MQTT 5 Preview listener

DeviceChain v1.13 offers MQTT 5 as an opt-in Preview on its own Service and port. The Preview is off by default. MQTT 3.1.1 devices can continue to use the NATS gateway on their existing endpoint, and nothing about that gateway changes when the Preview is on.

## Enable the listener

The chart still requires the gateway's fail-closed MQTT store in this release, so enable it with `--mqtt-fail-closed` on bootstrap or upgrade. The Preview does not store its uplinks there. Add the following to your instance's values file, keeping your other settings.

```yaml
mqtt5Preview:
  enabled: true
```

Pass the file with `--values preview-values.yaml` to `dcctl bootstrap <provider> <instance>` for a new instance, or to `dcctl upgrade <provider> <instance>` for a running instance. The upgrade needs its broker apply. dcctl provisions the listener's dedicated broker credential, the broker permissions of the queues described below, and the device-management authorization subscription.

The Service is `dc-mqtt5-frontend` in the instance namespace. The internal port is **1884** without TLS and **8884** with TLS. To expose the listener outside the cluster, create a Kubernetes TLS Secret in the instance namespace with the certificate chain and private key for the hostname devices will connect to. Set `mqtt5Preview.exposure: loadbalancer` and `mqtt5Preview.tlsSecretName` to that Secret's name. The public Service is `dc-mqtt5-frontend-public`. Its port **8884** targets TLS pods only, including during an exposure change. The public listener also requires a TLS connection to the broker with certificate verification. Configure clients to verify the certificate and hostname. You can also set the Secret name for a TLS-enabled internal Service.

## How a QoS 1 uplink is acknowledged

The listener sends a successful PUBACK for a QoS 1 uplink only after the broker has stored it in one of three Preview queues: device events (including gateway child events and raw uplinks), command responses, and device reports. A stored uplink stays in its queue until an event-sources worker has written it to the platform stream it belongs to, or has recorded a terminal decision for it, such as a payload no decoder can read. Deleting or recreating a worker's reader does not remove a stored uplink. The handoff ends at that platform stream, where the platform's usual processing takes over.

The handoff is **at-least-once**. A device can store the same uplink twice when it resends one whose PUBACK it never received, and a worker can write a record again if it stops between the write and its acknowledgement. The platform stream discards a repeated write within its duplicate window. Outside that window, the record can be processed twice.

What "stored" protects against depends on the broker's replication, which the Preview queues share with the platform streams:

- **Three broker servers (replication 3).** A queue acknowledges an uplink only after a majority of the servers hold it. Losing any one server loses no acknowledged uplink.
- **One broker server (replication 1).** The uplink is on that server's volume. A pod restart that keeps its volume loses nothing. The broker writes to disk on an interval, so a crash of the node itself, such as a power loss, can lose the uplinks acknowledged just before it. This is the same standard as every other platform stream on a single-server broker.

When the listener cannot tell whether an uplink was stored, it sends no PUBACK. That happens, for example, when the broker's reply is lost or does not come from the expected queue. The listener sends the PUBACKs it already has, in order, and closes the connection. Keep every QoS 1 uplink you have not received a PUBACK for, and resend it after reconnecting.

## Queue size and broker storage

Each of the three queues holds at most `mqtt5Preview.queues.maxBytes` bytes (default 64 MiB) and `mqtt5Preview.queues.maxMessages` records (default 100,000).

```yaml
mqtt5Preview:
  enabled: true
  queues:
    maxBytes: 134217728
    maxMessages: 200000
```

dcctl reserves three times `maxBytes` of JetStream storage on every broker server, alongside the platform streams. If the broker volume cannot hold both, dcctl refuses the bootstrap or upgrade before it changes anything and names the setting to change. A larger cap is applied to existing queues. A smaller one is not, because a queue holds uplinks that devices were told are stored. To shrink a queue, drain it first as described below.

When a queue fills, for example during a long outage of the platform stream behind it, new QoS 1 uplinks for that queue are refused with PUBACK `0x97` (Quota exceeded). The listener's readiness endpoint returns HTTP 503, and new connections are refused with CONNACK `0x88` (Server unavailable) until there is room again for at least one uplink in every queue. Established connections stay open.

## Disable the Preview

To turn the listener off while its queues may still hold uplinks, disable it with `drain` set, and run a full `dcctl upgrade`:

```yaml
mqtt5Preview:
  enabled: false
  drain: true
```

The listener is removed, along with its broker credential. The event-sources workers keep handing off what the queues hold. They never create a queue, and they never make a listener ready. The `devicechain_event_sources_mqtt5_preview_queue_backlog` gauge shows the uplinks still held in each queue. When it is `0` for every queue, event-sources logs that the queues are drained. Then remove `drain` and run another upgrade.

If you disable the Preview without `drain`, uplinks still in the queues stay there. They are handed off once you enable the Preview again or set `drain`.

## Upgrades

The listener accepts connections only while event-sources workers that understand the Preview queues answer for every queue, with the same raw-uplink setting as the listener. During a rolling upgrade, the listener therefore stays unready until upgraded event-sources pods are running. Pods of the previous release start normally on the new configuration. The queue caps and the drain setting are passed to event-sources as environment variables, not as instance configuration keys.

## Protocol support

Connect with an existing access token or MQTT username and password and the client ID assigned to the device. The listener checks each publish and subscription against the device's grant. It supports QoS 0 and 1, live downlinks, wildcard filters within the grant, No Local, and subscription identifiers. It honors the client's Receive Maximum for QoS 1 downlinks and the client's Maximum Packet Size. It forwards Response Topic, Correlation Data, User Properties, Content Type, and Payload Format Indicator when routing messages.

| Request or condition | Result |
| --- | --- |
| Invalid credential, client ID that does not match, or X.509 device authentication | CONNACK `0x87` (Not authorized) |
| Empty client ID | CONNACK `0x85` (Client identifier not valid) |
| Authorization service unavailable, a Preview queue without room, or no ready event-sources workers | CONNACK `0x88` (Server unavailable) |
| The device's session suffix limit or its tenant's connection limit is reached | CONNACK `0x97` (Quota exceeded) |
| Will | CONNACK `0x83` (Implementation specific error) |
| Enhanced authentication | CONNACK or DISCONNECT `0x8C` (Bad authentication method) |
| Persistent session request | CONNACK sets Session Expiry Interval to zero. Session Present is always false. |
| QoS 2 PUBLISH, retained PUBLISH, or topic alias | DISCONNECT `0x9B`, `0x9A`, or `0x94`, respectively |
| Publish outside the grant or invalid topic name | QoS 1 PUBACK or QoS 0 DISCONNECT `0x87` or `0x90`, respectively |
| Shared subscription, filter outside the grant, or invalid filter | Per-filter SUBACK `0x9E`, `0x87`, or `0x8F`, respectively |
| QoS 1 uplink refused because its queue is full, the broker is out of storage, or the publisher exceeds its tenant's admission budget | PUBACK `0x97` (Quota exceeded). The uplink was not stored. The connection stays open. Resend the uplink later. |
| QoS 1 uplink whose storage the listener cannot confirm | No PUBACK for it or for the uplinks sent after it. The listener sends the PUBACKs it already has and closes the connection. Resend the unacknowledged uplinks after reconnecting. |
| Packet exceeds the listener’s Maximum Packet Size or Receive Maximum | DISCONNECT `0x95` (Packet too large) or `0x93` (Receive Maximum exceeded), respectively |
| MQTT 3.1.1 CONNECT sent to this listener | MQTT 3.1.1 CONNACK return code `0x01` (Unacceptable protocol version) |
| Connection grant expires or the server shuts down | DISCONNECT `0xA0` or `0x8B`, respectively |

The listener advertises a maximum QoS of 1 and grants eligible subscriptions at up to QoS 1. Downlinks are live, and each connection starts with an empty subscription set. Device X.509 authentication remains available through the MQTT 3.1.1 gateway.

The Preview runs one active listener per instance. During a pod replacement, the successor may wait for the broker lease to expire before accepting connections. Readiness requires the authorization responder, all three Preview queues with room for at least one uplink, and healthy event-sources workers for every queue. The listener caps unauthenticated sockets and the CONNECT window, limits new connections per source IP, and applies per-tenant socket, subscription, publish-rate, and in-flight byte limits.

QoS 0 uplinks are best effort and have no durable acknowledgement. The listener drops them during a broker outage or when the tenant budget is exhausted. The supported uplinks are device events, assigned gateway child events, command responses, and device reports. Raw uplinks require `--mqtt-device-uplinks`. Live downlinks include device commands and desired state, and gateway notices and acceptance messages.

Credential changes and revocations end matching Preview sessions. When a replica cannot confirm closure, the platform reports the revocation as unconfirmed and retries. A new connection with the same client ID takes over the current Preview session. The shared session index also enforces the device's suffix limit. Authenticated plain client IDs participate in the platform's presence reconciliation and command wakeups.

A QoS 1 downlink must be acknowledged within five seconds. The listener closes a stalled connection and counts the outstanding and queued downlinks it drops in `devicechain_mqtt5_downlink_ack_dropped_total`. It also counts queue overflow and NATS slow-consumer errors. Applications must resend any live downlinks they still need after reconnecting.

---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
sidebar_position: 5.1
title: MQTT 5 Preview listener
---

# MQTT 5 Preview listener

DeviceChain v1.12 offers MQTT 5 as an opt-in Preview on its own Service and port. MQTT 3.1.1 devices can continue to use the NATS gateway on their existing endpoint.

## Enable the listener

Add the following to your instance's values file, keeping any other settings you already use.

```yaml
mqtt5Preview:
  enabled: true
```

Pass the file with `--values preview-values.yaml` to `dcctl bootstrap <provider> <instance>` for a new instance, or to `dcctl upgrade <provider> <instance>` for a running instance. The upgrade needs its broker apply. dcctl provisions the listener's dedicated broker credential and adds the device-management authorization subscription.

The Service is `dc-mqtt5-frontend` in the instance namespace. The internal port is **1884** without TLS and **8884** with TLS. To expose the listener outside the cluster, create a Kubernetes TLS Secret in the instance namespace with the certificate chain and private key for the hostname devices will connect to. Set `mqtt5Preview.exposure: loadbalancer` and `mqtt5Preview.tlsSecretName` to that Secret's name. The listener terminates TLS itself on **8884**. Configure clients to verify the certificate and hostname. You can also set the Secret name for a TLS-enabled internal Service.

To disable the Preview, set `mqtt5Preview.enabled: false` in the instance's values and run a full `dcctl upgrade`.

## Protocol support

Connect with an existing access token or MQTT username and password and the client ID assigned to the device. The listener checks each publish and subscription against the device's grant. It supports QoS 0 and 1, live downlinks, wildcard filters within the grant, No Local, and subscription identifiers. It honors the client's Receive Maximum for QoS 1 downlinks and the client's Maximum Packet Size. It forwards Response Topic, Correlation Data, User Properties, Content Type, and Payload Format Indicator when routing messages. Successful QoS 1 uplink PUBACKs follow the stream's acknowledgement.

| Request or condition | Result |
| --- | --- |
| Invalid credential, client ID that does not match, or X.509 device authentication | CONNACK `0x87` (Not authorized) |
| Empty client ID | CONNACK `0x85` (Client identifier not valid) |
| Authorization service unavailable | CONNACK `0x88` (Server unavailable) |
| Will | CONNACK `0x83` (Implementation specific error) |
| Enhanced authentication | CONNACK or DISCONNECT `0x8C` (Bad authentication method) |
| Persistent session request | CONNACK sets Session Expiry Interval to zero. Session Present is always false. |
| QoS 2 PUBLISH, retained PUBLISH, or topic alias | DISCONNECT `0x9B`, `0x9A`, or `0x94`, respectively |
| Publish outside the grant or invalid topic name | QoS 1 PUBACK or QoS 0 DISCONNECT `0x87` or `0x90`, respectively |
| Shared subscription, filter outside the grant, or invalid filter | Per-filter SUBACK `0x9E`, `0x87`, or `0x8F`, respectively |
| QoS 1 uplink rejected by a full stream, or otherwise unable to obtain a stream acknowledgement | PUBACK `0x97` (Quota exceeded) or `0x80` (Unspecified error), respectively |
| Packet exceeds the listener’s Maximum Packet Size or Receive Maximum | DISCONNECT `0x95` (Packet too large) or `0x93` (Receive Maximum exceeded), respectively |
| MQTT 3.1.1 CONNECT sent to this listener | MQTT 3.1.1 CONNACK return code `0x01` (Unacceptable protocol version) |
| Connection grant expires or the server shuts down | DISCONNECT `0xA0` or `0x8B`, respectively |

The listener advertises a maximum QoS of 1 and grants eligible subscriptions at up to QoS 1. Downlinks are live, and each connection starts with an empty subscription set. Device X.509 authentication remains available through the MQTT 3.1.1 gateway.

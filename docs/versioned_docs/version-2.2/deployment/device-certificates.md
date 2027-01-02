---
title: Certificate Authentication
---

# Certificate Authentication {#certificate-authentication}

This page is the operator's side of [device client certificates](../concepts/device-certificates.md): the broker build that makes them possible, the settings that bound registration on first connect, what to watch, and what an upgrade changes on an instance that already runs. To connect a device, see [Connecting with a certificate](../guides/device-x509.md) and, for the console, [Provisioning and trust anchors](../user-guide/provisioning-and-trust-anchors.md).

## The broker build {#broker}

The NATS server will not request a client certificate on its MQTT listener in the way DeviceChain needs: its configuration file can turn certificates off, require one from every client, or (from `v2.15.3`, `verify: optional`) check a certificate a client presents against the server's own CA list. Device certificates chain to each tenant's trust anchors, not to that list, so the broker must accept a certificate without checking it and leave the check to the platform. The platform broker is therefore DeviceChain's own `nats-server` build, `dc-nats-server`: upstream `v2.15.3` unmodified, plus one setting, applied when it starts and again on every configuration reload. The MQTT listener **requests, but does not require,** a client certificate.

- **Token and password devices are unaffected.** A client that sends no certificate connects as before. A certificate sent with a token or password username is ignored.
- **The authentication callout does the checking.** The broker hands the certificates the client presented to the callout in device-management, which verifies the chain. The broker itself decides nothing about trust.
- **Image.** `ghcr.io/devicechain-io/dc-nats-server`, signed and verifiable like the other images ([Verifying releases](./verifying-releases.md)). `dcctl` pins it by the digest the release pushed, so a release that did not change the broker does not restart it. Add it to the images you mirror.
- **The broker runs as root,** as the upstream image does, so that it can open a JetStream store that an upstream-built server wrote.
- **One supported broker image.** The upstream image is a rollback path only.

### Watching the broker {#watching}

The server checks, by handshaking with its own MQTT port at start, after every reload and every minute, that the listener is still requesting certificates. It exports the result on port `7778` (a `dc-metrics` endpoint on the chart's PodMonitor):

| Metric | Meaning |
| --- | --- |
| `dc_broker_mqtt_client_auth_request` | `1` while the MQTT listener requests client certificates, `0` when it does not |
| `dc_broker_mqtt_tls` | `1` while the MQTT listener is serving TLS |
| `dc_broker_info{library_version,build}` | which binary is running |

`BrokerMqttClientAuthLost` fires after 10 minutes if the MQTT listener serves TLS but stops requesting certificates, or if a broker pod exports `nats_varz_connections` without `dc_broker_info`. See the [alert runbook](./observability.md). Check the listener. Missing metrics alone do not prove that it stopped requesting certificates. If it did, devices that use certificates are refused (`no_cert`). Token and password devices can still connect.

### Rolling back to the upstream broker {#rollback}

In the instance OpenTofu configuration, set `nats_server_image_repository = "nats"`, `nats_server_image_tag = "2.15.3-alpine"` and `nats_server_image_digest = ""` to clear any pinned digest. The upstream broker never requests a certificate, so certificate authentication fails.

## Settings {#settings}

Registration on first connect and the [issuer pin](#issuer-pin) have these fixed settings, read when device-management starts, under the area's `config`:

```yaml
functionalAreas:
  device-management:
    config:
      callout:
        jitMaxInFlight: 16       # default 16, 1 to 128
        jitSourceTrusted: false  # default false
        issuerPinDisabled: false      # default false
        issuerPinRefresh: 30s         # default 30s, 5s to 10m
        issuerPinMinRefresh: 2s       # default 2s, 100ms up to issuerPinRefresh
        issuerPinGatherWindow: 750ms  # default 750ms, 100ms to 2s
```

| Key | Meaning |
| --- | --- |
| `callout.jitMaxInFlight` | How many registrations on first connect one replica works on at once. The next is refused (`jit_busy`) and the device backs off and retries. These places come out of the callout's own bound, so a wave of first connects never takes the places that reconnecting devices need, and a pinned certificate, a token or a password never waits on them. |
| `callout.jitSourceTrusted` | Adds a limit per client address, sized by `provisioning.sourceBurst` and `provisioning.sourceEvery`. Turn it on **only** when the MQTT Service preserves client addresses (`externalTrafficPolicy: Local`, or a kind NodePort). Behind source NAT every device shares one address and one allowance, and one device's retries would refuse a fleet. With it off, sustained refusals are alerted on rather than throttled by address. |
| `callout.issuerPinDisabled` | Defaults to `false`, so the [issuer pin](#issuer-pin) is on. Set it to `true` to turn the pin off. |
| `callout.issuerPinRefresh` | How often device-management re-learns the broker's live servers. A list not refreshed for three times this is not believed. |
| `callout.issuerPinMinRefresh` | Minimum time between pings triggered by requests. A new server can stay unknown longer if a ping fails or misses it. |
| `callout.issuerPinGatherWindow` | How long one ping waits for replies. It ends early only if the replies agree on a cluster size greater than one and at least that many servers have answered. |

The per-tenant limit is not a setting here: it is the tenant's provisioning ceiling, the same one [self-registration](../guides/device-self-registration.md) charges, managed with the tenant's other governance limits. Registrations against one profile take turns on that profile, roughly 100 to 200 a second per profile across all replicas, so a first-connect wave of 10,000 devices registers over a minute or two of device retries. After chain verification, the source and concurrency limits apply first. A refusal at either step costs the tenant nothing. An attempt that passes the tenant check counts even if registration later fails.

An unknown key under `callout`, or a value outside its range, stops the service at start.

## Pinning requests to the broker {#issuer-pin}

A certificate connect needs no secret from the device: the certificate is public. So the callout does not trust a request just because it arrived on the callout's subject. The broker signs every authorization request with a key it makes when it starts, and its server id is that key's public half. Device-management therefore learns the ids of the live broker servers over the NATS system account and grants a certificate connect only for a request signed by one of them, naming itself as the sender. A request signed by anything else is refused (`issuer_unpinned`), however good the certificate in it.

- **Why it is there.** Clients cannot publish on the callout subject, and that is the first defence. The pin is the second, for the day that is misconfigured: forging a request would take a broker server's private key, which never leaves its process.
- **It is learned, not configured.** Device-management pings the system account for the servers' ids every `callout.issuerPinRefresh`. A request from an id it has not seen triggers one more ping before it is refused, so a broker pod that joined during a rolling restart is learned by the first device that meets it. Pings are limited to one per `callout.issuerPinMinRefresh` however many requests arrive, so a flood of forged requests cannot turn into a flood of system-account traffic. A device refused inside that gap, or while the wait for a ping in flight ran out, is counted `issuer_pin_pending` (not `issuer_unpinned`, which means a ping was made and found nothing), retries on its own backoff and is admitted after it. An answer never removes a server from the list: each server's id is stamped when it answers, and drops out after three refresh periods without an answer, so a freshly started broker pod that knows of only itself cannot shrink the list. The alert [`DeviceX509IssuerPinUnavailable`](./observability.md#certificate-alerts) fires on a sustained outage.
- **It fails closed.** While the system-account connection is down, or no list has been learned in the last three refresh periods, every certificate connect is refused (`issuer_pin_unavailable`). Token and password connects are not pinned and are unaffected.
- **It needs the system login.** The bring-up configures it on every instance that runs the callout. A service with the pin on and no system login does not start. Setting `callout.issuerPinDisabled` runs without the pin, leaving the broker's publish restriction as the only defence; the service logs a warning at start.

## Limits {#limits}

| Limit | Value |
| --- | --- |
| Trust anchors per tenant | 32 |
| Certificate profiles per tenant | 8 |
| Live certificate credentials per device | 3 |
| Certificates a device presents | 5, at most 16 KiB |
| Trust anchor file | one CA certificate |

## What to watch {#monitoring}

The counter `callout_x509_total{result}` counts every certificate connect by outcome, and every result exists at zero from start. The results include `ok`, `no_cert`, `chain_invalid`, `anchor_disabled`, `revoked`, `client_id_mismatch`, `unknown_pin`, `issuer_unpinned`, `issuer_pin_pending`, `issuer_pin_unavailable`, `x509_cert_ignored`, `jit_created`, `jit_replayed`, `jit_rate_limited`, `jit_busy`, `jit_ambiguous` and one `jit_<code>` for each registration refusal. `callout_issuer_pin_servers` is the number of live broker servers the pin currently believes, `callout_issuer_pin_connected` is `1` while its system-account connection is up, and `callout_issuer_pin_refresh_total{result}` counts the refreshes. `callout_jit_in_flight` is the registrations in progress now, and `device_trust_anchors_expiring{window="30d"}` is one instance-wide count of enabled anchors that expire within 30 days.

The [alerts](./observability.md#certificate-alerts) are `DeviceX509ChainFailuresSustained`, `DeviceX509JitRefusedSustained`, `DeviceX509JitMisconfigured`, `DeviceX509IssuerPinUnavailable`, `DeviceTrustAnchorsExpiringSoon` and, for the broker, `BrokerMqttClientAuthLost`.

Anchor and credential changes are journaled in the audit log. Connect outcomes are counted, not journaled.

Revoking a device or disabling an anchor ends the open sessions of the devices concerned. If the platform cannot confirm that a session ended, the change is kept and the platform keeps retrying until the session is gone; repeating the change asks again.

## Upgrading an instance that already runs {#cutover}

For an instance that is already running, certificate authentication is switched on by adding a trust anchor, not by upgrading.

- **Token and password clients are unaffected.** The broker's MQTT listener now asks each client for a certificate; a client that has none answers with an empty one, and connects as before. The same holds for a client that sends a certificate with a token or password: it is ignored. Before you upgrade a fleet, try one device of each TLS stack it runs.
- **The broker image changes if it has not already.** An instance coming from a release that still ran the upstream broker rolls its broker once, and a broker roll opens a short window in which acknowledged MQTT messages can be lost unless fail-closed MQTT is on; see [the MQTT transport](../reference/transport-matrix.md#mqtt--the-platform-broker). An instance already on `dc-nats-server` does not roll when the digest has not changed.
- **Nothing is registered or trusted automatically.** No trust anchors exist after the upgrade, so no certificate authenticates anything until you add one.
- **A certificate credential from before certificates were supported does not authenticate.** The type was refused in earlier releases, and a row that exists has no trust anchor. Create it again as a pinned credential naming an anchor.
- **The schema gains** a trust-anchor table and columns for the anchor on credentials and provisioning profiles. The upgrade applies them; no data is rewritten.

For routine re-enrollment of existing certificate devices or early recovery of deleted tokens,
see [certificate reset and recovery](../concepts/device-certificates.md#certificate-reset-and-recovery).
Certificate authentication is available over MQTT. The [certificate limits](../concepts/device-certificates.md#not-supported)
also cover name constraints, revocation list uploads, and OCSP checks.

After the v1.12 rollout, an operator can enable [in-place renewal](../guides/device-x509.md#renewal) on a certificate provisioning profile.

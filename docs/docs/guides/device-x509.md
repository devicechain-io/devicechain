---
sidebar_position: 3.7
title: Connecting with a Certificate
---

# Connecting with a Certificate {#connecting-with-a-certificate}

A device can authenticate to the platform broker with an X.509 client certificate instead of a token or a password. This guide takes you from a certificate authority (CA) to a device publishing its first event, and shows both ways a certificate can become a device: a **pinned credential** you create for a device that exists, and a **certificate profile** that registers devices the first time they connect.

How the platform decides to trust a certificate, and where that trust stops, is in [Certificate identity](../concepts/device-certificates.md). Read its [limits](../concepts/device-certificates.md#not-supported) before you plan a fleet around this: a CRL is uploaded or fetched from an address you configure, never from the one inside a certificate, OCSP is an optional per-anchor check that is off by default, name-constrained CAs are refused.

:::note Status
Available over MQTT on the platform broker, and for sending events [over HTTPS](#https) (Preview). LwM2M devices can use a certificate [as well](../deployment/edge-services.md#lwm2m-certificates) (Preview).
:::

## What you need {#what-you-need}

- A CA whose certificates you will trust, and a certificate for each device. This guide mints a throwaway CA with `openssl` so you can try the whole path; in production use your own PKI.
- A tenant, and permission to manage devices (`device:write`).
- The instance CA certificate, so the device can verify the broker, as in [Connecting a device](./connecting-a-device.md#publishing-an-event).

## Mint a test CA and a device certificate {#mint}

The device certificate must carry the **client authentication** extended key usage and must not be a CA. When a device registers on first connect, its common name (CN) becomes its external id. Use its serial number or another id you want it known by. Pinning a certificate to an existing device leaves its external id unchanged.

```bash
# A CA: a P-256 key and a self-signed certificate that may sign certificates.
openssl ecparam -name prime256v1 -genkey -noout -out ca.key
openssl req -x509 -new -key ca.key -sha256 -days 3650 -subj "/CN=Acme Device CA" \
  -addext "basicConstraints=critical,CA:TRUE" \
  -addext "keyUsage=critical,keyCertSign,cRLSign" \
  -out ca.crt

# A device: its own key, and a certificate the CA signs for it. CN = the device's external id.
openssl ecparam -name prime256v1 -genkey -noout -out device.key
openssl req -new -key device.key -subj "/CN=SN-000123" -out device.csr
cat > device.ext <<'EOF'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=clientAuth
EOF
openssl x509 -req -in device.csr -CA ca.crt -CAkey ca.key -CAcreateserial \
  -sha256 -days 90 -extfile device.ext -out device.crt

# Check what you made.
openssl x509 -in device.crt -noout -subject -ext extendedKeyUsage -enddate
openssl verify -CAfile ca.crt -purpose sslclient device.crt
```

The last command must print `device.crt: OK`. Keep `ca.key` and `device.key` private. Only `ca.crt` and `device.crt` ever go to the platform.

The platform accepts RSA keys of 2,048 to 8,192 bits, ECDSA on P-256 or P-384, and Ed25519, and refuses SHA-1 signatures anywhere in the chain. A 90-day lifetime is deliberate: a short lifetime makes an unwanted certificate go away by itself, even when no revocation list names it.

## Add the CA as a trust anchor {#trust-anchor}

A trust anchor tells the tenant which CA to believe. In the console, open **Trust anchors**, choose to add one, and paste or upload `ca.crt`. The console refuses a file that contains a private key. The console pages are described in [Provisioning and trust anchors](../user-guide/provisioning-and-trust-anchors.md). Over GraphQL:

```graphql
mutation {
  createDeviceTrustAnchor(request: {
    token: "acme-device-ca"
    name: "Acme device CA"
    certificatePem: "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n"
  }) { token fingerprintSha256 notAfter enabled }
}
```

The anchor must be exactly one CA certificate, unexpired, with a supported key, and with no name constraints. If your devices' certificates are issued by an intermediate CA, anchor at the intermediate rather than the root, so the tenant trusts only the CA that issues your fleet.

## Choose how devices appear {#choose}

Pick one for each fleet.

### Option A: pin a certificate to a device you created {#pinned}

Use this when you create devices yourself and know each device's certificate.

1. Create the device (see [Importing devices](./importing-devices.md) for many at once). Its token is your choice.
2. Add an `X509_CERTIFICATE` credential. In the console, open the device's **Credentials** section, choose the certificate type, paste `device.crt` and pick the anchor. Over GraphQL:

   ```graphql
   mutation {
     createDeviceCredential(request: {
       token: "sn-000123-cert"
       deviceToken: "sensor-001"
       credentialType: "X509_CERTIFICATE"
       credentialId: ""
       enabled: true
       certificatePem: "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----\n"
       trustAnchorToken: "acme-device-ca"
     }) { token credentialId expiresAt }
   }
   ```

3. Send `credentialId` empty, as above: the schema requires the field, and a non-empty value is refused for this type. The server computes it as the SHA-256 of the certificate, and returns it. It is public, and it is the pin.

The platform verifies the chain when you create the credential, and refuses one that could not authenticate. A device can hold up to three certificate credentials, so you can add the next certificate before the old one expires. Disabled and expired credentials count toward the three until you delete them. The credential's expiry is the earliest expiry along the whole chain.

### Option B: register devices on their first connect {#registration}

Use this for a fleet that comes off a production line with certificates already installed. No device has to exist beforehand.

1. Create a **certificate profile**. In the console, open **Provisioning profiles**, choose the **Certificate** mode and pick the anchor. Over GraphQL, create a provisioning profile that names the anchor:

   ```graphql
   mutation {
     createProvisioningProfile(request: {
       token: "acme-sensors-certs"
       provisionKey: "acme-sensors-certs"
       strategy: "ALLOW_NEW"
       deviceTypeToken: "acme-sensor"
       enabled: true
       maxDevices: 5000
       trustAnchorToken: "acme-device-ca"
     }) { profile { token trustAnchor { token } } issuedSecret }
   }
   ```

   `issuedSecret` comes back null: a certificate profile has no secret to flash, protect or rotate.
2. Set `maxDevices`. Under `ALLOW_NEW`, any certificate the anchor's CA issues with a common name that no device has used registers a new device, so the cap and a narrow anchor are what bound the damage of a mistake.
3. Start the fleet. The first time a device connects, the platform creates it with the certificate's common name as its external id, pins the certificate to it and lets it in. Later connects use the pin.

The device's token is derived from its common name, which matters for the client id below. Ordinary registration on first connect creates a new device. For a pre-created device earmarked for the profile, use a pinned credential (option A).

To re-enroll an eligible certificate device on its existing row, follow the [`resetDeviceCertificates` procedure](../concepts/device-certificates.md#certificate-reset-and-recovery). Reconnect with a valid certificate for the same identity to register the new pin. For routine renewal on an enabled profile, see [in-place renewal](#renewal).

## Connect {#connect}

The device connects to the same MQTT endpoint as any other, over TLS. What differs:

| Setting | Value |
| --- | --- |
| Client certificate | `device.crt` (followed by any intermediate CA certificates), and `device.key` |
| Username | `{tenant}:@x509` |
| Password | none. A password sent with this username is refused |
| Client id | `{instanceId}:{tenant}:{deviceToken}`, as for every device |

The `@` makes the username impossible to confuse with a credential id. The tenant comes from the username, never from the certificate.

```bash
mosquitto_pub \
  --cafile instance-ca.crt --cert device.crt --key device.key \
  -h <mqtt-host> -p 1883 \
  -i 'devicechain:acme:pv-SN-000123-06e08144e3e8' \
  -u 'acme:@x509' \
  -t 'devicechain/acme/devices/pv-SN-000123-06e08144e3e8/events' \
  -m '{"device":"pv-SN-000123-06e08144e3e8","eventType":"Measurement","payload":{"entries":[{"measurements":{"temperature":"21.5"}}]}}'
```

The event body and topic are the same as for any other device; see [Connecting a device](./connecting-a-device.md). A device whose certificate was issued by an intermediate CA must send that intermediate after its own certificate, because the platform builds the chain from what the device presents up to the anchor. Send the leaf and at most one intermediate: the platform accepts at most five certificates and 16 KiB, and some TLS stacks (mbedTLS at its default 16 KiB output buffer) cannot send a longer chain.

### The client id {#client-id}

A pinned device (option A) uses the token you gave it, as always. A device that registers on first connect (option B) uses the token the platform derives from its common name, so the device can compute it from its own certificate:

```text
pv-{slug}-{hash}
```

- `slug`: the common name with each character other than letters, digits, `-` and `_` replaced by `-`, then leading and trailing `-` and `_` removed.
- `hash`: the first 12 hexadecimal characters of the SHA-256 of the common name.
- The whole token is at most 128 characters; a long `slug` is cut to fit, and any `-` or `_` the cut leaves at its end is removed.
- If no character of the common name survives into a `slug`, the token is `pv-{hash}`.

With the shell, for the certificate above:

```bash
CN=SN-000123
slug=$(printf '%s' "$CN" | sed -E 's/[^A-Za-z0-9_-]/-/g; s/^[-_]+//; s/[-_]+$//')
hash=$(printf '%s' "$CN" | openssl dgst -sha256 -hex | sed 's/^.*= //' | cut -c1-12)
echo "devicechain:acme:pv-$slug-$hash"     # devicechain:acme:pv-SN-000123-06e08144e3e8
```

A first connect whose client id does not match is refused before anything is created, so a mistake cannot leave a half-registered device. A common name must be valid UTF-8 of 1 to 256 characters, with no NUL character and no leading or trailing whitespace.

If you create a device ahead of time for a certificate profile, leave its token empty and give it the external id: the console and the API fill in the derived token, and refuse a different one.

## When a connect is refused {#refused}

Like every device refusal, the device sees only CONNACK return code 5. The reason is on the operator's side, as the `result` label of the `devicechain_devicemanagement_callout_x509_total` counter. Check in this order:

1. **`no_cert`.** The client sent no certificate. Check `--cert`, and that the key matches the certificate.
2. **`chain_invalid`.** The chain does not build to the anchor, a certificate has expired, the extended key usage lacks client authentication, a signature uses SHA-1, or a key is outside the allowed set. Reproduce with `openssl verify -CAfile ca.crt -purpose sslclient device.crt`, and check that the device sends its intermediates.
3. **`anchor_disabled`, `revoked`, `cert_revoked`, `revocation_unknown`.** The anchor or the credential was disabled on purpose (`anchor_disabled`, `revoked`), the certificate is named by an uploaded revocation list or a manual revocation (`cert_revoked`), or the anchor requires a current list for the issuer and has none (`revocation_unknown`).
4. **`client_id_mismatch`.** The client id is not `{instanceId}:{tenant}:{deviceToken}` for this device, or for a first connect, the derived one.
5. **`unknown_pin`.** The certificate is not pinned and chains to no usable certificate profile.
6. **`jit_*`.** A first-connect registration was refused: `jit_rate_limited` and `jit_busy` mean the device should back off and retry, `jit_ambiguous` means two profiles tie, and the rest carry the registration error code.

[Observability](../deployment/observability.md#certificate-alerts) lists the alerts and what to do about each. A certificate sent with a token or password username is ignored (counted as `x509_cert_ignored`) and the connect is judged on the token or password.

## Retries and lifetimes {#lifetimes}

- **Retry with backoff.** A device refused for `jit_rate_limited` or `jit_busy` is not wrong; MQTT has no way to say "try later". Retry with exponential backoff and full jitter, so a factory run does not hammer the broker.
- **The session ends at the earliest expiry.** The platform closes the session when the earliest certificate in the chain expires. Renewal grace only affects whether the old credential can authorize a replacement.
- **A 5-minute allowance** covers a certificate that was issued moments ago for a device whose clock is slightly behind.

## Renew a certificate in place {#renewal}

Open the certificate provisioning profile in the Console and use **Certificate renewal**
to allow in-place renewal, set the grace period in seconds, or retire the old certificate when
the replacement first connects successfully. Renewal and early retirement default to off, and
grace defaults to zero seconds. Grace can allow renewal for up to seven days after the old
certificate expires. It never extends authentication.

Saving in the Console or using the GraphQL mutation `setProvisioningProfileRenewal`
requires `device:write`. For example, to enable renewal through GraphQL:

```graphql
mutation EnableCertificateRenewal($token: String!) {
  setProvisioningProfileRenewal(token: $token, input: { enabled: true }) {
    x509RenewalEnabled
    x509RenewalGraceSeconds
    x509RetireOnFirstUse
  }
}
```

Issue a new client certificate with the same common name and public key, under the same trust anchor, with a later chain expiry. Reconnect over MQTT using the same client ID and the new certificate. A successful renewal adds a pin to the original device and is counted as `jit_renewed` when the renewal connect is granted.

The old pin expires on schedule by default. Pass `retireOnFirstUse: true` in the mutation's `input` to retire it when the callout first grants a session to the new pin. Early retirement queues a sweep of the device's broker sessions, so the new connection may need to reconnect. The `graceSeconds` input defaults to zero and can allow up to seven days after expiry to renew. Omitted settings keep their stored values. A disabled or revoked predecessor cannot authorize a renewal. During grace, a predecessor serial previously listed on a stored CRL still blocks renewal after the CA drops the entry. A newer certificate can supersede an unused replacement. Renewal history records when that replacement was removed.

If a private key is compromised, revoke its earliest certificate in the renewal history. This revokes every pin in that renewal chain that shares the key, including replacements that have already been used. Issue a certificate with a fresh key and pin it manually.

To change the key as well, see [renew with a new key](#renewal-new-key). Use [a manual pin](#pinned) to change anchors or manage certificates under an OCSP-enabled anchor. Each device can hold up to three certificate pins. During a rolling upgrade, a v1.11 pod can use an existing pin and will refuse a replacement that is still unpinned.

Use `deviceCredentials` and `deviceCertificateRenewals` in GraphQL, or `dcctl device credentials DEVICE_TOKEN`, to inspect current credentials and renewal history. These reads require `device:write`.

### Renew with a new key {#renewal-new-key}

:::note Status
Preview.
:::

A renewal can also move the device to a new private key, so a key does not have to live as long as the device. Turn it on with **Allow a renewal to change the device's key** on the profile, or pass `allowKeyChange: true` in the mutation's `input`. It is off by default, and in-place renewal must be on as well.

The certificate authority's word is not enough for this: the holder of the device's **current** key must sign for the new certificate. The device does it in one connection:

1. Create a new key and have your CA issue a certificate for the same common name, under the same trust anchor, with a later expiry.
2. Sign the statement below with the **current** private key.
3. Connect over MQTT with the **new** certificate and key, the same client ID and username, and the signature as the password.

```bash
fingerprint() { openssl x509 -in "$1" -outform DER | openssl dgst -sha256 -r | cut -d' ' -f1; }

# Five lines, no newline at the end: a fixed first line, the tenant, the common name,
# and the SHA-256 of the current and the new certificate.
printf 'devicechain x509 key change v1\n%s\n%s\n%s\n%s' \
  "acme" "SN-000123" "$(fingerprint device.crt)" "$(fingerprint device-new.crt)" > statement.txt

# Signed by the CURRENT key. For an Ed25519 key use: openssl pkeyutl -sign -rawin -inkey device.key -in statement.txt
signature=$(openssl dgst -sha256 -sign device.key statement.txt | openssl base64 -A | tr '+/' '-_' | tr -d '=')

mosquitto_pub -h mqtt.example.com -p 8883 --cafile instance-ca.crt \
  --cert device-new.crt --key device-new.key \
  -i "devicechain:acme:pv-SN-000123-06e08144e3e8" -u "acme:@x509" -P "dc-key-change-v1.$signature" \
  -t "devicechain/acme/devices/pv-SN-000123-06e08144e3e8/events" \
  -m '{"device":"pv-SN-000123-06e08144e3e8","eventType":"Measurement","payload":{"entries":[{"measurements":{"temperature":"21.5"}}]}}'
```

RSA keys sign with SHA-256 and PKCS #1 v1.5, ECDSA keys with SHA-256, and Ed25519 keys sign the statement itself. The password is `dc-key-change-v1.` followed by the signature in base64url without padding. Later connections need no password; a device that keeps sending the proof is not refused.

- **The old key stops when the new one is first used.** The old certificate is removed in the same step that admits the new one, whatever `retireOnFirstUse` says, and every other pin of the device that holds the old key is removed before that. A session still open on an old certificate is ended by the next session sweep, within about 30 seconds, and the sweep after it checks once more. Until the first use, the device can still connect with the old certificate, so an interrupted change can be retried.
- **A stolen old key cannot take the device back.** After the change only the new key can sign for another one, and a certificate for the old key is refused even if your CA issues a newer one.
- **A missing or wrong signature** is refused and counted as `jit_certificate_key_change_refused`. Nothing is written.
- **Revoking the old certificate afterwards also withdraws the new one**, because whoever held the old key could have asked for the change. The old certificate is already unusable, so revoke it only when you mean to stop the device.

## Send events over HTTPS (Preview) {#https}

A device that already has its certificate registered can also post events over HTTPS with it, and no token in the body. This address is off by default and separate from the instance's ordinary web address, because the platform must end the TLS connection itself to see the device prove that it holds the key. A certificate that a proxy reports in a header is never read.

To open it, create a `kubernetes.io/tls` Secret in the instance's namespace with a server certificate your devices trust, and name it in the [tuning overlay](../deployment/tuning-an-instance.md):

```yaml
eventSources:
  deviceHttps:
    secretName: device-https-tls
    loadBalancer:
      sourceRanges:
        - 203.0.113.0/24
```

This creates the `event-sources-device-https` Service, a load balancer on port 443. An empty `sourceRanges` allows every source address. A renewed Secret is picked up without a restart. The release must have finished rolling out before devices use the address.

This needs a cloud that provisions `LoadBalancer` Services, or another controller in the cluster that gives them an address. Without one, the Service never gets an address, and `dcctl upgrade` waits 10 minutes for it and then fails with a timeout.

```bash
curl --cert device.crt --key device.key \
  -H 'Content-Type: application/json' \
  -d '{"device":"sensor-001","eventType":"Measurement","payload":{"entries":[{"measurements":{"temperature":"21.5"}}]}}' \
  https://devices.example.com/{instanceId}/{tenant}/events
```

The body must name the device, and the certificate must be registered to exactly that device. The trust anchor, the chain, revocation and OCSP are checked as for MQTT.

| Answer | Meaning |
| --- | --- |
| `202` | Accepted. |
| `400` | The body names no device, or carries a credential. The certificate is the only credential here. |
| `401` | The certificate does not authenticate this device. The answer does not say why. |
| `429` | The tenant is over its ingest ceiling. Retry later. |
| `503` | The certificate could not be checked, ingest is applying backpressure, or storing the event was not confirmed. Retry after the time in `Retry-After`, or after a short wait when there is none. The event may already be stored: a retry with the same `altId` and `occurredTime` [is stored once](./connecting-a-device.md). |

- A certificate that is revoked or disabled is refused after about 10 seconds, also on a connection that stays open.
- A device does not register itself or renew its certificate over HTTPS. Do both over MQTT, or pin the certificate first. After a renewal, connect once over MQTT with the new certificate: until then HTTPS refuses it.
- Only `/events` is served here. Command polling and raw payloads stay on the ordinary address with a token or basic credential.

## Connect from the C# SDK {#csharp-sdk}

The C# SDK (`DeviceChain.Sdk`, and the Unity package built on it) presents a client certificate in the TLS handshake. Load the certificate and its key, give the session the certificate, and point the trust at your instance CA:

```csharp
using System;
using DeviceChain.Sdk.Mqtt;
using DeviceChain.Sdk.Transport;

// A PEM certificate and key: PKCS#8, PKCS#1 or SEC1, or an encrypted PKCS#8 key (pass its password as a third argument)...
using var cert = MqttClientCertificate.FromPemFiles("device.crt", "device.key");
// ...or a PFX:  MqttClientCertificate.FromPfxFile("device.pfx", password)

var options = new MqttSessionOptions(
    new Uri("ssl://mqtt.example.com:8883"), "devicechain", "acme", "pv-SN-000123-06e08144e3e8", credentialId: "")
{
    ClientCertificate = cert,
    Trust = MqttTrust.PinnedCaFromFile("instance-ca.crt"),   // omit when the broker's certificate chains to a public root
};

await using var session = new MqttDeviceSession(options);
await session.StartAsync(handler, cancellationToken);
```

With a certificate set, the session connects with the username `{tenant}:@x509`, no password and the usual client id, so the credential id argument is not used. The device's trust in the broker is separate from its identity: `Trust` decides whether the device believes the broker.

- **Errors are raised before any connection.** A certificate without its private key, a key that does not match, a CA certificate, a certificate whose extended key usage lacks client authentication, and a wrong PFX or key password each throw `MqttClientCertificateException` with the reason. A plaintext (`tcp://`) broker address throws `ArgumentException` when the session is constructed. A session whose certificate becomes unusable stops retrying and reports `Blind`.
- **RSA and ECDSA keys only.** .NET cannot use an Ed25519 key, so a device holding an Ed25519 certificate cannot present it with this SDK.
- **The device clock.** The SDK does not refuse an expired certificate by itself, because a device's clock is not always right. `cert.NotAfter` and `cert.IsExpired(DateTimeOffset.UtcNow)` let you check, and a connect failure on a certificate expired by the local clock says so.
- **Send only the device certificate.** Anchor the tenant at the CA that issues the device certificates, as in [Add the CA as a trust anchor](#trust-anchor). Intermediates found beside the certificate are offered to the TLS stack, but whether it sends them depends on the platform.
- **Unity.** The package uses the same classes. Certificates need a native or desktop build; WebGL has no MQTT.

## Try it without firmware {#simulator}

The simulator plays certificate devices: `dc-simulator --x509` mints a throwaway CA and certificates (ECDSA P-256, client authentication, CN = external id), registers them through the API with `--x509-register`, and connects each one. `--x509-jit N` mints certificates for devices it never registers, to exercise a certificate profile. See the simulator's README for the flags.

## What this does not do {#limits}

- **Revocation lists come from you; OCSP is optional and limited.** Upload a CA's revocation list to the trust anchor, [configure an address to fetch it from](../concepts/device-certificates.md#crl-fetch), or revoke a certificate by fingerprint; each refuses it from its next connect and also ends the open sessions it affects. After an upload or a revocation, check `sessionsEnded` in the result; a fetched list does not report it. A CA-level revocation reconnects every device under the anchor. To stop one device without revoking a certificate, disable its credential (or the device, or the anchor). An anchor can also ask the certificate's OCSP responder at connect (`ocspMode` of `ENFORCE_KNOWN` or `REQUIRE_CURRENT`; the default is `OFF`, and the instance switch `deviceManagement.callout.ocsp.enabled` is off until an operator turns it on). A revoked answer refuses that connect, but it does not yet end live sessions or update the revocation store, and there is no background refresh. See [Revocation](../concepts/device-certificates.md#revocation).
- **A name-constrained CA is refused.** The trust anchor is the identity boundary.
- **Adoption after a general provisioning reset.** To let an eligible device register again, reset its certificates with `resetDeviceCertificates`. Reconnect with a valid certificate for the same identity.
- **No registration, renewal or commands over HTTPS, and no registration or renewal over LwM2M.**

The [concept page](../concepts/device-certificates.md#not-supported) says why. For the broker side, including what changes when you upgrade an existing instance, see [Certificate authentication](../deployment/device-certificates.md).

---
title: Read intents
---

# Read intents

**Preview.** Read intents with `dcctl intent list`, `get TOKEN` and `versions TOKEN`. Intents are managed through GraphQL and `dcctl`, command line only. These commands read existing intents; they require the automation area to be enabled. Intents observe and report what they would change and never act on devices in this release.

## Access {#access}

Sign in as a tenant member with `intent:read`, using `--tenant`, `--email` and `--password`; add `--otp` when sign-in requires a second factor. Members limited to part of the tenant and service tokens are refused. Select the host with `--server` and `--tls`, or use `--instance` for its declared host and TLS setting. Server refusal messages and codes are preserved.

## Read commands {#read-commands}

`list` reads every page, newest first. Its optional `--lifecycle` accepts `DRAFT`, `SHADOW`, `ACTIVE`, `SUSPENDED` or `RETIRED`. `get` includes the draft spec and the server's draft digest. `versions` reads every page of published versions, newest first, including each spec, digest, compiler build and publisher. Use `-o table` (default) or `-o json`.

Set `PASSWORD` locally before these examples:

```bash
dcctl intent list --lifecycle SHADOW --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent get harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent versions harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

The JSON listings contain `results`, `totalRecords` and `countBasis`; `get` returns one intent object. A listing is printed only after all pages succeed. `this instance does not serve intents` means consecutive discovery samples found no automation route or no required field; the message distinguishes these cases. `still upgrading; retry` means support is mixed or unknown: wait and retry. Earlier evidence of support is kept through later old-pod answers. These conditions never become a missing token or a zero result. An actual `NOT_FOUND` refusal is preserved.

## What the numbers mean {#what-the-numbers-mean}

The **desired record** is the configuration DeviceChain holds for each device, not what the device has reported. A future `drifted: 0` means that record matches the intent; it does not prove devices applied it. These read commands do not serve device drift counts. Their listing totals count intent or version records, and version numbers and epoch identify revisions. Tables with totals end with `Counts are from the desired record, not from device reports.` JSON listings carry `"countBasis": "desired-record"` at the top level.

See the [command reference](../reference/dcctl.md#dcctl-intent) and [Preview policy](../deployment/versioning-policy.md#compatibility-surfaces).
